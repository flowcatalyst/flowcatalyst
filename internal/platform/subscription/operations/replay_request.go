package operations

import (
	"context"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// RequestReplayCommand is the input DTO.
type RequestReplayCommand struct {
	SubscriptionID string    `json:"subscriptionId"`
	From           time.Time `json:"from"`
}

// RequestSubscriptionReplay asks for the events the subscription would have
// received since From, and has no job for, to be raised as jobs
// (internal/stream/replay.go does the work in the background). While the replay
// is pending or running the subscription's deliveries are held, so the older
// events are delivered first.
//
// Refused: a subscription that is not found or out of the caller's scope, one
// that is not ACTIVE, a start in the future or past the maximum days, more
// candidate events than the maximum (or too many to count), and a replay
// already pending or running (the unique index on the table is the guard,
// mapped by the repository, so two concurrent requests yield one replay).
func RequestSubscriptionReplay(
	subs *subscription.Repository, replays *subscription.ReplayRepository, planner *ReplayPlanner,
) usecaseop.Operation[RequestReplayCommand, SubscriptionReplayRequested] {
	return usecaseop.Operation[RequestReplayCommand, SubscriptionReplayRequested]{
		Name: "RequestSubscriptionReplay",
		Validate: func(_ context.Context, cmd RequestReplayCommand) error {
			if strings.TrimSpace(cmd.SubscriptionID) == "" {
				return usecase.Validation("ID_REQUIRED", "subscriptionId is required")
			}
			if cmd.From.IsZero() {
				return usecase.Validation("FROM_REQUIRED", "from is required")
			}
			return nil
		},
		// Coarse permission runs here so direct callers cannot bypass it;
		// per-resource client-scope authz runs post-load in Execute.
		Authorize: func(ctx context.Context, _ RequestReplayCommand) error {
			return auth.CanUpdateSubscriptions(auth.FromContext(ctx))
		},
		Execute: func(ctx context.Context, cmd RequestReplayCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SubscriptionReplayRequested], error) {
			s, err := subs.FindByID(ctx, cmd.SubscriptionID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if s == nil {
				return nil, httperror.NotFound("Subscription", cmd.SubscriptionID)
			}
			if err := auth.CheckScopeAccess(auth.FromContext(ctx), ids.StringPtr(s.ClientID)); err != nil {
				return nil, err
			}
			// A PAUSED subscription replays too: its replayed jobs are held
			// with the rest. A DISABLED one makes no jobs (owner's ruling
			// 2026-12-10).
			if !s.Status.MakesJobs() {
				return nil, usecase.Validation(ReplayNotActive, "the subscription is disabled; enable it first")
			}
			preview, err := planner.preview(ctx, s, cmd.From)
			if err != nil {
				return nil, err
			}
			if preview.TooManyToCount {
				return nil, usecase.Validation(ReplayCountTimedOut, "there are too many events since that time to count; choose a later start")
			}
			if preview.OverLimit {
				return nil, usecase.Validation(ReplayTooManyEvents, "more events than the replay maximum since that time; choose a later start")
			}
			replay := subscription.NewReplay(s, cmd.From, ec.PrincipalID)
			event := SubscriptionReplayRequested{
				Metadata:       usecase.NewEventMetadata(ec, SubscriptionReplayRequestedType, Source, subjectFor(s.ID)),
				SubscriptionID: s.ID,
				ReplayID:       string(replay.ID),
				From:           replay.FromAt,
			}
			return usecaseop.Save(replay, replays.NewReplays(), event), nil
		},
	}
}
