package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// EnableSubscription turns a disabled subscription back on: DISABLED becomes
// ACTIVE (an ACTIVE one stays so) and the jobs held for it are released. A
// PAUSED subscription is refused 409 SUBSCRIPTION_PAUSED: it is released
// with resume. Emits [SubscriptionEnabled].
func EnableSubscription(repo *subscription.Repository) usecaseop.Operation[EnableCommand, SubscriptionEnabled] {
	return usecaseop.Operation[EnableCommand, SubscriptionEnabled]{
		Name:     "EnableSubscription",
		Validate: validateStatusCommand,
		// Per-resource authz runs post-load in Execute; the coarse "may write
		// subscriptions" permission is on the controller.
		Authorize: usecaseop.Public[EnableCommand],
		Execute: func(ctx context.Context, cmd EnableCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SubscriptionEnabled], error) {
			s, err := findForStatusChange(ctx, repo, cmd.ID)
			if err != nil {
				return nil, err
			}
			if err := s.Enable(); err != nil {
				return nil, usecase.BusinessRule(SubscriptionPausedCode,
					"subscription "+s.Code+" is paused; resume it (POST /api/subscriptions/"+s.ID+"/resume) to release its held jobs")
			}
			if err := checkStreamBlockOnError(ctx, repo, s.Mode, s.EventTypes); err != nil {
				return nil, err
			}
			event := SubscriptionEnabled{
				Metadata:       usecase.NewEventMetadata(ec, SubscriptionEnabledType, Source, subjectFor(s.ID)),
				SubscriptionID: s.ID,
			}
			return usecaseop.Save(s, repo, event), nil
		},
	}
}
