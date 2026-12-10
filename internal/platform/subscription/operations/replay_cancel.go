package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// CancelReplayCommand is the input DTO.
type CancelReplayCommand struct {
	ReplayID string `json:"replayId"`
}

// CancelSubscriptionReplay cancels a pending or running replay, which releases
// its subscription's hold. Jobs it already raised stay. A replay that has
// finished is refused: the cancel is one conditional UPDATE on the live
// statuses, so a replay the worker finishes first is refused too.
func CancelSubscriptionReplay(
	replays *subscription.ReplayRepository,
) usecaseop.Operation[CancelReplayCommand, SubscriptionReplayCancelled] {
	return usecaseop.Operation[CancelReplayCommand, SubscriptionReplayCancelled]{
		Name: "CancelSubscriptionReplay",
		Validate: func(_ context.Context, cmd CancelReplayCommand) error {
			if _, err := ids.ParseSubscriptionReplayID(cmd.ReplayID); err != nil {
				return usecase.Validation("REPLAY_ID_INVALID", "replayId is not a replay id")
			}
			return nil
		},
		// Coarse permission runs here so direct callers cannot bypass it;
		// per-resource client-scope authz runs post-load in Execute.
		Authorize: func(ctx context.Context, _ CancelReplayCommand) error {
			return auth.CanUpdateSubscriptions(auth.FromContext(ctx))
		},
		Execute: func(ctx context.Context, cmd CancelReplayCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SubscriptionReplayCancelled], error) {
			id, _ := ids.ParseSubscriptionReplayID(cmd.ReplayID)
			r, err := replays.FindByID(ctx, id)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if r == nil {
				return nil, httperror.NotFound("SubscriptionReplay", cmd.ReplayID)
			}
			if err := auth.CheckScopeAccess(auth.FromContext(ctx), r.ClientID); err != nil {
				return nil, err
			}
			r.Status = subscription.ReplayCancelled
			event := SubscriptionReplayCancelled{
				Metadata:       usecase.NewEventMetadata(ec, SubscriptionReplayCancelledType, Source, subjectFor(r.SubscriptionID)),
				SubscriptionID: r.SubscriptionID,
				ReplayID:       string(r.ID),
			}
			return usecaseop.Save(r, replays.Cancellations(), event), nil
		},
	}
}
