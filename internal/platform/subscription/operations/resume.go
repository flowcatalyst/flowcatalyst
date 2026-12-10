package operations

import (
	"context"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// ResumeSubscription releases a paused subscription's held jobs: PAUSED
// becomes ACTIVE (an ACTIVE one stays so). A DISABLED subscription is
// refused 409 SUBSCRIPTION_DISABLED: it is turned on with enable. Emits
// [SubscriptionResumed].
func ResumeSubscription(repo *subscription.Repository) usecaseop.Operation[ResumeCommand, SubscriptionResumed] {
	return usecaseop.Operation[ResumeCommand, SubscriptionResumed]{
		Name:     "ResumeSubscription",
		Validate: validateStatusCommand,
		// Per-resource authz runs post-load in Execute; the coarse "may write
		// subscriptions" permission is on the controller.
		Authorize: usecaseop.Public[ResumeCommand],
		Execute: func(ctx context.Context, cmd ResumeCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SubscriptionResumed], error) {
			s, err := findForStatusChange(ctx, repo, cmd.ID)
			if err != nil {
				return nil, err
			}
			if err := s.Resume(); err != nil {
				return nil, usecase.BusinessRule(SubscriptionDisabledCode,
					"subscription "+s.Code+" is disabled; enable it (POST /api/subscriptions/"+s.ID+"/enable) to turn it back on")
			}
			if err := checkStreamBlockOnError(ctx, repo, s.Mode, s.EventTypes); err != nil {
				return nil, err
			}
			event := SubscriptionResumed{
				Metadata:       usecase.NewEventMetadata(ec, SubscriptionResumedType, Source, subjectFor(s.ID)),
				SubscriptionID: s.ID,
			}
			return usecaseop.Save(s, repo, event), nil
		},
	}
}
