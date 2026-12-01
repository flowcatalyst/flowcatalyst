package postgres

// Leadership of one outbox, held in the source database.
//
// Design note. Every poller of an outbox shares exactly one thing: the database that holds
// outbox_messages. The leader holds a transaction-level advisory lock,
// pg_try_advisory_xact_lock(classid, objid), inside a transaction it keeps open on a
// connection of its own. No table is needed, so the poller still runs no DDL. The leader runs a
// statement in that transaction every Lease/5 to confirm it still holds the lock, and treats
// itself as the leader only until Lease after the last confirmation was sent. The transaction
// carries SET LOCAL idle_in_transaction_session_timeout = 2*Lease, so the server ends it, and
// releases the lock, by its own clock once the leader goes quiet for that long, whatever the
// cause: the process died without closing its socket, a network partition, a paused process,
// a hung confirmation loop. A new holder waits Lease*6/5 after acquiring the lock before it
// dispatches, which covers every other way the lock can go (an administrator ending the
// session, a failover, a pooler closing the server connection): the old leader stopped
// dispatching by then, by its own clock.
//
// Why a transaction lock and not a session lock (pg_try_advisory_lock): a transaction-mode
// connection pooler (PgBouncer pool_mode=transaction, Supavisor, pgcat) can run each statement
// of a session on a different server connection, so a session lock is taken on one server
// connection and outlives the client (PgBouncer lists session advisory locks as unsupported in
// transaction mode). A transaction is always kept on one server connection, by every pooler, so
// an open transaction holding an xact lock works through all of them; RDS Proxy does not pin a
// session for xact locks. Each confirmation also checks that pg_backend_pid() and now() (the
// transaction's start) are the ones the lock was taken with, so a pooler that broke this would
// be caught. A statement-mode pooler refuses transactions: the poller exits with an error.
//
// The open transaction is cheap: in READ COMMITTED with no xid and nothing but function calls
// it holds no snapshot between statements (pg_stat_activity.backend_xmin is NULL), so it holds
// back no vacuum, and it holds no relation lock, so it blocks no DDL (CREATE INDEX CONCURRENTLY
// skips backends without an xmin). transaction_timeout (PostgreSQL 17+) is set to 0 for it.
//
// The lock is keyed to the outbox: classid is a fixed constant, objid a hash of the schema and
// table outbox_messages resolves to. Advisory locks are per database already, so two
// databases on one server never collide, and two schemas of one database get their own keys.

import (
	"context"
	"errors"
	"fmt"
	"hash/fnv"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/outbox/leader"
)

// LockClassID is the classid of every outbox leadership lock ("fcOB").
const LockClassID int32 = 0x66634f42

// OutboxLock names one outbox and its advisory lock.
type OutboxLock struct {
	Database string
	Schema   string
	Table    string
	ObjID    int32
}

// String is the outbox's name for logs: database.schema.table.
func (k OutboxLock) String() string { return k.Database + "." + k.Schema + "." + k.Table }

// Lock returns the lock of the outbox_messages table this repository's SQL resolves to (the
// connection's search_path). The table must exist.
func (r *Repository) Lock(ctx context.Context) (OutboxLock, error) {
	var k OutboxLock
	err := r.pool.QueryRow(ctx, `
SELECT current_database(), n.nspname, c.relname
  FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
 WHERE c.oid = to_regclass('outbox_messages')`).Scan(&k.Database, &k.Schema, &k.Table)
	if errors.Is(err, pgx.ErrNoRows) {
		return k, errors.New("outbox_messages does not exist")
	}
	if err != nil {
		return k, err
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(k.Schema + "." + k.Table))
	k.ObjID = int32(h.Sum32()) //nolint:gosec // G115: the hash's bits are the key; wrapping is intended
	return k, nil
}

// The election itself is internal/outbox/leader; these names keep this package's API.
type (
	// Role is where a poller stands in the election.
	Role = leader.Role
	// LeaderOptions tunes a [Leadership].
	LeaderOptions = leader.Options
	// LeaderStatus is a snapshot of a [Leadership].
	LeaderStatus = leader.Status
	// Leadership elects one leader among the pollers of one outbox.
	Leadership = leader.Leadership
)

// Roles.
const (
	RoleConnecting = leader.RoleConnecting
	RoleStandby    = leader.RoleStandby
	RoleTakingOver = leader.RoleTakingOver
	RoleLeader     = leader.RoleLeader
)

// Fatal errors of [Leadership.Run]: the poller cannot carry on and should exit.
var (
	ErrStalled          = leader.ErrStalled
	ErrStatementPooling = errors.New("the source database connection refuses transactions (a statement-mode pooler?); outbox leadership needs a direct connection, a session- or transaction-mode pooler, or leadership off")
	ErrNotOneBackend    = leader.ErrNotOneBackend
)

// NewLeadership prepares an election for lock among pollers connecting with cfg (copied; the
// copy uses the simple protocol, so that no prepared statement outlives a pooler's transaction).
func NewLeadership(cfg *pgx.ConnConfig, lock OutboxLock, opts LeaderOptions) *Leadership {
	opts = leader.WithDefaults(opts)
	c := cfg.Copy()
	c.DefaultQueryExecMode = pgx.QueryExecModeSimpleProtocol
	c.RuntimeParams["application_name"] = opts.ApplicationName
	opts.LogAttrs = append(opts.LogAttrs, "lock_classid", LockClassID, "lock_objid", lock.ObjID)
	lease := opts.Lease
	dial := func(ctx context.Context, serverTimeout time.Duration) (leader.Session, error) {
		conn, err := pgx.ConnectConfig(ctx, c)
		if err != nil {
			return nil, err
		}
		return &pgSession{
			conn: conn, lock: lock, lease: lease, serverTimeout: serverTimeout,
			pg17: serverMajor(conn) >= 17,
		}, nil
	}
	return leader.New(lock.String(), dial, opts)
}

// pgSession holds the lock in a transaction it keeps open on its connection.
type pgSession struct {
	conn          *pgx.Conn
	lock          OutboxLock
	lease         time.Duration
	serverTimeout time.Duration
	pg17          bool

	pid    int32
	xstart time.Time
}

// TryAcquire opens a transaction and tries the lock in it. Holding, it bounds the transaction
// with the server's idle-in-transaction timeout and remembers the backend pid and the
// transaction's start; not holding, it rolls back.
func (s *pgSession) TryAcquire(ctx context.Context) (bool, error) {
	if _, err := s.conn.Exec(ctx, "BEGIN"); err != nil {
		if m := strings.ToLower(err.Error()); strings.Contains(m, "statement pooling") || strings.Contains(m, "transaction blocks not allowed") {
			return false, leader.Fatal(fmt.Errorf("%w: %w", ErrStatementPooling, err))
		}
		return false, err
	}
	var got bool
	if err := s.conn.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1, $2), pg_backend_pid(), now()`,
		LockClassID, s.lock.ObjID).Scan(&got, &s.pid, &s.xstart); err != nil {
		return false, err
	}
	if !got {
		_, err := s.conn.Exec(ctx, "ROLLBACK")
		return false, err
	}
	q := `SELECT set_config('idle_in_transaction_session_timeout', $1, true), set_config('statement_timeout', $2, true)`
	if s.pg17 {
		q += `, set_config('transaction_timeout', '0', true)`
	}
	if _, err := s.conn.Exec(ctx, q, strconv.FormatInt(s.serverTimeout.Milliseconds(), 10),
		strconv.FormatInt(s.lease.Milliseconds(), 10)); err != nil {
		return false, err
	}
	return true, nil
}

// Confirm runs a statement in the lock's transaction and checks that it is still the
// transaction (and the server connection) the lock was taken in.
func (s *pgSession) Confirm(ctx context.Context) error {
	var p int32
	var x time.Time
	if err := s.conn.QueryRow(ctx, `SELECT pg_backend_pid(), now()`).Scan(&p, &x); err != nil {
		return err
	}
	if p != s.pid || !x.Equal(s.xstart) {
		return fmt.Errorf("%w (backend pid %d, now %d)", ErrNotOneBackend, s.pid, p)
	}
	return nil
}

// Release ends the lock's transaction.
func (s *pgSession) Release(ctx context.Context) error {
	_, err := s.conn.Exec(ctx, "ROLLBACK")
	return err
}

func (s *pgSession) Close(ctx context.Context) error { return s.conn.Close(ctx) }

func serverMajor(conn *pgx.Conn) int {
	v := conn.PgConn().ParameterStatus("server_version")
	n, _ := strconv.Atoi(strings.SplitN(strings.SplitN(v, ".", 2)[0], " ", 2)[0])
	return n
}
