package main

import (
	"context"
	"fmt"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/outbox"
	"github.com/flowcatalyst/flowcatalyst-go/internal/outbox/leader"
	outboxmysql "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/mysql"
	outboxpg "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/postgres"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/database"
)

// outboxRepo is what the poller needs of a source database's repository.
type outboxRepo interface {
	outbox.Repository
	outbox.ClaimRecoverer
	WaitForTable(ctx context.Context, opts outbox.WaitOptions) error
}

// outboxSource is the application database `fcdev outbox` polls: Postgres, or MySQL / MariaDB.
type outboxSource struct {
	kind string // "postgres" or "mysql"
	repo outboxRepo
	// name resolves the outbox (the table must exist) and returns its name for logs.
	name func(ctx context.Context) (string, error)
	// leadership builds the election of the outbox name resolved (call name first).
	leadership func(opts leader.Options) (*leader.Leadership, error)
	// standby drops the pooled connections a standby does not need.
	standby func()
	close   func()
}

// outboxSourceKind is the kind of database a source URL names: "mysql" for a mysql:// or
// mariadb:// URL or a Go MySQL DSN (user:pass@tcp(host:3306)/db), else "postgres". dbType
// (FC_OUTBOX_DB_TYPE), when set, decides.
func outboxSourceKind(sourceURL, dbType string) (string, error) {
	if t := strings.TrimSpace(dbType); t != "" {
		switch normalizeOutboxDBType(t) {
		case "postgres":
			return "postgres", nil
		case "mysql":
			return "mysql", nil
		default:
			return "", fmt.Errorf("FC_OUTBOX_DB_TYPE=%q: fcdev outbox polls postgres or mysql (mariadb)", dbType)
		}
	}
	s := strings.ToLower(strings.TrimSpace(sourceURL))
	if strings.HasPrefix(s, "mysql://") || strings.HasPrefix(s, "mariadb://") ||
		strings.Contains(s, "@tcp(") || strings.Contains(s, "@unix(") {
		return "mysql", nil
	}
	return "postgres", nil
}

func openOutboxSource(ctx context.Context, sourceURL, dbType string) (*outboxSource, error) {
	kind, err := outboxSourceKind(sourceURL, dbType)
	if err != nil {
		return nil, err
	}
	if kind == "mysql" {
		repo, err := outboxmysql.Open(ctx, sourceURL)
		if err != nil {
			return nil, fmt.Errorf("connect source: %w", err)
		}
		var lock outboxmysql.OutboxLock
		return &outboxSource{
			kind: kind, repo: repo,
			name: func(ctx context.Context) (string, error) {
				l, err := repo.Lock(ctx)
				lock = l
				return l.String(), err
			},
			leadership: func(opts leader.Options) (*leader.Leadership, error) { return repo.NewLeadership(lock, opts) },
			standby:    repo.DropIdle,
			close:      func() { _ = repo.Close() },
		}, nil
	}
	pool, err := database.NewPool(ctx, database.Config{URL: sourceURL})
	if err != nil {
		return nil, fmt.Errorf("connect source: %w", err)
	}
	repo := outboxpg.New(pool)
	var lock outboxpg.OutboxLock
	return &outboxSource{
		kind: kind, repo: repo,
		name: func(ctx context.Context) (string, error) {
			l, err := repo.Lock(ctx)
			lock = l
			return l.String(), err
		},
		leadership: func(opts leader.Options) (*leader.Leadership, error) {
			return outboxpg.NewLeadership(pool.Config().ConnConfig, lock, opts), nil
		},
		standby: pool.Reset,
		close:   pool.Close,
	}, nil
}
