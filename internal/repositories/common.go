package repositories

import "errors"

var (
	ErrNilDB     = errors.New("db cannot be nil")
	ErrNilConfig = errors.New("config cannot be nil")
	ErrNilLogger = errors.New("logger cannot be nil")
)

// Config holds repository-level runtime version and iteration settings.
type Config struct {
	Matches      MatchesConfig      `yaml:"matches"`
	Applications ApplicationsConfig `yaml:"applications"`
}

// MatchesConfig identifies the active matching model, pipeline version, and iteration.
type MatchesConfig struct {
	Model              string `yaml:"model" env:"MATCHES_MODEL"`
	CurrentVersion     string `yaml:"current_version" env:"MATCHES_CURRENT_VERSION"`
	MinAcceptedVersion string `yaml:"min_accepted_version" env:"MATCHES_MIN_ACCEPTED_VERSION"`
	Iteration          int    `yaml:"iteration" env:"MATCHES_ITERATION"`
}

// ApplicationsConfig identifies the active application generation version and iteration.
type ApplicationsConfig struct {
	CurrentVersion string `yaml:"current_version" env:"APPLICATIONS_CURRENT_VERSION"`
	Iteration      int    `yaml:"iteration" env:"APPLICATIONS_ITERATION"`
}
