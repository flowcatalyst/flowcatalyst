package stream

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// replayCountTimeout bounds the statements that count a replay's events: the
// read table's (type, created_at) index answers them, but a wide window over a
// busy type is still large.
// A var only so a test can shorten it.
var replayCountTimeout = 5 * time.Second

// ErrReplayCountTimeout is a count of a replay's events that ran past
// replayCountTimeout.
var ErrReplayCountTimeout = errors.New("counting the replay's events timed out")

// ReplayQuerier is what the replay reads go through: a pool or a transaction.
type ReplayQuerier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// ResolveReplayEventTypes is the event types a replay of a subscription with
// these patterns reads, sorted: each pattern with no wildcard as it is, and
// for a wildcard pattern the types of msg_event_types_seen it matches (those
// of the subscription's client when it has one). It matches with the
// fan-out's own pattern match.
func ResolveReplayEventTypes(ctx context.Context, q ReplayQuerier, patterns []string, clientID *string) ([]string, error) {
	set := map[string]struct{}{}
	var wild []string
	for _, p := range patterns {
		if slices.Contains(strings.Split(p, ":"), "*") {
			wild = append(wild, p)
			continue
		}
		set[p] = struct{}{}
	}
	if len(wild) > 0 {
		client := ""
		if clientID != nil {
			client = *clientID
		}
		rows, err := q.Query(ctx,
			`SELECT DISTINCT type FROM msg_event_types_seen
			  WHERE $1::text = '' OR client_id = $1::text`, client)
		if err != nil {
			return nil, fmt.Errorf("replay: read types seen: %w", err)
		}
		defer rows.Close()
		for rows.Next() {
			var typ string
			if err := rows.Scan(&typ); err != nil {
				return nil, err
			}
			for _, p := range wild {
				if patternMatches(p, typ) {
					set[typ] = struct{}{}
					break
				}
			}
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
	}
	out := make([]string, 0, len(set))
	for typ := range set {
		out = append(out, typ)
	}
	sort.Strings(out)
	return out, nil
}

// ReplayExpiredBefore is the instant before which a replay skips events: now
// less the subscription's max age, when it has one and that is later than from;
// nil otherwise.
func ReplayExpiredBefore(now time.Time, maxAgeSeconds int32, from time.Time) *time.Time {
	if maxAgeSeconds <= 0 {
		return nil
	}
	t := now.Add(-time.Duration(maxAgeSeconds) * time.Second).UTC()
	if !t.After(from) {
		return nil
	}
	return &t
}

// CountReplayEvents counts the events of these types created in [from, to)
// (those of clientID when it is not nil), type by type, and stops once the
// total reaches limit: the result is the count, or limit when there are at
// least that many. A statement timeout set on the connection's transaction
// surfaces as ErrReplayCountTimeout. limit <= 0 counts everything.
func CountReplayEvents(ctx context.Context, q ReplayQuerier, types []string, clientID *string, from, to time.Time, limit int64) (int64, error) {
	var total int64
	for _, typ := range types {
		var n int64
		var err error
		if limit > 0 {
			err = q.QueryRow(ctx,
				`SELECT count(*) FROM (
				    SELECT 1 FROM msg_events_read
				     WHERE type = $1 AND created_at >= $2 AND created_at < $3
				       AND ($4::text IS NULL OR client_id = $4::text)
				     LIMIT $5) c`, typ, from, to, clientID, limit-total).Scan(&n)
		} else {
			err = q.QueryRow(ctx,
				`SELECT count(*) FROM msg_events_read
				  WHERE type = $1 AND created_at >= $2 AND created_at < $3
				    AND ($4::text IS NULL OR client_id = $4::text)`, typ, from, to, clientID).Scan(&n)
		}
		if err != nil {
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) && pgErr.Code == "57014" { // query_canceled: statement_timeout
				return 0, ErrReplayCountTimeout
			}
			return 0, fmt.Errorf("replay: count %s: %w", typ, err)
		}
		total += n
		if limit > 0 && total >= limit {
			return limit, nil
		}
	}
	return total, nil
}

// CountReplayEventsBounded runs fn's counts in one read-only transaction on
// begin, under replayCountTimeout. begin is the pool's Begin.
func CountReplayEventsBounded(ctx context.Context, begin func(context.Context) (pgx.Tx, error), fn func(ReplayQuerier) error) error {
	tx, err := begin(ctx)
	if err != nil {
		return fmt.Errorf("replay: begin count: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, fmt.Sprintf(`SET LOCAL statement_timeout = %d`, replayCountTimeout.Milliseconds())); err != nil {
		return fmt.Errorf("replay: set count timeout: %w", err)
	}
	return fn(tx)
}
