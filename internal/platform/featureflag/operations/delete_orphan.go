package operations

import (
	"context"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// DeleteOrphanFlagCommand deletes an orphaned (in_code == false) feature flag
// and all of its client overrides.
type DeleteOrphanFlagCommand struct {
	ApplicationID   ids.ApplicationID `json:"applicationId"`
	ApplicationCode string            `json:"applicationCode"`
	Key             string            `json:"key"`
}

// DeleteOrphanFlag deletes a feature flag that is no longer declared in code.
// Operator-only (platform:admin:flags:manage). Refuses flags still in code.
func DeleteOrphanFlag(repo *featureflag.Repository) usecaseop.Operation[DeleteOrphanFlagCommand, FeatureFlagDeleted] {
	return usecaseop.Operation[DeleteOrphanFlagCommand, FeatureFlagDeleted]{
		Name: "DeleteOrphanFeatureFlag",
		Validate: func(_ context.Context, cmd DeleteOrphanFlagCommand) error {
			if cmd.ApplicationID == "" || strings.TrimSpace(cmd.ApplicationCode) == "" {
				return usecase.Validation("APPLICATION_REQUIRED", "Application is required")
			}
			if !featureflag.IsValidKey(cmd.Key) {
				return usecase.Validation("INVALID_FLAG_KEY", "Invalid feature flag key")
			}
			return nil
		},
		Authorize: func(ctx context.Context, cmd DeleteOrphanFlagCommand) error {
			ac := auth.FromContext(ctx)
			if err := auth.CanManageFeatureFlags(ac); err != nil {
				return err
			}
			if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(cmd.ApplicationID)) {
				return usecase.Authorization("FORBIDDEN", "Not authorised for application '"+cmd.ApplicationCode+"'")
			}
			return nil
		},
		Execute: func(ctx context.Context, cmd DeleteOrphanFlagCommand, ec usecase.ExecutionContext) (usecaseop.Plan[FeatureFlagDeleted], error) {
			fl, err := repo.FindByAppAndKey(ctx, cmd.ApplicationID, cmd.Key)
			if err != nil {
				return nil, usecase.Internal("REPO", "find feature flag failed", err)
			}
			if fl == nil {
				return nil, usecase.NotFound("FEATURE_FLAG_NOT_FOUND", "Feature flag not found")
			}
			if fl.InCode {
				return nil, usecase.BusinessRule("FLAG_IN_CODE", "Cannot delete a feature flag that is still declared in application code")
			}
			ev := FeatureFlagDeleted{
				Metadata:        usecase.NewEventMetadata(ec, FeatureFlagDeletedType, FeatureFlagSourceConst, flagSubject(fl.ID)),
				FlagID:          fl.ID,
				ApplicationID:   fl.ApplicationID,
				ApplicationCode: cmd.ApplicationCode,
				Key:             fl.Key,
			}
			return usecaseop.Delete(fl, repo, ev), nil
		},
	}
}
