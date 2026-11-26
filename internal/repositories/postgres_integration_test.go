//go:build integration

package repositories_test

import (
	"context"
	"flag"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jmoiron/sqlx"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
)

var repositoryTestDB *sqlx.DB

func TestMain(m *testing.M) {
	flag.Parse()

	if flag.Lookup("test.run").Value.String() == "^$" {
		os.Exit(m.Run())
	}

	os.Exit(runRepositoryIntegrationTests(m))
}

func runRepositoryIntegrationTests(m *testing.M) int {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	container, err := postgres.Run(ctx, "",
		testcontainers.WithDockerfile(testcontainers.FromDockerfile{Context: "testdata"}),
		postgres.WithDatabase("repository_test"),
		postgres.WithUsername("postgres"),
		postgres.WithPassword("password"),
		postgres.WithInitScripts("testdata/jobs.sql"),
		postgres.BasicWaitStrategies(),
	)
	if container != nil {
		defer func() {
			if err := testcontainers.TerminateContainer(container); err != nil {
				fmt.Fprintln(os.Stderr, err)
			}
		}()
	}

	if err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}

	dsn, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}

	repositoryTestDB, err = sqlx.ConnectContext(ctx, "postgres", dsn)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)

		return 1
	}

	defer func() {
		if err := repositoryTestDB.Close(); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}()

	return m.Run()
}

func resetRepositoryTestDB(t *testing.T) {
	t.Helper()

	_, err := repositoryTestDB.ExecContext(t.Context(), `
		TRUNCATE discussion_messages, applications, matches, jobs, companies, evidence, users
		RESTART IDENTITY CASCADE
	`)
	require.NoError(t, err)
}
