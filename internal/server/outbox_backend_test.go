package server

import (
	"os"
	"testing"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	outboxmysql "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/mysql"
)

func TestBuildOutboxRepoMySQL(t *testing.T) {
	_, _, err := buildOutboxRepo(t.Context(), nil, EnvCfg{OutboxBackend: "mysql"})
	require.ErrorContains(t, err, "FC_OUTBOX_MYSQL_URL")
	_, _, err = buildOutboxRepo(t.Context(), nil, EnvCfg{OutboxBackend: "mariadb", OutboxMySQLURL: "mysql://app@db.example/"})
	require.ErrorContains(t, err, "names no database")
	_, _, err = buildOutboxRepo(t.Context(), nil, EnvCfg{OutboxBackend: "oracle"})
	require.ErrorContains(t, err, "postgres|mysql|mongo|sqlite")

	server := os.Getenv("FC_TEST_MYSQL_DSN")
	if server == "" {
		t.Skip("FC_TEST_MYSQL_DSN not set")
	}
	cfg, err := gomysql.ParseDSN(server)
	require.NoError(t, err)
	cfg.DBName = "mysql" // any database the server has; the repository only connects
	repo, closeRepo, err := buildOutboxRepo(t.Context(), nil, EnvCfg{OutboxBackend: "MySQL", OutboxMySQLURL: cfg.FormatDSN()})
	require.NoError(t, err)
	defer closeRepo()
	assert.IsType(t, &outboxmysql.Repository{}, repo)
	assert.True(t, repo.Healthy(t.Context()))
}
