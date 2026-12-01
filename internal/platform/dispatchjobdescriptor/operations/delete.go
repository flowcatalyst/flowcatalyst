package operations

import (
	"context"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// DeleteCommand is the input DTO.
type DeleteCommand struct {
	ID string `json:"id"`
}

// DeleteDispatchJobDescriptor removes a descriptor (its jobs fall back to
// their stored descriptor, then their code) and atomically emits
// [DescriptorDeleted].
func DeleteDispatchJobDescriptor(repo *dispatchjobdescriptor.Repository, apps dispatchjobdescriptor.ApplicationLookup) usecaseop.Operation[DeleteCommand, DescriptorDeleted] {
	return usecaseop.Operation[DeleteCommand, DescriptorDeleted]{
		Name: "DeleteDispatchJobDescriptor",
		Validate: func(_ context.Context, cmd DeleteCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "id is required")
			}
			return nil
		},
		// Post-load in Execute, as update.
		Authorize: usecaseop.Public[DeleteCommand],
		Execute: func(ctx context.Context, cmd DeleteCommand, ec usecase.ExecutionContext) (usecaseop.Plan[DescriptorDeleted], error) {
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
			event := DescriptorDeleted{
				Metadata:     usecase.NewEventMetadata(ec, DescriptorDeletedType, Source, subjectFor(d.ID)),
				DescriptorID: d.ID,
				Code:         d.Code,
			}
			return usecaseop.Delete(d, repo, event), nil
		},
	}
}
