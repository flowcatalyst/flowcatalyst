// Package operations holds the dispatch job descriptor use cases.
package operations

import (
	"context"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjobdescriptor"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// CreateCommand is the input DTO.
type CreateCommand struct {
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
}

// validateName checks a descriptor name: required and within the column.
func validateName(name string) error {
	name = strings.TrimSpace(name)
	if name == "" {
		return usecase.Validation("NAME_REQUIRED", "name is required")
	}
	if len(name) > dispatchjobdescriptor.MaxNameLen {
		return usecase.Validation("NAME_TOO_LONG", "name must be at most 255 characters")
	}
	return nil
}

// optionalText is a trimmed description, nil when blank.
func optionalText(s *string) *string {
	if s == nil || strings.TrimSpace(*s) == "" {
		return nil
	}
	v := strings.TrimSpace(*s)
	return &v
}

// CreateDispatchJobDescriptor validates cmd, checks the caller reaches the
// code's application, refuses a code already catalogued, persists the
// descriptor and atomically emits [DescriptorCreated].
func CreateDispatchJobDescriptor(repo *dispatchjobdescriptor.Repository, apps dispatchjobdescriptor.ApplicationLookup) usecaseop.Operation[CreateCommand, DescriptorCreated] {
	return usecaseop.Operation[CreateCommand, DescriptorCreated]{
		Name: "CreateDispatchJobDescriptor",
		Validate: func(_ context.Context, cmd CreateCommand) error {
			code := strings.TrimSpace(cmd.Code)
			if code == "" {
				return usecase.Validation("CODE_REQUIRED", "code is required")
			}
			if len(code) > dispatchjobdescriptor.MaxCodeLen {
				return usecase.Validation("CODE_TOO_LONG", "code must be at most 200 characters")
			}
			if _, err := dispatchjobdescriptor.ParseCode(code); err != nil {
				return usecase.Validation("INVALID_CODE_FORMAT", err.Error())
			}
			return validateName(cmd.Name)
		},
		// Resource-level authorization (the coarse create permission is on the
		// controller): anchor reach, and reach to the code's application.
		Authorize: func(ctx context.Context, cmd CreateCommand) error {
			app, err := dispatchjobdescriptor.ParseCode(strings.TrimSpace(cmd.Code))
			if err != nil {
				return usecase.Validation("INVALID_CODE_FORMAT", err.Error())
			}
			return dispatchjobdescriptor.CheckWrite(ctx, auth.FromContext(ctx), apps, app)
		},
		Execute: func(ctx context.Context, cmd CreateCommand, ec usecase.ExecutionContext) (usecaseop.Plan[DescriptorCreated], error) {
			code := strings.TrimSpace(cmd.Code)
			existing, err := repo.FindByCode(ctx, code)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_code failed", err)
			}
			if existing != nil {
				return nil, usecase.Conflict("CODE_EXISTS", "A descriptor for code '"+code+"' already exists")
			}
			d, err := dispatchjobdescriptor.New(code, strings.TrimSpace(cmd.Name))
			if err != nil {
				return nil, usecase.Validation("INVALID_CODE_FORMAT", err.Error())
			}
			d.Description = optionalText(cmd.Description)

			event := DescriptorCreated{
				Metadata:     usecase.NewEventMetadata(ec, DescriptorCreatedType, Source, subjectFor(d.ID)),
				DescriptorID: d.ID,
				Code:         d.Code,
				Name:         d.Name,
			}
			return usecaseop.Save(d, repo, event), nil
		},
	}
}
