package subscription

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/repocommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/sqlc/dbq"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// replayLiveIndex is the partial unique index that allows one PENDING or
// RUNNING replay per subscription (migration 179).
const replayLiveIndex = "msg_subscription_replays_live_uq"

// Distinct refusal codes of the replay writes.
const (
	// ReplayAlreadyLive: the subscription already has a pending or running replay.
	ReplayAlreadyLive = "REPLAY_ALREADY_LIVE"
	// ReplayNotLive: the replay is finished, so it cannot be cancelled.
	ReplayNotLive = "REPLAY_NOT_LIVE"
)

// ReplayRepository reads and writes msg_subscription_replays. Its write side
// is two usecasepgx.Persist adapters (NewReplays, Cancellations), one per
// operation that changes a replay; the background worker owns every other
// write (internal/stream/replay.go).
type ReplayRepository struct {
	q *dbq.Queries
}

// NewReplayRepository wires the repository.
func NewReplayRepository(pool *pgxpool.Pool) *ReplayRepository {
	return &ReplayRepository{q: dbq.New(pool)}
}

// FindByID is the replay with this id, or nil.
func (r *ReplayRepository) FindByID(ctx context.Context, id ids.SubscriptionReplayID) (*Replay, error) {
	res, err := r.q.SubscriptionReplayFindByID(ctx, id)
	row, err := repocommon.One(res, err, "replay repo")
	if row == nil || err != nil {
		return nil, err
	}
	return rowToReplay(*row), nil
}

// FindLive is the subscription's pending or running replay, or nil.
func (r *ReplayRepository) FindLive(ctx context.Context, subscriptionID string) (*Replay, error) {
	res, err := r.q.SubscriptionReplayFindLive(ctx, subscriptionID)
	row, err := repocommon.One(res, err, "replay repo")
	if row == nil || err != nil {
		return nil, err
	}
	return rowToReplay(*row), nil
}

// Recent lists the subscription's replays, newest first, at most limit.
func (r *ReplayRepository) Recent(ctx context.Context, subscriptionID string, limit int32) ([]Replay, error) {
	rows, err := r.q.SubscriptionReplayListRecent(ctx, dbq.SubscriptionReplayListRecentParams{
		SubscriptionID: subscriptionID, Limit: limit,
	})
	if err != nil {
		return nil, fmt.Errorf("replay repo: recent: %w", err)
	}
	out := make([]Replay, 0, len(rows))
	for _, row := range rows {
		out = append(out, *rowToReplay(row))
	}
	return out, nil
}

// NewReplays is the Persist adapter that inserts a requested replay.
func (r *ReplayRepository) NewReplays() usecasepgx.Persist[Replay] { return replayInserts{r} }

// Cancellations is the Persist adapter that cancels a live replay.
func (r *ReplayRepository) Cancellations() usecasepgx.Persist[Replay] { return replayCancels{r} }

type replayInserts struct{ r *ReplayRepository }

// Persist deletes the subscription's finished replays beyond the newest 20 (the
// limit is in the query, SubscriptionReplayPruneFinished) and
// inserts the new one, in the committing transaction. The partial unique index
// is the one-live-replay guard: its violation is the ReplayAlreadyLive refusal.
func (w replayInserts) Persist(ctx context.Context, rep *Replay, tx *usecasepgx.DbTx) error {
	q := w.r.q.WithTx(tx.Inner())
	if err := q.SubscriptionReplayPruneFinished(ctx, rep.SubscriptionID); err != nil {
		return fmt.Errorf("replay persist: prune: %w", err)
	}
	err := q.SubscriptionReplayInsert(ctx, dbq.SubscriptionReplayInsertParams{
		ID:             rep.ID,
		SubscriptionID: rep.SubscriptionID,
		ClientID:       rep.ClientID,
		FromAt:         rep.FromAt,
		RequestedBy:    rep.RequestedBy,
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" && pgErr.ConstraintName == replayLiveIndex {
		return usecase.Validation(ReplayAlreadyLive, "the subscription already has a replay pending or running")
	}
	if err != nil {
		return fmt.Errorf("replay persist: insert: %w", err)
	}
	return nil
}

func (replayInserts) Delete(context.Context, *Replay, *usecasepgx.DbTx) error {
	return errors.New("replay: delete is not supported")
}

type replayCancels struct{ r *ReplayRepository }

// Persist cancels the replay in one conditional UPDATE: only a PENDING or
// RUNNING one changes, so a replay the worker finished first is a refusal.
func (w replayCancels) Persist(ctx context.Context, rep *Replay, tx *usecasepgx.DbTx) error {
	_, err := w.r.q.WithTx(tx.Inner()).SubscriptionReplayCancel(ctx, rep.ID)
	if errors.Is(err, pgx.ErrNoRows) {
		return usecase.Validation(ReplayNotLive, "the replay has already finished")
	}
	if err != nil {
		return fmt.Errorf("replay persist: cancel: %w", err)
	}
	return nil
}

func (replayCancels) Delete(context.Context, *Replay, *usecasepgx.DbTx) error {
	return errors.New("replay: delete is not supported")
}
