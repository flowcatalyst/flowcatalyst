package operations

import (
	"context"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// UpdateCommand changes a descriptor's name and description. The code is
// fixed: a descriptor for another code is a new descriptor.
type UpdateCommand struct {
	ID   string  `json:"id"`
	Name *string `json:"name,omitempty"`
	// Description: omitted leaves it; blank clears it.
	Description *string `json:"description,omitempty"`
}

// UpdateDispatchJobDescriptor applies cmd and atomically emits
// [DescriptorUpdated].
func UpdateDispatchJobDescriptor(repo *dispatchjobdescriptor.Repository, apps dispatchjobdescriptor.ApplicationLookup) usecaseop.Operation[UpdateCommand, DescriptorUpdated] {
	return usecaseop.Operation[UpdateCommand, DescriptorUpdated]{
		Name: "UpdateDispatchJobDescriptor",
		Validate: func(_ context.Context, cmd UpdateCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "id is required")
			}
			if cmd.Name != nil {
				return validateName(*cmd.Name)
			}
			return nil
		},
		// The resource-level check needs the loaded row's application, so it
		// runs post-load in Execute; the coarse update permission is on the
		// controller.
		Authorize: usecaseop.Public[UpdateCommand],
		Execute: func(ctx context.Context, cmd UpdateCommand, ec usecase.ExecutionContext) (usecaseop.Plan[DescriptorUpdated], error) {
			d, err := repo.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if d == nil {
				return nil, httperror.NotFound("DispatchJobDescriptor", cmd.ID)
			}
			if err := dispatchjobdescriptor.CheckWrite(ctx, auth.FromContext(ctx), apps, d.ApplicationCode); err != nil {
				return nil, err
			}
			if cmd.Name != nil {
				d.Name = strings.TrimSpace(*cmd.Name)
			}
			if cmd.Description != nil {
				d.Description = optionalText(cmd.Description)
			}
			d.UpdatedAt = time.Now().UTC()

			event := DescriptorUpdated{
				Metadata:     usecase.NewEventMetadata(ec, DescriptorUpdatedType, Source, subjectFor(d.ID)),
				DescriptorID: d.ID,
				Code:         d.Code,
				Name:         d.Name,
			}
			return usecaseop.Save(d, repo, event), nil
		},
	}
}
