package operations

import (
	"context"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// UpdateCommand is the input DTO for UpdateEventType.
type UpdateCommand struct {
	ID          string  `json:"id"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	// ClientScoped: nil leaves the current value unchanged.
	ClientScoped *bool `json:"clientScoped,omitempty"`
	// StorageMode: nil/blank leaves the current value unchanged.
	StorageMode *string `json:"storageMode,omitempty"`
}

// UpdateEventType mutates name + description on an existing event type
// and atomically emits an [EventTypeUpdated] event.
func UpdateEventType(repo *eventtype.Repository) usecaseop.Operation[UpdateCommand, EventTypeUpdated] {
	return usecaseop.Operation[UpdateCommand, EventTypeUpdated]{
		Name: "UpdateEventType",
		Validate: func(_ context.Context, cmd UpdateCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "Event type id is required")
			}
			if strings.TrimSpace(cmd.Name) == "" {
				return usecase.Validation("NAME_REQUIRED", "Event type name is required")
			}
			if cmd.StorageMode != nil && strings.TrimSpace(*cmd.StorageMode) != "" {
				if _, ok := eventtype.ParseStorageMode(strings.TrimSpace(*cmd.StorageMode)); !ok {
					return usecase.Validation("INVALID_STORAGE_MODE",
						"storageMode must be DURABLE or STREAM")
				}
			}
			return nil
		},
		// Per-resource authz needs the loaded row, so it runs post-load in
		// Execute; the coarse "may update event types" permission is on the
		// controller.
		Authorize: usecaseop.Public[UpdateCommand],
		Execute: func(ctx context.Context, cmd UpdateCommand, ec usecase.ExecutionContext) (usecaseop.Plan[EventTypeUpdated], error) {
			et, err := repo.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if et == nil {
				return nil, httperror.NotFound("EventType", cmd.ID)
			}
			if err := auth.CheckScopeAccess(auth.FromContext(ctx), ids.StringPtr(et.ClientID)); err != nil {
				return nil, err
			}

			et.Name = cmd.Name
			et.Description = cmd.Description
			if cmd.ClientScoped != nil {
				et.ClientScoped = *cmd.ClientScoped
			}
			if cmd.StorageMode != nil && strings.TrimSpace(*cmd.StorageMode) != "" {
				mode, _ := eventtype.ParseStorageMode(strings.TrimSpace(*cmd.StorageMode))
				if mode == eventtype.StorageStream && et.StorageMode != eventtype.StorageStream {
					if err := checkNoBlockingSubscriptions(ctx, repo, et.Code); err != nil {
						return nil, err
					}
				}
				et.StorageMode = mode
			}

			event := EventTypeUpdated{
				Metadata:    usecase.NewEventMetadata(ec, EventTypeUpdatedType, EventTypeSourceConst, subjectFor(et.ID)),
				EventTypeID: et.ID,
				Name:        et.Name,
				Description: et.Description,
			}
			return usecaseop.Save(et, repo, event), nil
		},
	}
}

// checkNoBlockingSubscriptions refuses setting an event type to STREAM while
// any ACTIVE BLOCK_ON_ERROR subscription matches its code (exact or wildcard).
func checkNoBlockingSubscriptions(ctx context.Context, repo *eventtype.Repository, code string) error {
	blocking, err := repo.BlockingActiveSubscriptionsForCode(ctx, code)
	if err != nil {
		return usecase.Internal("REPO", "blocking subscription check failed", err)
	}
	return CheckBlockingSubscriptionsForStream(code, blocking)
}

// CheckBlockingSubscriptionsForStream is the pure validation check shared by
// CreateEventType, UpdateEventType, and SyncEventTypes.
func CheckBlockingSubscriptionsForStream(eventTypeCode string, blockingSubCodes []string) error {
	if len(blockingSubCodes) == 0 {
		return nil
	}
	return usecase.Validation("STREAM_BLOCK_ON_ERROR_NOT_SUPPORTED",
		"Event type '"+eventTypeCode+"' cannot use storageMode STREAM while active BLOCK_ON_ERROR subscriptions match it: "+
			strings.Join(blockingSubCodes, ", ")+
			" (switch those subscriptions to IMMEDIATE or NEXT_ON_ERROR first)")
}
