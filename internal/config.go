package internal

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"dorker/internal/repositories"

	"github.com/ilyakaznacheev/cleanenv"
	"go.yaml.in/yaml/v3"
)

const (
	defaultAppID                     = "dorker-api"
	defaultAppHost                   = "127.0.0.1"
	defaultAppPort                   = "8000"
	defaultAppEnv                    = "development"
	defaultOwnerUserID               = 975840884
	defaultProfileXMLPath            = "artifacts/data/prompts/profile.xml"
	defaultCoverLetterPromptPath     = "artifacts/data/prompts/coverletter_example.md"
	defaultHTTPReadTimeout           = 15 * time.Second
	defaultHTTPWriteTimeout          = 120 * time.Second
	defaultHTTPIdleTimeout           = 120 * time.Second
	defaultShutdownTimeout           = 30 * time.Second
	defaultPostgresHost              = "localhost"
	defaultPostgresPort              = 5432
	defaultPostgresUser              = "postgres"
	defaultPostgresPassword          = "password"
	defaultPostgresDBName            = "dorker_db"
	defaultOpenAIApplicationModel    = "gpt-5.4"
	defaultOpenAIDiscussionModel     = "gpt-5.4"
	defaultOpenAISummaryModel        = "gpt-5.4-nano"
	defaultOpenAIReasoningEffort     = "medium"
	defaultOpenAIMaxOutputTokens     = int64(4096)
	defaultMatchesModel              = "jev-1.14.0"
	defaultPipelineVersion           = "0.3.1"
	defaultMinAcceptedVersion        = "0.3.0"
	defaultTypeSafeTimeout           = 300 * time.Second
	defaultTypeSafeMaxRetries        = 3
	defaultRejectBlockThreshold      = 0.65
	defaultClassificationInterval    = time.Hour
	defaultClassificationLookback    = 7 * 24 * time.Hour
	defaultClassificationBatchLimit  = 1000
	defaultSummaryPollInterval       = 5 * time.Second
	defaultSummaryBatchSize          = 10
	defaultDiscussionHistoryMessages = 12
	defaultDiscussionHistoryChars    = 24000
	defaultLogLevel                  = "info"
	defaultLogFormat                 = "json"
)

// ErrMultipleConfigDocuments indicates a YAML configuration file contains more than one document.
var ErrMultipleConfigDocuments = errors.New("configuration must contain a single YAML document")

// Config holds the full runtime configuration for the API server and workers.
type Config struct {
	App          AppConfig          `yaml:"app"`
	Postgres     PostgresConfig     `yaml:"postgres"`
	OpenAI       OpenAIConfig       `yaml:"openai"`
	TypeSafe     TypeSafeConfig     `yaml:"typesafe"`
	Workers      WorkersConfig      `yaml:"workers"`
	Matches      MatchesConfig      `yaml:"matches"`
	Applications ApplicationsConfig `yaml:"applications"`
	Log          LogConfig          `yaml:"log"`
}

// LogConfig configures the process logger created in the composition root.
type LogConfig struct {
	Level  string `yaml:"level" env:"LOG_LEVEL"`
	Format string `yaml:"format" env:"LOG_FORMAT"`
}

// AppConfig configures HTTP server bindings, CORS, timeouts, and local artifact paths.
type AppConfig struct {
	ID                    string        `yaml:"id" env:"APP_ID"`
	Host                  string        `yaml:"host" env:"APP_HOST"`
	Port                  string        `yaml:"port" env:"API_PORT"`
	Environment           string        `yaml:"env" env:"APP_ENV"`
	OwnerUserID           int           `yaml:"owner_user_id" env:"TELEGRAM_CHAT_ID"`
	ProfileXMLPath        string        `yaml:"profile_xml_path" env:"PROFILE_XML_PATH"`
	CoverLetterPromptPath string        `yaml:"cover_letter_prompt_path" env:"COVER_LETTER_PROMPT_PATH"`
	AllowedOrigins        []string      `yaml:"allowed_origins" env:"CORS_ALLOWED_ORIGINS"`
	ReadTimeout           time.Duration `yaml:"read_timeout" env:"HTTP_READ_TIMEOUT"`
	WriteTimeout          time.Duration `yaml:"write_timeout" env:"HTTP_WRITE_TIMEOUT"`
	IdleTimeout           time.Duration `yaml:"idle_timeout" env:"HTTP_IDLE_TIMEOUT"`
	ShutdownTimeout       time.Duration `yaml:"shutdown_timeout" env:"HTTP_SHUTDOWN_TIMEOUT"`
}

// PostgresConfig configures PostgreSQL connectivity via DSN or discrete fields.
type PostgresConfig struct {
	DSN      string `yaml:"dsn" env:"PG_DSN"`
	Host     string `yaml:"host" env:"POSTGRES_HOST"`
	Port     int    `yaml:"port" env:"POSTGRES_PORT"`
	User     string `yaml:"user" env:"POSTGRES_USER"`
	Password string `yaml:"-" env:"POSTGRES_PASSWORD"`
	DBName   string `yaml:"db_name" env:"POSTGRES_DB"`
}

// GetConnectionString builds a lib/pq connection string from DSN or host/port/user/password/dbname.
func (pc PostgresConfig) GetConnectionString() string {
	if pc.DSN != "" {
		return pc.DSN
	}

	if strings.HasPrefix(pc.Host, "/") {
		return fmt.Sprintf(
			"host=%s user=%s password=%s dbname=%s sslmode=disable",
			pc.Host, pc.User, pc.Password, pc.DBName,
		)
	}

	return fmt.Sprintf(
		"postgres://%s:%s@%s:%d/%s?sslmode=disable",
		pc.User, pc.Password, pc.Host, pc.Port, pc.DBName,
	)
}

// OpenAIConfig configures OpenAI client authentication and model selection.
type OpenAIConfig struct {
	APIKey           string `yaml:"-" env:"OPENAI_API_KEY"`
	BaseURL          string `yaml:"base_url" env:"OPENAI_BASE_URL"`
	ApplicationModel string `yaml:"application_model" env:"OPENAI_APPLICATION_MODEL"`
	DiscussionModel  string `yaml:"discussion_model" env:"OPENAI_DISCUSSION_MODEL"`
	SummaryModel     string `yaml:"summary_model" env:"OPENAI_SUMMARY_MODEL"`
	ReasoningEffort  string `yaml:"reasoning_effort" env:"OPENAI_REASONING_EFFORT"`
	MaxOutputTokens  int64  `yaml:"max_output_tokens" env:"OPENAI_MAX_OUTPUT_TOKENS"`
}

// TypeSafeConfig configures the TypeSafe Jev client and block-selection threshold.
type TypeSafeConfig struct {
	APIKey               string        `yaml:"-" env:"TYPESAFE_API_KEY"`
	Model                string        `yaml:"model" env:"TYPESAFE_MODEL"`
	Timeout              time.Duration `yaml:"timeout" env:"TYPESAFE_TIMEOUT"`
	MaxRetries           int           `yaml:"max_retries" env:"TYPESAFE_MAX_RETRIES"`
	RejectBlockThreshold float64       `yaml:"reject_block_threshold" env:"TYPESAFE_REJECT_BLOCK_THRESHOLD"`
}

// WorkersConfig configures classification/summary workers and discussion window bounds.
type WorkersConfig struct {
	ClassificationInterval    time.Duration `yaml:"classification_interval" env:"CLASSIFICATION_INTERVAL"`
	ClassificationLookback    time.Duration `yaml:"classification_lookback" env:"CLASSIFICATION_LOOKBACK"`
	ClassificationBatchLimit  int           `yaml:"classification_batch_limit" env:"CLASSIFICATION_BATCH_LIMIT"`
	SummaryPollInterval       time.Duration `yaml:"summary_poll_interval" env:"SUMMARY_POLL_INTERVAL"`
	SummaryBatchSize          int           `yaml:"summary_batch_size" env:"SUMMARY_BATCH_SIZE"`
	DiscussionHistoryMessages int           `yaml:"discussion_history_messages" env:"DISCUSSION_HISTORY_MESSAGES"`
	DiscussionHistoryChars    int           `yaml:"discussion_history_chars" env:"DISCUSSION_HISTORY_CHARS"`
}

// MatchesConfig identifies the active matching model, pipeline version, and iteration.
type MatchesConfig = repositories.MatchesConfig

// ApplicationsConfig identifies the active application generation version and iteration.
type ApplicationsConfig = repositories.ApplicationsConfig

// RepositoryConfig returns the repository-scoped subset of Config.
func (c *Config) RepositoryConfig() *repositories.Config {
	if c == nil {
		return nil
	}

	return &repositories.Config{
		Matches:      c.Matches,
		Applications: c.Applications,
	}
}

// ApplyDefaults populates zero-valued runtime configuration fields with defaults.
func (c *Config) ApplyDefaults() {
	if c == nil {
		return
	}

	c.applyAppDefaults()
	c.applyPostgresAndProviderDefaults()
	c.applyVersionAndWorkerDefaults()

	setDefaultString(&c.Log.Level, defaultLogLevel)
	setDefaultString(&c.Log.Format, defaultLogFormat)
}

func (c *Config) applyAppDefaults() {
	setDefaultString(&c.App.ID, defaultAppID)
	setDefaultString(&c.App.Host, defaultAppHost)
	setDefaultString(&c.App.Port, defaultAppPort)
	setDefaultString(&c.App.Environment, defaultAppEnv)

	if c.App.OwnerUserID <= 0 {
		c.App.OwnerUserID = defaultOwnerUserID
	}

	setDefaultString(&c.App.ProfileXMLPath, defaultProfileXMLPath)
	setDefaultString(&c.App.CoverLetterPromptPath, defaultCoverLetterPromptPath)

	if len(c.App.AllowedOrigins) == 0 {
		c.App.AllowedOrigins = []string{"http://localhost:5173", "http://127.0.0.1:5173"}
	}

	setDefaultDuration(&c.App.ReadTimeout, defaultHTTPReadTimeout)
	setDefaultDuration(&c.App.WriteTimeout, defaultHTTPWriteTimeout)
	setDefaultDuration(&c.App.IdleTimeout, defaultHTTPIdleTimeout)
	setDefaultDuration(&c.App.ShutdownTimeout, defaultShutdownTimeout)
}

func (c *Config) applyPostgresAndProviderDefaults() {
	setDefaultString(&c.Postgres.Host, defaultPostgresHost)

	if c.Postgres.Port <= 0 {
		c.Postgres.Port = defaultPostgresPort
	}

	setDefaultString(&c.Postgres.User, defaultPostgresUser)
	setDefaultString(&c.Postgres.Password, defaultPostgresPassword)
	setDefaultString(&c.Postgres.DBName, defaultPostgresDBName)

	setDefaultString(&c.OpenAI.ApplicationModel, defaultOpenAIApplicationModel)
	setDefaultString(&c.OpenAI.DiscussionModel, defaultOpenAIDiscussionModel)
	setDefaultString(&c.OpenAI.SummaryModel, defaultOpenAISummaryModel)
	setDefaultString(&c.OpenAI.ReasoningEffort, defaultOpenAIReasoningEffort)

	if c.OpenAI.MaxOutputTokens <= 0 {
		c.OpenAI.MaxOutputTokens = defaultOpenAIMaxOutputTokens
	}
}

func (c *Config) applyVersionAndWorkerDefaults() {
	setDefaultString(&c.Matches.Model, defaultMatchesModel)
	setDefaultString(&c.Matches.CurrentVersion, defaultPipelineVersion)
	setDefaultString(&c.Matches.MinAcceptedVersion, defaultMinAcceptedVersion)
	setDefaultString(&c.Applications.CurrentVersion, c.Matches.CurrentVersion)
	setDefaultString(&c.TypeSafe.Model, c.Matches.Model)
	setDefaultDuration(&c.TypeSafe.Timeout, defaultTypeSafeTimeout)

	if c.TypeSafe.MaxRetries <= 0 {
		c.TypeSafe.MaxRetries = defaultTypeSafeMaxRetries
	}

	if c.TypeSafe.RejectBlockThreshold <= 0 {
		c.TypeSafe.RejectBlockThreshold = defaultRejectBlockThreshold
	}

	setDefaultDuration(&c.Workers.ClassificationInterval, defaultClassificationInterval)
	setDefaultDuration(&c.Workers.ClassificationLookback, defaultClassificationLookback)

	if c.Workers.ClassificationBatchLimit <= 0 {
		c.Workers.ClassificationBatchLimit = defaultClassificationBatchLimit
	}

	setDefaultDuration(&c.Workers.SummaryPollInterval, defaultSummaryPollInterval)

	if c.Workers.SummaryBatchSize <= 0 {
		c.Workers.SummaryBatchSize = defaultSummaryBatchSize
	}

	if c.Workers.DiscussionHistoryMessages <= 0 {
		c.Workers.DiscussionHistoryMessages = defaultDiscussionHistoryMessages
	}

	if c.Workers.DiscussionHistoryChars <= 0 {
		c.Workers.DiscussionHistoryChars = defaultDiscussionHistoryChars
	}
}

func setDefaultString(dst *string, fallback string) {
	if *dst == "" {
		*dst = fallback
	}
}

func setDefaultDuration(dst *time.Duration, fallback time.Duration) {
	if *dst <= 0 {
		*dst = fallback
	}
}

// LoadConfigPath returns YAML_CFG_PATH or CONFIG_PATH if set, or empty string for env-only loading.
func LoadConfigPath() string {
	if path := os.Getenv("YAML_CFG_PATH"); path != "" {
		return path
	}

	return os.Getenv("CONFIG_PATH")
}

// LoadConfig reads one YAML document with environment overrides. Unknown keys and
// unreadable or malformed files are errors. An empty path explicitly loads only
// environment variables; file errors never trigger an environment-only fallback.
func LoadConfig(path string) (*Config, error) {
	var cfg Config

	if path != "" {
		if err := readConfigYAML(path, &cfg); err != nil {
			return nil, err
		}
	}

	if err := cleanenv.ReadEnv(&cfg); err != nil {
		return nil, fmt.Errorf("load configuration from environment: %w", err)
	}

	return &cfg, nil
}

func readConfigYAML(path string, cfg *Config) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read YAML configuration: %w", err)
	}

	decoder := yaml.NewDecoder(bytes.NewReader(data))
	decoder.KnownFields(true)

	if err := decoder.Decode(cfg); err != nil {
		return fmt.Errorf("decode YAML configuration: %w", err)
	}

	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		if err != nil {
			return fmt.Errorf("decode trailing YAML configuration: %w", err)
		}

		return ErrMultipleConfigDocuments
	}

	return nil
}
