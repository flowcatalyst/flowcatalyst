package operations

import (
	"context"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// UpdateFlagCommand mutates operator-controlled runtime state on a feature flag.
// Nil/false patch flags leave the corresponding field untouched.
type UpdateFlagCommand struct {
	ApplicationID   ids.ApplicationID  `json:"applicationId"`
	ApplicationCode string             `json:"applicationCode"`
	Key             string             `json:"key"`
	Killed          *bool              `json:"killed,omitempty"`
	SetDefault      bool               `json:"setDefault,omitempty"`
	ClearDefault    bool               `json:"clearDefault,omitempty"`
	DefaultOverride any                `json:"defaultOverride,omitempty"`
	SetRules        bool               `json:"setRules,omitempty"`
	Rules           []featureflag.Rule `json:"rules,omitempty"`
	RotateSalt      bool               `json:"rotateSalt,omitempty"`
}

// UpdateFlag applies operator mutations to a feature flag's master kill switch,
// global default override, global targeting rules, and/or rollout salt.
// Emits FeatureFlagKilled when activating the kill switch, otherwise FeatureFlagUpdated.
func UpdateFlag(repo *featureflag.Repository) usecaseop.Operation[UpdateFlagCommand, usecase.DomainEvent] {
	return usecaseop.Operation[UpdateFlagCommand, usecase.DomainEvent]{
		Name: "UpdateFeatureFlag",
		Validate: func(_ context.Context, cmd UpdateFlagCommand) error {
			if cmd.ApplicationID == "" || strings.TrimSpace(cmd.ApplicationCode) == "" {
				return usecase.Validation("APPLICATION_REQUIRED", "Application is required")
			}
			if !featureflag.IsValidKey(cmd.Key) {
				return usecase.Validation("INVALID_FLAG_KEY", "Invalid feature flag key")
			}
			if cmd.SetDefault && cmd.ClearDefault {
				return usecase.Validation("CONFLICTING_DEFAULT_PATCH", "Cannot both set and clear defaultOverride")
			}
			return nil
		},
		Authorize: func(ctx context.Context, cmd UpdateFlagCommand) error {
			ac := auth.FromContext(ctx)
			if err := auth.CanManageFeatureFlags(ac); err != nil {
				return err
			}
			if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(cmd.ApplicationID)) {
				return usecase.Authorization("FORBIDDEN", "Not authorised for application '"+cmd.ApplicationCode+"'")
			}
			return nil
		},
		Execute: func(ctx context.Context, cmd UpdateFlagCommand, ec usecase.ExecutionContext) (usecaseop.Plan[usecase.DomainEvent], error) {
			fl, err := repo.FindByAppAndKey(ctx, cmd.ApplicationID, cmd.Key)
			if err != nil {
				return nil, usecase.Internal("REPO", "find feature flag failed", err)
			}
			if fl == nil {
				return nil, usecase.NotFound("FEATURE_FLAG_NOT_FOUND", "Feature flag not found")
			}

			wasKilled := fl.Killed
			if cmd.Killed != nil {
				fl.Killed = *cmd.Killed
			}
			if cmd.ClearDefault {
				fl.DefaultOverride = nil
			} else if cmd.SetDefault {
				switch {
				case cmd.DefaultOverride == nil:
					fl.DefaultOverride = nil
				case !featureflag.IsValidValue(fl.ValueType, fl.AllowedValues, cmd.DefaultOverride):
					return nil, usecase.Validation("INVALID_FLAG_VALUE", "defaultOverride is not valid for this flag")
				default:
					fl.DefaultOverride = cmd.DefaultOverride
				}
			}
			if cmd.SetRules {
				rules := cmd.Rules
				if rules == nil {
					rules = []featureflag.Rule{}
				}
				if err := featureflag.ValidateRules(rules, fl.ValueType, fl.AllowedValues); err != nil {
					return nil, usecase.Validation("INVALID_FLAG_RULES", err.Error())
				}
				fl.Rules = rules
			}
			if cmd.RotateSalt {
				fl.Salt = featureflag.NewSalt()
			}
			fl.Version++
			fl.UpdatedAt = time.Now().UTC()

			var ev usecase.DomainEvent
			if !wasKilled && fl.Killed {
				ev = FeatureFlagKilled{
					Metadata:        usecase.NewEventMetadata(ec, FeatureFlagKilledType, FeatureFlagSourceConst, flagSubject(fl.ID)),
					FlagID:          fl.ID,
					ApplicationID:   fl.ApplicationID,
					ApplicationCode: cmd.ApplicationCode,
					Key:             fl.Key,
					Version:         fl.Version,
				}
			} else {
				ev = FeatureFlagUpdated{
					Metadata:        usecase.NewEventMetadata(ec, FeatureFlagUpdatedType, FeatureFlagSourceConst, flagSubject(fl.ID)),
					FlagID:          fl.ID,
					ApplicationID:   fl.ApplicationID,
					ApplicationCode: cmd.ApplicationCode,
					Key:             fl.Key,
					Killed:          fl.Killed,
					Version:         fl.Version,
				}
			}
			return usecaseop.Save[featureflag.Flag, usecase.DomainEvent](fl, repo.RuntimeUpdater(), ev), nil
		},
	}
}
