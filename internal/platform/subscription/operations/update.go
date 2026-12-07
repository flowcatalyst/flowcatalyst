package operations

import (
	"context"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/netguard"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/dispatchqueue"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// UpdateCommand applies optional updates. Nil pointers mean "don't change".
type UpdateCommand struct {
	ID               string                          `json:"id"`
	Name             *string                         `json:"name,omitempty"`
	Description      *string                         `json:"description,omitempty"`
	Endpoint         *string                         `json:"endpoint,omitempty"`
	ConnectionID     *string                         `json:"connectionId,omitempty"`
	EventTypes       []subscription.EventTypeBinding `json:"eventTypes,omitempty"`
	CustomConfig     []subscription.ConfigEntry      `json:"customConfig,omitempty"`
	Mode             *string                         `json:"mode,omitempty"`
	TimeoutSeconds   *int32                          `json:"timeoutSeconds,omitempty"`
	MaxRetries       *int32                          `json:"maxRetries,omitempty"`
	DelaySeconds     *int32                          `json:"delaySeconds,omitempty"`
	MaxAgeSeconds    *int32                          `json:"maxAgeSeconds,omitempty"`
	DispatchPoolID   *string                         `json:"dispatchPoolId,omitempty"`
	ServiceAccountID *string                         `json:"serviceAccountId,omitempty"`
	DataOnly         *bool                           `json:"dataOnly,omitempty"`
	// Queue is the dispatch priority — DEFAULT or HIGH_PRIORITY, matched
	// ignoring case. Omitted leaves the stored value alone; an explicit blank
	// clears it, which the publish path reads as DEFAULT.
	Queue *string `json:"queue,omitempty"`
}

// UpdateSubscription mutates mutable fields and emits [SubscriptionUpdated].
func UpdateSubscription(repo *subscription.Repository, creds CredentialRepos) usecaseop.Operation[UpdateCommand, SubscriptionUpdated] {
	return usecaseop.Operation[UpdateCommand, SubscriptionUpdated]{
		Name: "UpdateSubscription",
		Validate: func(_ context.Context, cmd UpdateCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "id is required")
			}
			if cmd.Name != nil && strings.TrimSpace(*cmd.Name) == "" {
				return usecase.Validation("NAME_REQUIRED", "name cannot be empty")
			}
			if cmd.Endpoint != nil {
				if err := netguard.Default.ValidateURL(*cmd.Endpoint); err != nil {
					return usecase.Validation("INVALID_ENDPOINT", "endpoint "+err.Error())
				}
			}
			if cmd.Queue != nil {
				if _, err := dispatchqueue.Parse(*cmd.Queue); err != nil {
					return err
				}
			}
			if err := subscription.CheckBindingFilters(cmd.EventTypes); err != nil {
				return usecase.Validation("FILTER_NOT_SUPPORTED", err.Error())
			}
			return nil
		},
		// Per-resource authz needs the loaded row, so it runs post-load in
		// Execute; the coarse "may write subscriptions" permission is on the
		// controller.
		Authorize: usecaseop.Public[UpdateCommand],
		Execute: func(ctx context.Context, cmd UpdateCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SubscriptionUpdated], error) {
			s, err := repo.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if s == nil {
				return nil, httperror.NotFound("Subscription", cmd.ID)
			}
			// Per-resource scope: a non-anchor principal must not mutate another
			// tenant's subscription by guessing its id.
			if err := auth.CheckScopeAccess(auth.FromContext(ctx), ids.StringPtr(s.ClientID)); err != nil {
				return nil, err
			}

			// What this write changes about who signs deliveries and where they
			// go, compared with the stored row.
			change := deliveryChange{
				clientID: ids.StringPtr(s.ClientID), applicationCode: s.ApplicationCode,
				connectionID: trimmed(s.ConnectionID), serviceAcctID: trimmed(s.ServiceAccountID),
			}
			if cmd.Endpoint != nil && *cmd.Endpoint != s.Endpoint {
				change.urlChanged = true
			}
			if id := trimmed(cmd.ConnectionID); id != "" && id != change.connectionID {
				change.connectionID, change.connectionChanged = id, true
			}
			if cmd.ServiceAccountID != nil && trimmed(cmd.ServiceAccountID) != change.serviceAcctID {
				change.serviceAcctID, change.accountChanged = trimmed(cmd.ServiceAccountID), true
			}
			if err := creds.check(ctx, change); err != nil {
				return nil, err
			}

			if cmd.Name != nil {
				s.Name = strings.TrimSpace(*cmd.Name)
			}
			if cmd.Description != nil {
				s.Description = cmd.Description
			}
			if cmd.Endpoint != nil {
				s.Endpoint = *cmd.Endpoint
			}
			// Set-if-provided: a nil/omitted value
			// leaves the existing binding, so connectionId can be re-pointed but not
			// cleared via this endpoint. A blank value (the SPA's edit sends "" for
			// an empty field) is treated as omitted rather than stored as "".
			if cmd.ConnectionID != nil && strings.TrimSpace(*cmd.ConnectionID) != "" {
				id := strings.TrimSpace(*cmd.ConnectionID)
				s.ConnectionID = &id
			}
			if cmd.EventTypes != nil {
				s.EventTypes = cmd.EventTypes
			}
			if cmd.CustomConfig != nil {
				s.CustomConfig = cmd.CustomConfig
			}
			if cmd.Mode != nil {
				s.Mode = common.ParseDispatchMode(*cmd.Mode)
			}
			if err := checkStreamBlockOnError(ctx, repo, s.Mode, s.EventTypes); err != nil {
				return nil, err
			}
			if cmd.TimeoutSeconds != nil {
				s.TimeoutSeconds = *cmd.TimeoutSeconds
			}
			if cmd.MaxRetries != nil {
				s.MaxRetries = *cmd.MaxRetries
			}
			if cmd.DelaySeconds != nil {
				s.DelaySeconds = *cmd.DelaySeconds
			}
			if cmd.MaxAgeSeconds != nil {
				s.MaxAgeSeconds = *cmd.MaxAgeSeconds
			}
			if cmd.DispatchPoolID != nil {
				s.DispatchPoolID = cmd.DispatchPoolID
				if s.DispatchPoolCode, err = poolCode(ctx, repo, cmd.DispatchPoolID); err != nil {
					return nil, err
				}
			}
			if cmd.ServiceAccountID != nil {
				s.ServiceAccountID = cmd.ServiceAccountID
			}
			if cmd.DataOnly != nil {
				s.DataOnly = *cmd.DataOnly
			}
			// Stored canonically upper-case (see CreateCommand.Queue). Unlike
			// the set-if-provided fields above, an explicit blank CLEARS the
			// priority rather than being ignored: there is otherwise no way to
			// put a subscription back on the default lane once it has been
			// moved off it, and "" is not a value the column can hold.
			if cmd.Queue != nil {
				p, _ := dispatchqueue.Parse(*cmd.Queue)
				if p == "" {
					s.Queue = nil
				} else {
					stored := string(p)
					s.Queue = &stored
				}
			}

			event := SubscriptionUpdated{
				Metadata:       usecase.NewEventMetadata(ec, SubscriptionUpdatedType, Source, subjectFor(s.ID)),
				SubscriptionID: s.ID,
				Name:           s.Name,
			}
			return usecaseop.Save(s, repo, event), nil
		},
	}
}
