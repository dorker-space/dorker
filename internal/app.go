package internal

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"reflect"
	"strings"
	"sync"
	"syscall"
	"time"

	"dorker/internal/clients"
	"dorker/internal/handlers"
	"dorker/internal/logger"
	"dorker/internal/repositories"
	"dorker/internal/services"

	"github.com/gorilla/mux"
	"github.com/jmoiron/sqlx"
	_ "github.com/lib/pq" // Registers the PostgreSQL database/sql driver used by ConnectToPostgres.
	"github.com/openai/openai-go/v3"
	"github.com/openai/openai-go/v3/option"
)

const defineIterationQuery = `
	SELECT COALESCE(MAX(iteration), 0)
	FROM matches
	WHERE version = $1 AND model = $2
`

// Application setup sentinel errors.
var (
	ErrNilConfig        = errors.New("configuration cannot be nil")
	ErrNilDBHandle      = errors.New("database handle cannot be nil")
	ErrInvalidLogFormat = errors.New("log format must be json or text")
)

// RouteRegistrar mounts HTTP endpoints onto a gorilla/mux router.
type RouteRegistrar interface {
	RegisterRoutes(router *mux.Router)
}

// AppOption configures optional wiring during SetupHTTPServer.
type AppOption func(*appOptions)

type appOptions struct {
	jobScraper services.JobScraper
}

// WithJobScraper wires a concrete live job scraper into JobService.
func WithJobScraper(scraper services.JobScraper) AppOption {
	return func(o *appOptions) {
		o.jobScraper = scraper
	}
}

// App holds the wired HTTP server, background workers, and closable infrastructure handles.
type App struct {
	Server               *http.Server
	DB                   *sqlx.DB
	TypeSafeClient       *clients.TypeSafeClient
	ClassificationWorker *services.ClassificationWorker
	SummaryWorker        *services.SummaryWorker
	Logger               logger.Logger
	ShutdownTimeout      time.Duration
}

type aiBundle struct {
	typeSafe   *clients.TypeSafeClient
	appGen     *clients.OpenAIApplicationGenerator
	discussion *clients.OpenAIDiscussionModel
	summaryGen *clients.OpenAISummaryGenerator
}

type repositoryBundle struct {
	xmlProfile  *repositories.LegacyXMLProfileRepository
	jobs        *repositories.JobRepository
	matches     *repositories.MatchRepository
	apps        *repositories.ApplicationPacketRepository
	discussions *repositories.DiscussionRepository
	profiles    *repositories.ProfileRepository
}

type serviceBundle struct {
	job                  *services.JobService
	match                *services.MatchService
	application          *services.ApplicationService
	discussion           *services.DiscussionService
	profile              *services.ProfileService
	classificationWorker *services.ClassificationWorker
	summaryWorker        *services.SummaryWorker
}

// ConnectToPostgres opens and pings a PostgreSQL connection pool using cfg.
func ConnectToPostgres(ctx context.Context, cfg PostgresConfig) (*sqlx.DB, error) {
	db, err := sqlx.ConnectContext(ctx, "postgres", cfg.GetConnectionString())
	if err != nil {
		return nil, fmt.Errorf("connect postgres: %w", err)
	}

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()

		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	return db, nil
}

// DefineMatchIteration queries the highest persisted match iteration for version and model.
func DefineMatchIteration(
	ctx context.Context, db sqlx.QueryerContext, version, model string,
) (int, error) {
	if db == nil {
		return 0, ErrNilDBHandle
	}

	var iteration int
	if err := sqlx.GetContext(ctx, db, &iteration, defineIterationQuery, version, model); err != nil {
		return 0, fmt.Errorf("query match iteration: %w", err)
	}

	return iteration, nil
}

// AdjustRuntimeVersions applies config defaults and resolves matches/applications runtime iterations.
func AdjustRuntimeVersions(ctx context.Context, db sqlx.QueryerContext, cfg *Config) error {
	if cfg == nil {
		return ErrNilConfig
	}

	cfg.ApplyDefaults()

	if cfg.Matches.Iteration <= 0 {
		maxIteration, err := DefineMatchIteration(ctx, db, cfg.Matches.CurrentVersion, cfg.Matches.Model)
		if err != nil {
			return err
		}

		cfg.Matches.Iteration = maxIteration + 1
	}

	if cfg.Applications.Iteration <= 0 {
		cfg.Applications.Iteration = cfg.Matches.Iteration
	}

	return nil
}

// NewRouter creates a gorilla/mux router with recovery/CORS middleware, /health, and registrars.
func NewRouter(
	logger logger.Logger, allowedOrigins []string, registrars ...RouteRegistrar,
) *mux.Router {
	router := mux.NewRouter()
	recovery := handlers.RecoveryMiddleware(logger)
	cors := handlers.CORSMiddleware(allowedOrigins)

	router.Use(recovery)
	router.Use(cors)

	router.MethodNotAllowedHandler = recovery(cors(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		handlers.WriteErrorResponse(w, http.StatusMethodNotAllowed, "Method not allowed.")
	})))
	router.NotFoundHandler = recovery(cors(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		handlers.WriteErrorResponse(w, http.StatusNotFound, "Not found.")
	})))

	router.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		handlers.WriteJSONResponse(w, http.StatusOK, map[string]string{"status": "ok"})
	}).Methods(http.MethodGet)

	for _, registrar := range registrars {
		if isNilRegistrar(registrar) {
			continue
		}

		registrar.RegisterRoutes(router)
	}

	return router
}

func isNilRegistrar(registrar RouteRegistrar) bool {
	if registrar == nil {
		return true
	}

	val := reflect.ValueOf(registrar)

	return val.Kind() == reflect.Pointer && val.IsNil()
}

// SetupHTTPServer connects dependencies, adjusts runtime versions, wires handlers/workers, and builds App.
func SetupHTTPServer(
	ctx context.Context, cfg *Config, opts ...AppOption,
) (*App, error) {
	if cfg == nil {
		return nil, ErrNilConfig
	}

	options := resolveAppOptions(opts...)

	cfg.ApplyDefaults()

	log, err := newAppLogger(cfg.Log)
	if err != nil {
		return nil, err
	}

	db, err := ConnectToPostgres(ctx, cfg.Postgres)
	if err != nil {
		return nil, err
	}

	app, err := buildAppWithOptions(ctx, db, cfg, log, options)
	if err != nil {
		_ = db.Close()

		return nil, err
	}

	app.DB = db

	return app, nil
}

// BuildAppWithDB wires repositories, AI clients, classifiers, services, handlers, and workers onto db.
func BuildAppWithDB(
	ctx context.Context, db *sqlx.DB, cfg *Config, opts ...AppOption,
) (*App, error) {
	if cfg == nil {
		return nil, ErrNilConfig
	}

	if db == nil {
		return nil, ErrNilDBHandle
	}

	cfg.ApplyDefaults()

	log, err := newAppLogger(cfg.Log)
	if err != nil {
		return nil, err
	}

	return buildAppWithOptions(ctx, db, cfg, log, resolveAppOptions(opts...))
}

// newAppLogger owns process logging configuration and construction.
func newAppLogger(cfg LogConfig) (logger.Logger, error) {
	setDefaultString(&cfg.Level, defaultLogLevel)
	setDefaultString(&cfg.Format, defaultLogFormat)

	var level slog.Level
	if err := level.UnmarshalText([]byte(strings.TrimSpace(cfg.Level))); err != nil {
		return nil, fmt.Errorf("parse log level: %w", err)
	}

	opts := &slog.HandlerOptions{Level: level}

	var handler slog.Handler

	switch strings.ToLower(strings.TrimSpace(cfg.Format)) {
	case "json":
		handler = slog.NewJSONHandler(os.Stdout, opts)
	case "text":
		handler = slog.NewTextHandler(os.Stdout, opts)
	default:
		return nil, fmt.Errorf("%w: %q", ErrInvalidLogFormat, cfg.Format)
	}

	return logger.New(handler)
}

func resolveAppOptions(opts ...AppOption) appOptions {
	var options appOptions

	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}

	return options
}

func buildAppWithOptions(
	ctx context.Context, db *sqlx.DB, cfg *Config, logger logger.Logger, options appOptions,
) (*App, error) {
	if err := AdjustRuntimeVersions(ctx, db, cfg); err != nil {
		return nil, err
	}

	ai, err := buildAIClients(cfg)
	if err != nil {
		return nil, err
	}

	cleanupAI := true

	defer func() {
		if cleanupAI && ai.typeSafe != nil {
			ai.typeSafe.CloseIdleConnections()
		}
	}()

	repos, err := buildRepositories(db, cfg, logger)
	if err != nil {
		return nil, err
	}

	svcs, err := buildServices(repos, ai, cfg, logger, options.jobScraper)
	if err != nil {
		return nil, err
	}

	router, err := buildRouter(svcs, cfg, logger)
	if err != nil {
		return nil, err
	}

	cleanupAI = false

	return &App{
		Server: &http.Server{
			Addr:              net.JoinHostPort(cfg.App.Host, cfg.App.Port),
			Handler:           router,
			ReadHeaderTimeout: cfg.App.ReadTimeout,
			ReadTimeout:       cfg.App.ReadTimeout,
			WriteTimeout:      cfg.App.WriteTimeout,
			IdleTimeout:       cfg.App.IdleTimeout,
		},
		TypeSafeClient:       ai.typeSafe,
		ClassificationWorker: svcs.classificationWorker,
		SummaryWorker:        svcs.summaryWorker,
		Logger:               logger,
		ShutdownTimeout:      cfg.App.ShutdownTimeout,
	}, nil
}

func buildAIClients(cfg *Config) (aiBundle, error) {
	retries := cfg.TypeSafe.MaxRetries

	tsClient, err := clients.NewTypeSafeClient(clients.TypeSafeConfig{
		APIKey:     cfg.TypeSafe.APIKey,
		Model:      cfg.TypeSafe.Model,
		Timeout:    cfg.TypeSafe.Timeout,
		MaxRetries: &retries,
	})
	if err != nil {
		return aiBundle{}, fmt.Errorf("create typesafe client: %w", err)
	}

	openAIOpts := make([]option.RequestOption, 0, 2)
	if cfg.OpenAI.APIKey != "" {
		openAIOpts = append(openAIOpts, option.WithAPIKey(cfg.OpenAI.APIKey))
	}

	if cfg.OpenAI.BaseURL != "" {
		openAIOpts = append(openAIOpts, option.WithBaseURL(cfg.OpenAI.BaseURL))
	}

	openAIClient := openai.NewClient(openAIOpts...)

	appGen, err := clients.NewOpenAIApplicationGenerator(&openAIClient, cfg.App.CoverLetterPromptPath, cfg.OpenAI.ApplicationModel)
	if err != nil {
		tsClient.CloseIdleConnections()

		return aiBundle{}, fmt.Errorf("create application generator: %w", err)
	}

	discussionModel, err := clients.NewOpenAIDiscussionModel(&openAIClient, cfg.OpenAI.DiscussionModel)
	if err != nil {
		tsClient.CloseIdleConnections()

		return aiBundle{}, fmt.Errorf("create discussion model: %w", err)
	}

	summaryGen, err := clients.NewOpenAISummaryGenerator(&openAIClient, cfg.OpenAI.SummaryModel)
	if err != nil {
		tsClient.CloseIdleConnections()

		return aiBundle{}, fmt.Errorf("create summary generator: %w", err)
	}

	return aiBundle{
		typeSafe:   tsClient,
		appGen:     appGen,
		discussion: discussionModel,
		summaryGen: summaryGen,
	}, nil
}

func buildRepositories(db *sqlx.DB, cfg *Config, log logger.Logger) (repositoryBundle, error) {
	xmlProfile, err := repositories.NewLegacyXMLProfileRepository(cfg.App.ProfileXMLPath, log)
	if err != nil {
		return repositoryBundle{}, fmt.Errorf("load legacy profile XML: %w", err)
	}

	repoCfg := cfg.RepositoryConfig()

	jobRepo, err := repositories.NewJobRepository(db, repoCfg, log)
	if err != nil {
		return repositoryBundle{}, fmt.Errorf("create job repository: %w", err)
	}

	matchRepo, err := repositories.NewMatchRepository(db, repoCfg, log)
	if err != nil {
		return repositoryBundle{}, fmt.Errorf("create match repository: %w", err)
	}

	appRepo, err := repositories.NewApplicationPacketRepository(db, repoCfg, log)
	if err != nil {
		return repositoryBundle{}, fmt.Errorf("create application repository: %w", err)
	}

	discussionRepo, err := repositories.NewDiscussionRepository(db, repoCfg, log)
	if err != nil {
		return repositoryBundle{}, fmt.Errorf("create discussion repository: %w", err)
	}

	profileRepo, err := repositories.NewProfileRepository(db, repoCfg, log)
	if err != nil {
		return repositoryBundle{}, fmt.Errorf("create profile repository: %w", err)
	}

	return repositoryBundle{
		xmlProfile:  xmlProfile,
		jobs:        jobRepo,
		matches:     matchRepo,
		apps:        appRepo,
		discussions: discussionRepo,
		profiles:    profileRepo,
	}, nil
}

func buildServices(
	repos repositoryBundle,
	ai aiBundle,
	cfg *Config,
	logger logger.Logger,
	scraper services.JobScraper,
) (serviceBundle, error) {
	jobClassifier, err := services.NewJobTierClassifier(ai.typeSafe, logger)
	if err != nil {
		return serviceBundle{}, fmt.Errorf("create job classifier: %w", err)
	}

	profileClassifier, err := services.NewProfileClassifier(
		ai.typeSafe, logger, services.WithRejectBlockThreshold(cfg.TypeSafe.RejectBlockThreshold),
	)
	if err != nil {
		return serviceBundle{}, fmt.Errorf("create profile classifier: %w", err)
	}

	summaryWorker, err := services.NewSummaryWorker(repos.matches, ai.summaryGen, logger, services.SummaryWorkerConfig{
		PollInterval: cfg.Workers.SummaryPollInterval,
		BatchSize:    cfg.Workers.SummaryBatchSize,
	})
	if err != nil {
		return serviceBundle{}, fmt.Errorf("create summary worker: %w", err)
	}

	classificationWorker, err := services.NewClassificationWorker(
		repos.matches, jobClassifier, repos.xmlProfile, summaryWorker, logger, services.ClassificationWorkerConfig{
			Interval:   cfg.Workers.ClassificationInterval,
			Lookback:   cfg.Workers.ClassificationLookback,
			BatchLimit: cfg.Workers.ClassificationBatchLimit,
		},
	)
	if err != nil {
		return serviceBundle{}, fmt.Errorf("create classification worker: %w", err)
	}

	jobOpts := make([]services.JobServiceOption, 0, 1)
	if scraper != nil {
		jobOpts = append(jobOpts, services.WithJobScraping(repos.matches, jobClassifier, repos.xmlProfile, scraper, summaryWorker))
	}

	jobSvc, err := services.NewJobService(repos.jobs, logger, jobOpts...)
	if err != nil {
		return serviceBundle{}, fmt.Errorf("create job service: %w", err)
	}

	return buildDomainServices(repos, ai, cfg, logger, jobSvc, profileClassifier, classificationWorker, summaryWorker)
}

func buildDomainServices(
	repos repositoryBundle,
	ai aiBundle,
	cfg *Config,
	logger logger.Logger,
	jobSvc *services.JobService,
	profileClassifier *services.ProfileClassifier,
	classificationWorker *services.ClassificationWorker,
	summaryWorker *services.SummaryWorker,
) (serviceBundle, error) {
	matchSvc, err := services.NewMatchService(repos.matches, logger)
	if err != nil {
		return serviceBundle{}, fmt.Errorf("create match service: %w", err)
	}

	appSvc, err := services.NewApplicationService(repos.apps, repos.matches, profileClassifier, repos.xmlProfile, ai.appGen, logger)
	if err != nil {
		return serviceBundle{}, fmt.Errorf("create application service: %w", err)
	}

	discussionSvc, err := services.NewDiscussionService(
		repos.discussions, repos.matches, ai.discussion, repos.xmlProfile, profileClassifier, logger, services.DiscussionConfig{
			UserID:          cfg.App.OwnerUserID,
			ChatID:          cfg.App.OwnerUserID,
			HistoryMessages: cfg.Workers.DiscussionHistoryMessages,
			HistoryChars:    cfg.Workers.DiscussionHistoryChars,
		},
	)
	if err != nil {
		return serviceBundle{}, fmt.Errorf("create discussion service: %w", err)
	}

	profileSvc, err := services.NewProfileService(repos.profiles, logger, cfg.App.OwnerUserID)
	if err != nil {
		return serviceBundle{}, fmt.Errorf("create profile service: %w", err)
	}

	return serviceBundle{
		job:                  jobSvc,
		match:                matchSvc,
		application:          appSvc,
		discussion:           discussionSvc,
		profile:              profileSvc,
		classificationWorker: classificationWorker,
		summaryWorker:        summaryWorker,
	}, nil
}

func buildRouter(svcs serviceBundle, cfg *Config, logger logger.Logger) (*mux.Router, error) {
	jobHandler, err := handlers.NewJobHandler(svcs.job, logger)
	if err != nil {
		return nil, fmt.Errorf("create job handler: %w", err)
	}

	matchHandler, err := handlers.NewMatchHandler(svcs.match, logger)
	if err != nil {
		return nil, fmt.Errorf("create match handler: %w", err)
	}

	appHandler, err := handlers.NewApplicationHandler(svcs.application, logger)
	if err != nil {
		return nil, fmt.Errorf("create application handler: %w", err)
	}

	discussionHandler, err := handlers.NewDiscussionHandler(svcs.discussion, logger)
	if err != nil {
		return nil, fmt.Errorf("create discussion handler: %w", err)
	}

	profileHandler, err := handlers.NewProfileHandler(svcs.profile, logger)
	if err != nil {
		return nil, fmt.Errorf("create profile handler: %w", err)
	}

	return NewRouter(
		logger,
		cfg.App.AllowedOrigins,
		jobHandler,
		matchHandler,
		appHandler,
		discussionHandler,
		profileHandler,
	), nil
}

// GracefulShutdown runs the HTTP server and background workers until SIGINT/SIGTERM, then shuts down cleanly.
func GracefulShutdown(app *App) {
	if app == nil || app.Server == nil {
		return
	}

	logger := app.Logger
	if logger == nil {
		logger, _ = newAppLogger(LogConfig{}) // Default configuration always creates a valid logger.
	}

	appCtx, appCancel := context.WithCancel(context.Background())
	defer appCancel()

	sigChan := make(chan os.Signal, 1)

	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(sigChan)

	var wg sync.WaitGroup

	wg.Go(func() {
		logger.Info("starting HTTP server", "addr", app.Server.Addr)

		if err := app.Server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("HTTP server failed", "error", err)
			appCancel()
		}
	})

	startWorkerLoop(appCtx, &wg, logger, "classification", app.ClassificationWorker)
	startWorkerLoop(appCtx, &wg, logger, "summary", app.SummaryWorker)

	select {
	case sig := <-sigChan:
		logger.Info("received terminate signal", "signal", sig.String())
	case <-appCtx.Done():
		logger.Info("application context canceled")
	}

	shutdownAppResources(app, appCancel, logger, &wg)
}

type workerRunner interface {
	Run(ctx context.Context) error
}

func startWorkerLoop(
	ctx context.Context, wg *sync.WaitGroup, logger logger.Logger, name string, worker workerRunner,
) {
	if isNilWorker(worker) {
		return
	}

	wg.Go(func() {
		logger.Info("starting worker", "worker", name)

		if err := worker.Run(ctx); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("worker stopped with error", "worker", name, "error", err)
		}
	})
}

func isNilWorker(worker workerRunner) bool {
	if worker == nil {
		return true
	}

	val := reflect.ValueOf(worker)

	return val.Kind() == reflect.Pointer && val.IsNil()
}

func shutdownAppResources(
	app *App, appCancel context.CancelFunc, logger logger.Logger, wg *sync.WaitGroup,
) {
	appCancel()

	timeout := app.ShutdownTimeout
	if timeout <= 0 {
		timeout = defaultShutdownTimeout
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	if err := app.Server.Shutdown(ctx); err != nil {
		logger.Error("failed during server shutdown", "error", err, "addr", app.Server.Addr)
	}

	wg.Wait()

	if app.TypeSafeClient != nil {
		app.TypeSafeClient.CloseIdleConnections()
	}

	if app.DB != nil {
		if err := app.DB.Close(); err != nil {
			logger.Error("failed to close database connection", "error", err)
		}
	}

	logger.Info("graceful shutdown completed")
}
