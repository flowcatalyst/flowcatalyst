package operations

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/flowcatalyst-go/internal/stream"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// Defaults of the replay limits (FC_SUBSCRIPTION_REPLAY_MAX_DAYS and
// FC_SUBSCRIPTION_REPLAY_MAX_EVENTS).
const (
	DefaultReplayMaxDays   = 7
	DefaultReplayMaxEvents = 1_000_000
)

// Refusal codes of a replay request.
const (
	ReplayFromInFuture  = "REPLAY_FROM_IN_FUTURE"
	ReplayFromTooOld    = "REPLAY_FROM_TOO_OLD"
	ReplayTooManyEvents = "REPLAY_TOO_MANY_EVENTS"
	ReplayCountTimedOut = "REPLAY_COUNT_TIMED_OUT"
	// ReplayNotActive: the subscription is DISABLED (the code predates
	// the name).
	ReplayNotActive = "SUBSCRIPTION_NOT_ACTIVE"
)

// ReplayLimits bound a replay: how far back it may start, and how many
// candidate events it may cover. A replay holds its subscription's deliveries
// until it finishes, and a backlog of millions of held jobs slows every
// scheduler poll, so the second limit is a guard on the whole platform.
type ReplayLimits struct {
	// MaxDays is the furthest back a replay may start (default 7).
	MaxDays int
	// MaxEvents is the most candidate events one replay may cover (default 1,000,000).
	MaxEvents int64
}

func (l ReplayLimits) withDefaults() ReplayLimits {
	if l.MaxDays <= 0 {
		l.MaxDays = DefaultReplayMaxDays
	}
	if l.MaxEvents <= 0 {
		l.MaxEvents = DefaultReplayMaxEvents
	}
	return l
}

// ReplayPreview is what a replay from a given start would cover.
type ReplayPreview struct {
	// EventTypes are the types it would read, resolved now.
	EventTypes []string
	// Candidates is the number of events of those types since the start,
	// counted up to MaxEvents+1: more than MaxEvents means "too many", not an
	// exact figure. Events that already have a job are not subtracted.
	Candidates int64
	// OverLimit: there are more candidates than MaxEvents.
	OverLimit bool
	// Expired is how many of the candidates are older than the subscription's
	// max age (and would be skipped), counted the same way.
	Expired int64
	// TooManyToCount: the count did not finish within its statement timeout;
	// Candidates and Expired are then unknown.
	TooManyToCount bool
}

// ReplayPlanner answers what a replay would cover and checks its start against
// the limits. It is a read, not a use case: nothing is written.
type ReplayPlanner struct {
	pool   *pgxpool.Pool
	subs   *subscription.Repository
	Limits ReplayLimits
	// Now is the clock; nil means time.Now.
	Now func() time.Time
}

// NewReplayPlanner wires the planner.
func NewReplayPlanner(pool *pgxpool.Pool, subs *subscription.Repository, limits ReplayLimits) *ReplayPlanner {
	return &ReplayPlanner{pool: pool, subs: subs, Limits: limits.withDefaults()}
}

func (p *ReplayPlanner) now() time.Time {
	if p.Now != nil {
		return p.Now().UTC()
	}
	return time.Now().UTC()
}

// Preview is what a replay of the subscription from this time would cover. It
// refuses a start in the future or past the maximum days, and a subscription
// the caller may not reach, as the request does.
func (p *ReplayPlanner) Preview(ctx context.Context, subscriptionID string, from time.Time) (*ReplayPreview, error) {
	sub, err := p.subs.FindByID(ctx, subscriptionID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if sub == nil {
		return nil, httperror.NotFound("Subscription", subscriptionID)
	}
	if err := auth.CheckScopeAccess(auth.FromContext(ctx), ids.StringPtr(sub.ClientID)); err != nil {
		return nil, err
	}
	return p.preview(ctx, sub, from)
}

// checkFrom refuses a start in the future or further back than MaxDays.
func (p *ReplayPlanner) checkFrom(from time.Time) error {
	now := p.now()
	if from.After(now) {
		return usecase.Validation(ReplayFromInFuture, "the replay's start is in the future")
	}
	if from.Before(now.AddDate(0, 0, -p.Limits.MaxDays)) {
		return usecase.Validation(ReplayFromTooOld, "the replay may start at most the maximum number of days back")
	}
	return nil
}

// preview resolves the sub's event types and counts, bounded, what a replay
// from this time would read and how much of it is past the max age.
func (p *ReplayPlanner) preview(ctx context.Context, sub *subscription.Subscription, from time.Time) (*ReplayPreview, error) {
	if err := p.checkFrom(from); err != nil {
		return nil, err
	}
	now := p.now()
	patterns := make([]string, 0, len(sub.EventTypes))
	for _, b := range sub.EventTypes {
		patterns = append(patterns, b.EventTypeCode)
	}
	client := ids.StringPtr(sub.ClientID)
	types, err := stream.ResolveReplayEventTypes(ctx, p.pool, patterns, client)
	if err != nil {
		return nil, usecase.Internal("REPLAY_TYPES", "resolving the event types failed", err)
	}
	out := &ReplayPreview{EventTypes: types}
	limit := p.Limits.MaxEvents + 1
	expiredBefore := stream.ReplayExpiredBefore(now, sub.MaxAgeSeconds, from.UTC())
	err = stream.CountReplayEventsBounded(ctx, p.pool.Begin, func(q stream.ReplayQuerier) error {
		n, err := stream.CountReplayEvents(ctx, q, types, client, from.UTC(), now, limit)
		if err != nil {
			return err
		}
		out.Candidates = n
		if expiredBefore != nil {
			upper := *expiredBefore
			if upper.After(now) {
				upper = now
			}
			out.Expired, err = stream.CountReplayEvents(ctx, q, types, client, from.UTC(), upper, limit)
		}
		return err
	})
	switch {
	case errors.Is(err, stream.ErrReplayCountTimeout):
		return &ReplayPreview{EventTypes: types, TooManyToCount: true}, nil
	case err != nil:
		return nil, usecase.Internal("REPLAY_COUNT", "counting the replay's events failed", err)
	}
	out.OverLimit = out.Candidates > p.Limits.MaxEvents
	return out, nil
}
