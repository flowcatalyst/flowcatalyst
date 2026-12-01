// Package mysql is the MySQL- and MariaDB-backed outbox repository. It reads the table the SDK
// MySQL migration creates (clients/*/migrations/mysql/001_create_outbox_messages.sql,
// outboxsql.CreateOutboxTableSQLMySQL) and matches the claim, block-on-error, marker and
// crash-recovery semantics of the Postgres backend.
//
// It needs MySQL 8.0 or later, or MariaDB 10.6 or later: the claim is SELECT ... FOR UPDATE SKIP
// LOCKED.
//
// Notes on MySQL that shaped it:
//   - The claim runs at READ COMMITTED. At MySQL's default, REPEATABLE READ, a locking read takes
//     gap locks on the index ranges it scans, which would make the application's own inserts into
//     outbox_messages wait for the claim.
//   - Every connection runs with time_zone '+00:00' and reads DATETIME values as UTC, so the times
//     the processor writes (updated_at at a claim) and compares (crash recovery) are one clock.
//   - The SDK table's collation is case-insensitive (utf8mb4_unicode_ci); the error_message
//     markers are compared byte for byte.
//   - error_message is TEXT (64 KiB): a longer message is cut, and an invalid UTF-8 sequence
//     replaced, rather than failing the update in strict mode.
package mysql

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	gomysql "github.com/go-sql-driver/mysql"

	"github.com/flowcatalyst/go-sdk/outboxsql"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/outbox"
)

const (
	// maxIDBatch bounds the ids bound in one IN (...) list (MySQL allows 65535 placeholders).
	maxIDBatch = 1000
	// maxErrorBytes is the most error_message text the processor writes: TEXT holds 65535 bytes,
	// and the markers MarkSkipped and MarkLegacyRefusals prefix later need room.
	maxErrorBytes = 65000
)

var (
	_ outbox.Repository     = (*Repository)(nil)
	_ outbox.ClaimRecoverer = (*Repository)(nil)
)

// Repository is the MySQL outbox repository.
type Repository struct {
	db  *sql.DB
	cfg *gomysql.Config // nil for New: no leadership sessions
}

// Open connects to the database dsn names: a URL (mysql://user:pass@host:3306/db?param=value,
// mariadb:// too) or a Go MySQL DSN (user:pass@tcp(host:3306)/db). The database must be named.
// The connection is set to UTC whatever dsn says (see the package comment). Close closes it.
func Open(ctx context.Context, dsn string) (*Repository, error) {
	cfg, err := ParseDSN(dsn)
	if err != nil {
		return nil, err
	}
	connector, err := gomysql.NewConnector(cfg)
	if err != nil {
		return nil, fmt.Errorf("mysql outbox: %w", err)
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(2)
	db.SetConnMaxLifetime(5 * time.Minute)
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("mysql outbox: connect: %w", err)
	}
	return &Repository{db: db, cfg: cfg}, nil
}

// New wraps an open *sql.DB, which the caller owns. Its connections must use UTC (time_zone
// '+00:00', parseTime=true, loc=UTC) for crash recovery to be right; a Repository from New cannot
// take part in a leadership election ([Repository.NewLeadership]).
func New(db *sql.DB) *Repository { return &Repository{db: db} }

// ParseDSN parses a URL or Go MySQL DSN (see [Open]) and sets what the repository relies on:
// parseTime, UTC, the session time zone '+00:00', and utf8mb4. A URL without a password takes it
// from MYSQL_PWD (the MySQL client's variable, as libpq takes PGPASSWORD), so a deployment can
// keep it out of the URL, which is logged.
func ParseDSN(raw string) (*gomysql.Config, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, errors.New("mysql outbox: empty database URL")
	}
	var cfg *gomysql.Config
	if strings.Contains(s, "://") {
		u, err := url.Parse(s)
		if err != nil {
			return nil, fmt.Errorf("mysql outbox: parse URL: %w", err)
		}
		switch strings.ToLower(u.Scheme) {
		case "mysql", "mariadb":
		default:
			return nil, fmt.Errorf("mysql outbox: URL scheme %q: want mysql:// or mariadb://", u.Scheme)
		}
		// The query holds driver options (tls, timeout, ...): the DSN parser reads them.
		if cfg, err = gomysql.ParseDSN("/?" + u.RawQuery); err != nil {
			return nil, fmt.Errorf("mysql outbox: URL parameters: %w", err)
		}
		cfg.Net = "tcp"
		cfg.Addr = u.Host
		if cfg.Addr != "" && u.Port() == "" {
			cfg.Addr += ":3306"
		}
		cfg.DBName = strings.TrimPrefix(u.Path, "/")
		if u.User != nil {
			cfg.User = u.User.Username()
			cfg.Passwd, _ = u.User.Password()
		}
	} else {
		var err error
		if cfg, err = gomysql.ParseDSN(s); err != nil {
			return nil, fmt.Errorf("mysql outbox: parse DSN: %w", err)
		}
	}
	if cfg.DBName == "" {
		return nil, errors.New("mysql outbox: the database URL names no database")
	}
	if cfg.Passwd == "" {
		cfg.Passwd = os.Getenv("MYSQL_PWD")
	}
	cfg.ParseTime = true
	cfg.Loc = time.UTC
	if cfg.Params == nil {
		cfg.Params = map[string]string{}
	}
	cfg.Params["time_zone"] = "'+00:00'"
	if cfg.Collation == "" {
		cfg.Collation = "utf8mb4_unicode_ci"
	}
	return cfg, nil
}

// Close closes the database the repository opened.
func (r *Repository) Close() error {
	if r == nil || r.db == nil {
		return nil
	}
	return r.db.Close()
}

// DropIdle closes the idle pooled connections (a standby poller keeps only its lock connection).
func (r *Repository) DropIdle() {
	r.db.SetMaxIdleConns(0)
	r.db.SetMaxIdleConns(2)
}

// InitSchema creates outbox_messages and its indexes if missing: the SDK MySQL migration's DDL.
// Do not run it where the application's migrations create the table with a plain CREATE TABLE
// (wait for it instead, [Repository.WaitForTable]).
func (r *Repository) InitSchema(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, outboxsql.CreateOutboxTableSQLMySQL)
	return err
}

// TableState reports whether outbox_messages exists in the connection's database and which of
// [outbox.ProcessorColumns] it lacks. It runs no DDL.
func (r *Repository) TableState(ctx context.Context) (exists bool, missing []string, err error) {
	var dbName sql.NullString
	if err := r.db.QueryRowContext(ctx, `SELECT DATABASE()`).Scan(&dbName); err != nil {
		return false, nil, err
	}
	if !dbName.Valid || dbName.String == "" {
		return false, nil, errors.New("the connection has no database selected; name one in the database URL")
	}
	rows, err := r.db.QueryContext(ctx, `
SELECT COLUMN_NAME FROM information_schema.COLUMNS
 WHERE TABLE_SCHEMA = DATABASE() AND TABLE_NAME = 'outbox_messages'`)
	if err != nil {
		return false, nil, err
	}
	defer rows.Close()
	have := map[string]bool{}
	for rows.Next() {
		var c string
		if err := rows.Scan(&c); err != nil {
			return false, nil, err
		}
		have[strings.ToLower(c)] = true
	}
	if err := rows.Err(); err != nil {
		return false, nil, err
	}
	if len(have) == 0 {
		return false, nil, nil
	}
	for _, c := range outbox.ProcessorColumns {
		if !have[c] {
			missing = append(missing, c)
		}
	}
	return true, missing, nil
}

// WaitForTable returns once outbox_messages exists with every processor column, creating
// nothing ([outbox.WaitForTable]).
func (r *Repository) WaitForTable(ctx context.Context, opts outbox.WaitOptions) error {
	return outbox.WaitForTable(ctx, r.TableState, opts)
}

// ClaimPending claims up to batchSize PENDING rows outside skip with FOR UPDATE SKIP LOCKED, marks
// them IN_PROGRESS (9) and returns them, in (message_group, created_at, id) order: ungrouped rows
// first, as MySQL sorts NULL first, which keeps the order on the pending index. Every row of a
// message group that still has a row IN_PROGRESS is passed over, as on Postgres: after a poller
// dies mid-send those rows wait for crash recovery, and sending the group's later rows meanwhile
// would break its order.
func (r *Repository) ClaimPending(ctx context.Context, batchSize int, skip outbox.ClaimFilter) ([]outbox.Item, error) {
	if batchSize <= 0 {
		return nil, nil
	}
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return nil, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	query, args := claimSelect(batchSize, skip)
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("claim: %w", err)
	}
	var out []outbox.Item
	for rows.Next() {
		var (
			item     outbox.Item
			itemType string
			group    sql.NullString
			payload  []byte
			errMsg   sql.NullString
		)
		if err := rows.Scan(&item.ID, &itemType, &group, &payload, &item.AttemptCount, &errMsg, &item.CreatedAt); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("claim scan: %w", err)
		}
		item.ItemType = common.OutboxItemType(itemType)
		if group.Valid {
			g := group.String
			item.MessageGroup = &g
		}
		item.Payload = json.RawMessage(payload)
		item.StatusMessage = errMsg.String
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()
	if len(out) == 0 {
		return nil, tx.Commit()
	}

	ids := make([]string, len(out))
	for i := range out {
		ids[i] = out[i].ID
	}
	if err := execInBatches(ctx, tx, ids, func(in string, chunk []any) (string, []any) {
		return `UPDATE outbox_messages SET status = 9, updated_at = NOW(3) WHERE id IN (` + in + `)`, chunk
	}); err != nil {
		return nil, fmt.Errorf("claim mark in progress: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit: %w", err)
	}
	now := time.Now().UTC()
	for i := range out {
		out[i].Status = common.OutboxInProgress
		out[i].UpdatedAt = now
	}
	return out, nil
}

func claimSelect(batchSize int, skip outbox.ClaimFilter) (string, []any) {
	var b strings.Builder
	var args []any
	b.WriteString(`SELECT id, type, message_group, payload, retry_count, error_message, created_at
  FROM outbox_messages
 WHERE status = 0
   AND (COALESCE(message_group, '') = '' OR message_group NOT IN (
         SELECT message_group FROM outbox_messages
          WHERE status = 9 AND message_group IS NOT NULL AND message_group <> ''))`)
	if len(skip.Groups) > 0 {
		b.WriteString(` AND (COALESCE(message_group, '') = '' OR message_group NOT IN (` + placeholders(len(skip.Groups)) + `))`)
		for _, g := range skip.Groups {
			args = append(args, g)
		}
	}
	if len(skip.Types) > 0 {
		b.WriteString(` AND (COALESCE(message_group, '') <> '' OR type NOT IN (` + placeholders(len(skip.Types)) + `))`)
		for _, t := range skip.Types {
			args = append(args, string(t))
		}
	}
	if len(skip.IDs) > 0 {
		b.WriteString(` AND id NOT IN (` + placeholders(len(skip.IDs)) + `)`)
		for _, id := range skip.IDs {
			args = append(args, id)
		}
	}
	b.WriteString(` ORDER BY message_group, created_at, id LIMIT ? FOR UPDATE SKIP LOCKED`)
	return b.String(), append(args, batchSize)
}

// MarkSuccess deletes the dispatched rows, keeping the table bounded.
func (r *Repository) MarkSuccess(ctx context.Context, ids []string) error {
	return execInBatches(ctx, r.db, ids, func(in string, chunk []any) (string, []any) {
		return `DELETE FROM outbox_messages WHERE id IN (` + in + `)`, chunk
	})
}

// MarkFailed bumps retry_count (it stops at 32767, the SDK's SMALLINT), records error_message and
// sets the status, or PENDING when requeue is true.
func (r *Repository) MarkFailed(ctx context.Context, ids []string, status common.OutboxStatus, msg string, requeue bool) error {
	newStatus := status.Code()
	if requeue {
		newStatus = int(common.OutboxPending)
	}
	msg = errorText(msg)
	return execInBatches(ctx, r.db, ids, func(in string, chunk []any) (string, []any) {
		return `UPDATE outbox_messages
		           SET status = ?, error_message = ?, retry_count = LEAST(retry_count + 1, 32767), updated_at = NOW(3)
		         WHERE id IN (` + in + `)`, append([]any{newStatus, msg}, chunk...)
	})
}

// Release returns claimed (IN_PROGRESS) rows to PENDING without a failure penalty.
func (r *Repository) Release(ctx context.Context, ids []string) error {
	return execInBatches(ctx, r.db, ids, func(in string, chunk []any) (string, []any) {
		return `UPDATE outbox_messages SET status = 0, updated_at = NOW(3) WHERE status = 9 AND id IN (` + in + `)`, chunk
	})
}

// Requeue resets rows to PENDING from any status, clearing retry_count and error_message.
func (r *Repository) Requeue(ctx context.Context, ids []string) error {
	return execInBatches(ctx, r.db, ids, func(in string, chunk []any) (string, []any) {
		return `UPDATE outbox_messages SET status = 0, retry_count = 0, error_message = NULL, updated_at = NOW(3)
		         WHERE id IN (` + in + `)`, chunk
	})
}

// MarkSkipped puts outbox.SkippedMarker in place of a leading outbox.BlockingMarker in the rows'
// error_message (once), leaving their status alone.
func (r *Repository) MarkSkipped(ctx context.Context, ids []string) error {
	return execInBatches(ctx, r.db, ids, func(in string, chunk []any) (string, []any) {
		q := `UPDATE outbox_messages
		         SET error_message = CONCAT(?, CASE WHEN ` + startsWith(outbox.BlockingMarker) + `
		                                            THEN SUBSTRING(error_message, ?)
		                                            ELSE COALESCE(error_message, '') END),
		             updated_at = NOW(3)
		       WHERE (error_message IS NULL OR NOT ` + startsWith(outbox.SkippedMarker) + `)
		         AND id IN (` + in + `)`
		args := []any{outbox.SkippedMarker, outbox.BlockingMarker, len(outbox.BlockingMarker) + 1, outbox.SkippedMarker}
		return q, append(args, chunk...)
	})
}

// MarkLegacyRefusals prefixes outbox.SkippedBeforeUpgradeMarker to the error_message of rows in a
// non-retryable failure status (2 BAD_REQUEST, 5 FORBIDDEN) that carry no marker.
func (r *Repository) MarkLegacyRefusals(ctx context.Context) (int, error) {
	res, err := r.db.ExecContext(ctx, markLegacyRefusalsSQL,
		outbox.SkippedBeforeUpgradeMarker,
		common.OutboxBadRequest.Code(), common.OutboxForbidden.Code(),
		outbox.SkippedBeforeUpgradeMarker, outbox.BlockingMarker, outbox.SkippedMarker)
	return affected(res, err)
}

// RequeueRetryableFailures returns rows in a retryable failure status (3 INTERNAL_ERROR,
// 4 UNAUTHORIZED, 6 GATEWAY_ERROR) to PENDING, keeping retry_count and error_message.
func (r *Repository) RequeueRetryableFailures(ctx context.Context) (int, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE outbox_messages SET status = 0, updated_at = NOW(3) WHERE status IN (?, ?, ?)`,
		common.OutboxInternalError.Code(), common.OutboxUnauthorized.Code(), common.OutboxGatewayError.Code())
	return affected(res, err)
}

// BlockingFailures returns each message group's oldest row in a non-retryable failure status
// marked outbox.BlockingMarker (payload not loaded).
func (r *Repository) BlockingFailures(ctx context.Context) ([]outbox.Item, error) {
	rows, err := r.db.QueryContext(ctx, blockingFailuresSQL,
		common.OutboxBadRequest.Code(), common.OutboxForbidden.Code(), outbox.BlockingMarker)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []outbox.Item
	seen := map[string]bool{}
	for rows.Next() {
		var (
			item      outbox.Item
			itemType  string
			group     string
			statusInt int
			errMsg    sql.NullString
		)
		if err := rows.Scan(&item.ID, &itemType, &group, &statusInt, &item.AttemptCount, &errMsg,
			&item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, err
		}
		if seen[group] {
			continue
		}
		seen[group] = true
		item.ItemType = common.OutboxItemType(itemType)
		item.MessageGroup = &group
		item.Status = common.FromOutboxCode(statusInt)
		item.StatusMessage = errMsg.String
		out = append(out, item)
	}
	return out, rows.Err()
}

// RecoverStuck returns rows IN_PROGRESS for longer than olderThan, by the database's clock, to
// PENDING.
func (r *Repository) RecoverStuck(ctx context.Context, olderThan time.Duration) (int, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE outbox_messages SET status = 0, updated_at = NOW(3)
		  WHERE status = 9 AND updated_at < NOW(3) - INTERVAL ? MICROSECOND`, olderThan.Microseconds())
	return affected(res, err)
}

// DBNow implements outbox.ClaimRecoverer.
func (r *Repository) DBNow(ctx context.Context) (time.Time, error) {
	var t time.Time
	err := r.db.QueryRowContext(ctx, `SELECT NOW(3)`).Scan(&t)
	return t.UTC(), err
}

// RecoverClaimedBefore implements outbox.ClaimRecoverer: a claim sets updated_at to NOW(3), and
// nothing else writes status 9.
func (r *Repository) RecoverClaimedBefore(ctx context.Context, before time.Time) (int, error) {
	res, err := r.db.ExecContext(ctx,
		`UPDATE outbox_messages SET status = 0, updated_at = NOW(3) WHERE status = 9 AND updated_at < ?`, before.UTC())
	return affected(res, err)
}

// Healthy pings the database.
func (r *Repository) Healthy(ctx context.Context) bool {
	if r == nil || r.db == nil {
		return false
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return r.db.PingContext(c) == nil
}

// The statements with marker tests, built once from constants.
var (
	//nolint:gosec // G202: built from in-package marker constants, no input
	markLegacyRefusalsSQL = `
UPDATE outbox_messages
   SET error_message = CONCAT(?, COALESCE(error_message, '')), updated_at = NOW(3)
 WHERE status IN (?, ?)
   AND (error_message IS NULL OR NOT (` + startsWith(outbox.SkippedBeforeUpgradeMarker) + `
        OR ` + startsWith(outbox.BlockingMarker) + ` OR ` + startsWith(outbox.SkippedMarker) + `))`

	//nolint:gosec // G202: built from in-package marker constants, no input
	blockingFailuresSQL = `
SELECT id, type, message_group, status, retry_count, error_message, created_at, updated_at
  FROM outbox_messages
 WHERE status IN (?, ?) AND COALESCE(message_group, '') <> ''
   AND ` + startsWith(outbox.BlockingMarker) + `
 ORDER BY message_group, created_at, id`
)

// startsWith is a byte-for-byte test that error_message starts with marker (bound as the next
// argument): the column's collation ignores case. The markers are ASCII, so LEFT's character
// count is their byte count.
func startsWith(marker string) string {
	return fmt.Sprintf("(error_message IS NOT NULL AND CAST(LEFT(error_message, %d) AS BINARY) = CAST(? AS BINARY))", len(marker))
}

// errorText makes msg storable in a TEXT column in strict mode: valid UTF-8, at most
// maxErrorBytes, cut on a character boundary.
func errorText(msg string) string {
	msg = strings.ToValidUTF8(msg, "�")
	if len(msg) <= maxErrorBytes {
		return msg
	}
	cut := maxErrorBytes
	for cut > 0 && !utf8.RuneStart(msg[cut]) {
		cut--
	}
	return msg[:cut]
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// execInBatches runs build's statement for ids, maxIDBatch at a time; in is the placeholder list
// and chunk the ids as arguments.
func execInBatches(ctx context.Context, ex execer, ids []string, build func(in string, chunk []any) (string, []any)) error {
	for start := 0; start < len(ids); start += maxIDBatch {
		end := min(start+maxIDBatch, len(ids))
		chunk := make([]any, 0, end-start)
		for _, id := range ids[start:end] {
			chunk = append(chunk, id)
		}
		q, args := build(placeholders(len(chunk)), chunk)
		if _, err := ex.ExecContext(ctx, q, args...); err != nil {
			return err
		}
	}
	return nil
}

func placeholders(n int) string {
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func affected(res sql.Result, err error) (int, error) {
	if err != nil {
		return 0, err
	}
	n, err := res.RowsAffected()
	return int(n), err
}
