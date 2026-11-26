package internal_test

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"dorker/internal"
	"dorker/internal/logger"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDefineMatchIterationAndAdjustRuntimeVersions(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)

	defer func() {
		assert.NoError(t, mock.ExpectationsWereMet())

		_ = db.Close()
	}()

	sqlxDB := sqlx.NewDb(db, "postgres")
	cfg := &internal.Config{}

	mock.ExpectQuery(`SELECT COALESCE\(MAX\(iteration\), 0\)`).
		WithArgs("0.3.1", "jev-1.14.0").
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow(4))

	require.NoError(t, internal.AdjustRuntimeVersions(t.Context(), sqlxDB, cfg))
	assert.Equal(t, "jev-1.14.0", cfg.Matches.Model)
	assert.Equal(t, "0.3.1", cfg.Matches.CurrentVersion)
	assert.Equal(t, "0.3.0", cfg.Matches.MinAcceptedVersion)
	assert.Equal(t, 5, cfg.Matches.Iteration)
	assert.Equal(t, 5, cfg.Applications.Iteration)

	// Explicit positive iterations do not trigger database lookup.
	explicit := &internal.Config{
		Matches:      internal.MatchesConfig{Iteration: 9},
		Applications: internal.ApplicationsConfig{Iteration: 11},
	}
	require.NoError(t, internal.AdjustRuntimeVersions(t.Context(), sqlxDB, explicit))
	assert.Equal(t, 9, explicit.Matches.Iteration)
	assert.Equal(t, 11, explicit.Applications.Iteration)
}

func TestNewRouterHealthCORSAndRecovery(t *testing.T) {
	log, err := logger.New(slog.NewJSONHandler(io.Discard, nil))
	require.NoError(t, err)

	router := internal.NewRouter(log, nil)

	// /health returns 200 OK JSON.
	healthRec := httptest.NewRecorder()
	router.ServeHTTP(healthRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health", nil))
	require.Equal(t, http.StatusOK, healthRec.Code)
	assert.JSONEq(t, `{"status":"ok"}`, healthRec.Body.String())

	// OPTIONS preflight returns 204 with configured origin headers.
	optReq := httptest.NewRequestWithContext(t.Context(), http.MethodOptions, "/health", nil)
	optReq.Header.Set("Origin", "http://localhost:5173")
	optReq.Header.Set("Access-Control-Request-Method", http.MethodGet)

	optRec := httptest.NewRecorder()
	router.ServeHTTP(optRec, optReq)
	assert.Equal(t, http.StatusNoContent, optRec.Code)
	assert.Equal(t, "http://localhost:5173", optRec.Header().Get("Access-Control-Allow-Origin"))

	// Panic inside route is recovered cleanly with 500 JSON envelope.
	router.HandleFunc("/boom", func(http.ResponseWriter, *http.Request) {
		panic("synthetic panic")
	}).Methods(http.MethodGet)

	boomRec := httptest.NewRecorder()
	router.ServeHTTP(boomRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/boom", nil))
	assert.Equal(t, http.StatusInternalServerError, boomRec.Code)
	assert.JSONEq(t, `{"detail":"Request failed. Check server logs."}`, boomRec.Body.String())
}

func TestBuildAppWithDBFullWiring(t *testing.T) {
	for _, tc := range []struct {
		name  string
		log   internal.LogConfig
		level slog.Level
	}{
		{name: "default JSON info", level: slog.LevelInfo},
		{name: "JSON error", log: internal.LogConfig{Level: "error", Format: "json"}, level: slog.LevelError},
		{name: "text debug", log: internal.LogConfig{Level: "debug", Format: "text"}, level: slog.LevelDebug},
	} {
		t.Run(tc.name, func(t *testing.T) {
			testBuildAppWithDBFullWiring(t, tc.log, tc.level)
		})
	}
}

func testBuildAppWithDBFullWiring(t *testing.T, logCfg internal.LogConfig, expectedLevel slog.Level) {
	t.Helper()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)

	defer func() {
		assert.NoError(t, mock.ExpectationsWereMet())

		_ = db.Close()
	}()

	tmpDir := t.TempDir()
	xmlPath := filepath.Join(tmpDir, "profile.xml")
	promptPath := filepath.Join(tmpDir, "coverletter_example.md")

	require.NoError(t, os.WriteFile(xmlPath, []byte(`
<profile>
  <cv>Synthetic Go backend engineer CV</cv>
  <search_preferences>Remote backend roles</search_preferences>
  <skills>Go, PostgreSQL</skills>
  <edu>BSc Computer Science</edu>
  <experience>
    <exp id="1">Built microservices</exp>
  </experience>
  <projects>
    <project id="dorker">Built job matching tool</project>
  </projects>
  <coursework></coursework>
  <dossier></dossier>
  <cover_letters>
    <cover_letter id="default">Example letter</cover_letter>
  </cover_letters>
</profile>`), 0o600))
	require.NoError(t, os.WriteFile(promptPath, []byte("Synthetic cover letter prompt"), 0o600))

	cfg := &internal.Config{
		Log: logCfg,
		App: internal.AppConfig{
			ProfileXMLPath:        xmlPath,
			CoverLetterPromptPath: promptPath,
		},
		TypeSafe: internal.TypeSafeConfig{
			APIKey: "test-typesafe-key",
		},
		OpenAI: internal.OpenAIConfig{
			APIKey: "test-openai-key",
		},
	}

	mock.ExpectQuery(`SELECT COALESCE\(MAX\(iteration\), 0\)`).
		WithArgs("0.3.1", "jev-1.14.0").
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow(2))

	app, err := internal.BuildAppWithDB(t.Context(), sqlx.NewDb(db, "postgres"), cfg)
	require.NoError(t, err)
	require.NotNil(t, app)
	require.NotNil(t, app.Server)
	require.NotNil(t, app.Logger)
	assert.Equal(t, expectedLevel, app.Logger.Level())
	require.NotNil(t, app.ClassificationWorker)
	require.NotNil(t, app.SummaryWorker)
	require.NotNil(t, app.TypeSafeClient)
	app.TypeSafeClient.CloseIdleConnections()

	assert.Equal(t, 3, cfg.Matches.Iteration)
	assert.Equal(t, 3, cfg.Applications.Iteration)

	// Verify /health and /api/profile/options routes respond on wired mux router.
	healthRec := httptest.NewRecorder()
	app.Server.Handler.ServeHTTP(healthRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/health", nil))
	assert.Equal(t, http.StatusOK, healthRec.Code)

	optionsRec := httptest.NewRecorder()
	app.Server.Handler.ServeHTTP(optionsRec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/profile/options", nil))
	assert.Equal(t, http.StatusOK, optionsRec.Code)
}

func TestAppSetupRejectsInvalidLoggingConfiguration(t *testing.T) {
	for _, cfg := range []internal.LogConfig{
		{Level: "invalid"},
		{Format: "invalid"},
	} {
		t.Run(cfg.Level+cfg.Format, func(t *testing.T) {
			// Invalid logging configuration fails before touching the database.
			app, err := internal.SetupHTTPServer(t.Context(), &internal.Config{Log: cfg})
			require.Error(t, err)
			assert.Nil(t, app)

			if cfg.Format != "" {
				assert.ErrorIs(t, err, internal.ErrInvalidLogFormat)
			}

			db, mock, err := sqlmock.New()
			require.NoError(t, err)

			defer func() { _ = db.Close() }()

			app, err = internal.BuildAppWithDB(t.Context(), sqlx.NewDb(db, "postgres"), &internal.Config{Log: cfg})
			require.Error(t, err)
			assert.Nil(t, app)
			assert.NoError(t, mock.ExpectationsWereMet())
		})
	}
}
