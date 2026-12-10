package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// PauseSubscription holds a subscription's jobs (owner's ruling 2026-12-10):
// its events still make jobs, which wait PENDING until it is resumed. From
// any status; a DISABLED subscription paused starts making jobs again, held.
// Emits [SubscriptionPaused], also when it was already paused.
func PauseSubscription(repo *subscription.Repository) usecaseop.Operation[PauseCommand, SubscriptionPaused] {
	return usecaseop.Operation[PauseCommand, SubscriptionPaused]{
		Name:     "PauseSubscription",
		Validate: validateStatusCommand,
		// Per-resource authz runs post-load in Execute; the coarse "may write
		// subscriptions" permission is on the controller.
		Authorize: usecaseop.Public[PauseCommand],
		Execute: func(ctx context.Context, cmd PauseCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SubscriptionPaused], error) {
			s, err := findForStatusChange(ctx, repo, cmd.ID)
			if err != nil {
				return nil, err
			}
			// A disabled subscription paused makes jobs again, so it is held
			// to the rule resume and enable apply. An active one is not
			// re-checked: pausing must always be possible.
			if s.Status == subscription.StatusDisabled {
				if err := checkStreamBlockOnError(ctx, repo, s.Mode, s.EventTypes); err != nil {
					return nil, err
				}
			}
			s.Pause()
			event := SubscriptionPaused{
				Metadata:       usecase.NewEventMetadata(ec, SubscriptionPausedType, Source, subjectFor(s.ID)),
				SubscriptionID: s.ID,
			}
			return usecaseop.Save(s, repo, event), nil
		},
	}
}
