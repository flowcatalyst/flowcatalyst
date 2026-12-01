package mysql

// Leadership of one outbox on MySQL and MariaDB (the election is internal/outbox/leader).
//
// The leader holds a named lock, GET_LOCK(name, 0), on a connection of its own. A named lock
// belongs to the session: it is released when the session ends, however it ends. The lock
// connection runs with wait_timeout set to two leases, so the server closes it, and releases the
// lock, by its own clock once the leader goes quiet for that long. Each confirmation checks that
// IS_USED_LOCK(name) is still this connection's CONNECTION_ID(), so a proxy that moved the
// session to another server connection (ProxySQL with multiplexing, RDS Proxy) is caught.
//
// Named locks are per server, not per database, so the name is a hash of the database and table:
// fcob_<16 hex digits>, within MySQL's 64-character limit. Every poller of an outbox must reach
// the same server (the primary): a named lock is not shared across a Galera or Group
// Replication cluster's nodes.

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"time"

	gomysql "github.com/go-sql-driver/mysql"

	"github.com/flowcatalyst/flowcatalyst-go/internal/outbox/leader"
)

// OutboxLock names one outbox and its named lock.
type OutboxLock struct {
	Database string
	Table    string
	// Name is the GET_LOCK name.
	Name string
}

// String is the outbox's name for logs: database.table.
func (k OutboxLock) String() string { return k.Database + "." + k.Table }

// Lock returns the lock of the outbox_messages table in the connection's database. The table must
// exist.
func (r *Repository) Lock(ctx context.Context) (OutboxLock, error) {
	var dbName sql.NullString
	var found int
	err := r.db.QueryRowContext(ctx, `
SELECT DATABASE(), COUNT(*) FROM information_schema.TABLES
 WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'outbox_messages'`).Scan(&dbName, &found)
	if err != nil {
		return OutboxLock{}, err
	}
	if !dbName.Valid || dbName.String == "" {
		return OutboxLock{}, errors.New("the connection has no database selected; name one in the database URL")
	}
	if found == 0 {
		return OutboxLock{}, errors.New("outbox_messages does not exist")
	}
	h := fnv.New64a()
	_, _ = h.Write([]byte(dbName.String + ".outbox_messages"))
	return OutboxLock{Database: dbName.String, Table: "outbox_messages", Name: fmt.Sprintf("fcob_%016x", h.Sum64())}, nil
}

// NewLeadership prepares an election for lock among pollers connecting like r. r must come from
// [Open].
func (r *Repository) NewLeadership(lock OutboxLock, opts leader.Options) (*leader.Leadership, error) {
	if r.cfg == nil {
		return nil, errors.New("mysql outbox: leadership needs a repository from Open")
	}
	opts = leader.WithDefaults(opts)
	cfg := r.cfg.Clone()
	// performance_schema.session_connect_attrs shows it.
	cfg.ConnectionAttributes = "program_name:" + opts.ApplicationName
	opts.LogAttrs = append(opts.LogAttrs, "lock_name", lock.Name)
	dial := func(ctx context.Context, serverTimeout time.Duration) (leader.Session, error) {
		return dialSession(ctx, cfg, lock, serverTimeout)
	}
	return leader.New(lock.String(), dial, opts), nil
}

// session holds the named lock on a connection of its own (a one-connection pool, closed with it,
// so the connection never goes back to a pool still holding the lock).
type session struct {
	db   *sql.DB
	conn *sql.Conn
	lock OutboxLock
	id   int64 // CONNECTION_ID() the lock was taken on
}

func dialSession(ctx context.Context, cfg *gomysql.Config, lock OutboxLock, serverTimeout time.Duration) (*session, error) {
	connector, err := gomysql.NewConnector(cfg)
	if err != nil {
		return nil, err
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(1)
	conn, err := db.Conn(ctx)
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	// The server closes the session, releasing the lock, once it is silent this long.
	secs := max(1, int64(math.Ceil(serverTimeout.Seconds())))
	if _, err := conn.ExecContext(ctx, fmt.Sprintf("SET SESSION wait_timeout = %d", secs)); err != nil {
		_ = conn.Close()
		_ = db.Close()
		return nil, err
	}
	return &session{db: db, conn: conn, lock: lock}, nil
}

func (s *session) TryAcquire(ctx context.Context) (bool, error) {
	var got sql.NullInt64
	if err := s.conn.QueryRowContext(ctx, `SELECT GET_LOCK(?, 0), CONNECTION_ID()`, s.lock.Name).Scan(&got, &s.id); err != nil {
		return false, err
	}
	if !got.Valid {
		return false, fmt.Errorf("GET_LOCK(%s) failed", s.lock.Name)
	}
	return got.Int64 == 1, nil
}

func (s *session) Confirm(ctx context.Context) error {
	var id int64
	var holder sql.NullInt64
	if err := s.conn.QueryRowContext(ctx, `SELECT CONNECTION_ID(), IS_USED_LOCK(?)`, s.lock.Name).Scan(&id, &holder); err != nil {
		return err
	}
	if id != s.id {
		return fmt.Errorf("%w (connection id %d, now %d)", leader.ErrNotOneBackend, s.id, id)
	}
	if !holder.Valid || holder.Int64 != id {
		return fmt.Errorf("lock %s is no longer held by this connection", s.lock.Name)
	}
	return nil
}

func (s *session) Release(ctx context.Context) error {
	_, err := s.conn.ExecContext(ctx, `SELECT RELEASE_LOCK(?)`, s.lock.Name)
	return err
}

func (s *session) Close(context.Context) error {
	err := s.conn.Close()
	return errors.Join(err, s.db.Close())
}
