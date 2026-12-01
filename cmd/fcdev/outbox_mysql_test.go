//go:build integration

package main

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/outboxsql"

	outboxpg "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/postgres"
)

// emptyMySQLDB creates an empty database on the server FC_TEST_MYSQL_DSN names (a Go MySQL DSN),
// skipping without it, and returns its mysql:// URL and a connection to it.
func emptyMySQLDB(t *testing.T) (string, *sql.DB) {
	t.Helper()
	server := os.Getenv("FC_TEST_MYSQL_DSN")
	if server == "" {
		t.Skip("FC_TEST_MYSQL_DSN not set")
	}
	cfg, err := gomysql.ParseDSN(server)
	require.NoError(t, err)
	cfg.DBName = ""
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := "obx_" + strings.ToLower(strings.NewReplacer("/", "_", "-", "_", "=", "_").Replace(t.Name()))
	name = name[:min(len(name), 60)]
	_, err = admin.ExecContext(t.Context(), "DROP DATABASE IF EXISTS `"+name+"`")
	require.NoError(t, err)
	_, err = admin.ExecContext(t.Context(), "CREATE DATABASE `"+name+"`")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+name+"`") })

	cfg.DBName = name
	cfg.ParseTime = true
	db, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	u := url.URL{Scheme: "mysql", User: url.UserPassword(cfg.User, cfg.Passwd), Host: cfg.Addr, Path: "/" + name}
	return u.String(), db
}

// Two `fcdev outbox` pollers against a MySQL application database the application has not
// migrated yet: they wait, the application's migration (the SDK's MySQL DDL) succeeds, one leads
// and delivers every row once and each group in order; when it stops, the other takes over.
func TestOutboxMySQLPollersWaitLeadAndTakeOver(t *testing.T) {
	logs := captureLog(t)
	dbURL, db := emptyMySQLDB(t)
	plat := newStubPlatform(t)
	wait := outboxpg.WaitOptions{CheckEvery: 50 * time.Millisecond, LogEvery: time.Minute}
	a := startPollerWith(t, wait, dbURL, plat.srv.URL, "--init-schema=false")
	b := startPollerWith(t, wait, dbURL, plat.srv.URL, "--init-schema=false")
	waitFor(t, logs, "waiting for the application to create outbox_messages")
	time.Sleep(300 * time.Millisecond)
	var tables int
	require.NoError(t, db.QueryRowContext(t.Context(),
		`SELECT COUNT(*) FROM information_schema.TABLES WHERE TABLE_SCHEMA = DATABASE()`).Scan(&tables))
	assert.Zero(t, tables, "the pollers must not create outbox_messages")

	_, err := db.ExecContext(t.Context(), outboxsql.CreateOutboxTableSQLMySQL)
	require.NoError(t, err, "the application's migration must succeed")
	waitFor(t, logs, "fcdev outbox started")
	waitFor(t, logs, "outbox leader: dispatching")

	write := func(prefix string, groups, perGroup int) []string {
		var ids []string
		at := time.Now().UTC().Add(-time.Minute)
		for seq := range perGroup {
			for g := range groups {
				id := fmt.Sprintf("%s%d-%03d", prefix, g, seq)
				_, err := db.ExecContext(t.Context(), `INSERT INTO outbox_messages (id, type, message_group, payload, created_at, updated_at)
					VALUES (?, 'EVENT', ?, ?, ?, ?)`, id, fmt.Sprintf("%s%d", prefix, g),
					fmt.Sprintf(`{"id":%q,"type":"shop:orders:order:created","source":"shop","data":{}}`, id),
					at.Add(time.Duration(seq)*time.Millisecond), at)
				require.NoError(t, err)
				ids = append(ids, id)
			}
		}
		return ids
	}
	remaining := func() int {
		var n int
		require.NoError(t, db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM outbox_messages`).Scan(&n))
		return n
	}
	inOrder := func(ids []string) {
		got := plat.delivered()
		for _, id := range ids {
			n := 0
			for _, d := range got {
				if d == id {
					n++
				}
			}
			assert.Equal(t, 1, n, "row %s delivered once", id)
		}
		latest := map[string]string{}
		for _, id := range got {
			g, _, _ := strings.Cut(id, "-")
			assert.Greater(t, id, latest[g], "group %s out of order", g)
			latest[g] = id
		}
	}

	first := write("g", 3, 10)
	eventually(t, 10*time.Second, "every row delivered", func() bool { return remaining() == 0 })
	inOrder(first)
	assert.Len(t, plat.delivered(), len(first), "each row delivered once")

	// the leader stops; the other poller takes over and delivers what is written next
	health := func(p *poller) int {
		res, err := http.Get("http://" + p.healthAddr(t) + "/health")
		if err != nil {
			return 0
		}
		_ = res.Body.Close()
		return res.StatusCode
	}
	assert.Equal(t, http.StatusOK, health(a))
	assert.Equal(t, http.StatusOK, health(b))
	require.NoError(t, a.stop(t, 10*time.Second))
	second := write("h", 2, 5)
	eventually(t, 10*time.Second, "the rows after the stop delivered", func() bool { return remaining() == 0 })
	inOrder(append(first, second...))
	require.NoError(t, b.stop(t, 10*time.Second))
}
