package internal_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"dorker/internal"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func clearConfigEnvironment(t *testing.T) {
	t.Helper()

	for _, name := range []string{
		"MATCHES_MODEL", "MATCHES_CURRENT_VERSION", "MATCHES_MIN_ACCEPTED_VERSION",
		"MATCHES_ITERATION", "APPLICATIONS_CURRENT_VERSION", "APPLICATIONS_ITERATION",
		"LOG_LEVEL", "LOG_FORMAT",
	} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}
}

func TestLoadConfigYAMLAndEnvironmentOverrides(t *testing.T) {
	clearConfigEnvironment(t)
	t.Setenv("MATCHES_MODEL", "override-model")
	t.Setenv("APPLICATIONS_ITERATION", "7")
	t.Setenv("LOG_LEVEL", "debug")

	path := filepath.Join(t.TempDir(), "config.yaml")
	require.NoError(t, os.WriteFile(path, []byte(`
matches:
  model: yaml-model
  current_version: 1.2.0
  min_accepted_version: 1.1.0
  iteration: 3
applications:
  current_version: 2.0.0
  iteration: 4
log:
  level: warn
  format: text
`), 0o600))

	cfg, err := internal.LoadConfig(path)
	require.NoError(t, err)
	require.NotNil(t, cfg)
	assert.Equal(t, internal.MatchesConfig{
		Model: "override-model", CurrentVersion: "1.2.0", MinAcceptedVersion: "1.1.0", Iteration: 3,
	}, cfg.Matches)
	assert.Equal(t, internal.ApplicationsConfig{CurrentVersion: "2.0.0", Iteration: 7}, cfg.Applications)
	assert.Equal(t, internal.LogConfig{Level: "debug", Format: "text"}, cfg.Log)
}

func TestLoadConfigEnvironmentOnly(t *testing.T) {
	clearConfigEnvironment(t)
	t.Setenv("MATCHES_CURRENT_VERSION", "1.2.0")
	t.Setenv("MATCHES_ITERATION", "2")
	t.Setenv("APPLICATIONS_CURRENT_VERSION", "1.0.0")
	t.Setenv("LOG_FORMAT", "text")

	cfg, err := internal.LoadConfig("")
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", cfg.Matches.CurrentVersion)
	assert.Equal(t, 2, cfg.Matches.Iteration)
	assert.Empty(t, cfg.Matches.MinAcceptedVersion)
	assert.Equal(t, "1.0.0", cfg.Applications.CurrentVersion)
	cfg.ApplyDefaults()
	assert.Equal(t, internal.LogConfig{Level: "info", Format: "text"}, cfg.Log)
}

func TestLoadConfigDoesNotHideFileErrors(t *testing.T) {
	clearConfigEnvironment(t)
	t.Setenv("MATCHES_CURRENT_VERSION", "1.2.0")

	cfg, err := internal.LoadConfig(filepath.Join(t.TempDir(), "missing.yaml"))
	require.Error(t, err)
	assert.True(t, errors.Is(err, os.ErrNotExist))
	assert.Nil(t, cfg)

	path := filepath.Join(t.TempDir(), "invalid.yaml")
	require.NoError(t, os.WriteFile(path, []byte("matches: ["), 0o600))

	cfg, err = internal.LoadConfig(path)
	require.Error(t, err)
	assert.Nil(t, cfg)
}

func TestLoadConfigRejectsInvalidEnvironment(t *testing.T) {
	clearConfigEnvironment(t)
	t.Setenv("MATCHES_ITERATION", "not-an-integer")

	cfg, err := internal.LoadConfig("")
	require.Error(t, err)
	assert.Nil(t, cfg)
}

func TestLoadConfigRejectsUnknownKeysAndExtraDocuments(t *testing.T) {
	clearConfigEnvironment(t)
	t.Setenv("MATCHES_CURRENT_VERSION", "1.2.0")

	for _, tt := range []struct {
		name string
		yaml string
	}{
		{name: "unknown root key", yaml: "matchess: {}"},
		{name: "unknown nested key", yaml: "matches:\n  unexpected_option: 1.0.0"},
		{name: "duplicate key", yaml: "matches: {}\nmatches: {}"},
		{name: "extra document", yaml: "matches: {}\n---\napplications: {}"},
		{name: "empty extra document", yaml: "matches: {}\n---\n"},
		{name: "empty file", yaml: ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.yaml")
			require.NoError(t, os.WriteFile(path, []byte(tt.yaml), 0o600))

			cfg, err := internal.LoadConfig(path)
			require.Error(t, err)
			assert.Nil(t, cfg)
		})
	}
}

func TestConfigDefaultsConnectionStringAndConfigPath(t *testing.T) {
	clearConfigEnvironment(t)

	cfg, err := internal.LoadConfig("")
	require.NoError(t, err)

	cfg.ApplyDefaults()
	assert.Equal(t, "dorker-api", cfg.App.ID)
	assert.Equal(t, internal.LogConfig{Level: "info", Format: "json"}, cfg.Log)
	assert.Equal(t, "127.0.0.1", cfg.App.Host)
	assert.Equal(t, "8000", cfg.App.Port)
	assert.Equal(t, 975840884, cfg.App.OwnerUserID)
	assert.Equal(t, []string{"http://localhost:5173", "http://127.0.0.1:5173"}, cfg.App.AllowedOrigins)
	assert.Equal(t, "jev-1.14.0", cfg.Matches.Model)
	assert.Equal(t, "0.3.1", cfg.Matches.CurrentVersion)
	assert.Equal(t, "0.3.0", cfg.Matches.MinAcceptedVersion)
	assert.Equal(t, "0.3.1", cfg.Applications.CurrentVersion)
	assert.Equal(t, "jev-1.14.0", cfg.TypeSafe.Model)
	assert.Equal(t, 0.65, cfg.TypeSafe.RejectBlockThreshold)
	assert.Equal(t, "postgres://postgres:password@localhost:5432/dorker_db?sslmode=disable", cfg.Postgres.GetConnectionString())

	cfg.Postgres.Host = "/var/run/postgresql"
	assert.Equal(t, "host=/var/run/postgresql user=postgres password=password dbname=dorker_db sslmode=disable", cfg.Postgres.GetConnectionString())

	cfg.Postgres.DSN = "postgres://custom:pw@db:5432/app?sslmode=require"
	assert.Equal(t, "postgres://custom:pw@db:5432/app?sslmode=require", cfg.Postgres.GetConnectionString())

	t.Setenv("CONFIG_PATH", "/tmp/fallback.yaml")
	assert.Equal(t, "/tmp/fallback.yaml", internal.LoadConfigPath())

	t.Setenv("YAML_CFG_PATH", "/tmp/primary.yaml")
	assert.Equal(t, "/tmp/primary.yaml", internal.LoadConfigPath())
}
