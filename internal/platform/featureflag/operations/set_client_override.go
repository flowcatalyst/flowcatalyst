package operations

import (
	"context"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// ClientAppConfigLookup verifies that a client is enabled for an application.
// Satisfied by *application.ClientConfigRepo.
type ClientAppConfigLookup interface {
	FindByApplicationAndClient(ctx context.Context, applicationID, clientID string) (*application.ClientConfig, error)
}

// SetClientOverrideCommand creates or updates one client's override on a flag.
type SetClientOverrideCommand struct {
	ApplicationID   ids.ApplicationID  `json:"applicationId"`
	ApplicationCode string             `json:"applicationCode"`
	Key             string             `json:"key"`
	ClientID        ids.ClientID       `json:"clientId"`
	SetValue        bool               `json:"setValue,omitempty"`
	ClearValue      bool               `json:"clearValue,omitempty"`
	Value           any                `json:"value,omitempty"`
	SetSubRules     bool               `json:"setSubRules,omitempty"`
	SubRules        []featureflag.Rule `json:"subRules,omitempty"`
	Locked          *bool              `json:"locked,omitempty"`
	OnBehalfOf      *string            `json:"onBehalfOf,omitempty"`
}

// SetClientOverride creates or updates a client override. Handles both:
//   - Platform operators (anchor + platform:admin:flags:manage): unrestricted across
//     OPERATORS_ONLY and CLIENT_MANAGED flags, may lock/unlock and edit locked rows.
//   - Delegated application callers (platform:application-service:flags:client-override):
//     confined to own application, enabled clients, CLIENT_MANAGED flags, unlocked
//     overrides, and cannot mutate Locked.
func SetClientOverride(repo *featureflag.Repository, clientConfigs ClientAppConfigLookup) usecaseop.Operation[SetClientOverrideCommand, FeatureFlagClientOverrideSet] {
	return usecaseop.Operation[SetClientOverrideCommand, FeatureFlagClientOverrideSet]{
		Name: "SetFeatureFlagClientOverride",
		Validate: func(_ context.Context, cmd SetClientOverrideCommand) error {
			if cmd.ApplicationID == "" || strings.TrimSpace(cmd.ApplicationCode) == "" {
				return usecase.Validation("APPLICATION_REQUIRED", "Application is required")
			}
			if !featureflag.IsValidKey(cmd.Key) {
				return usecase.Validation("INVALID_FLAG_KEY", "Invalid feature flag key")
			}
			if cmd.ClientID == "" {
				return usecase.Validation("CLIENT_REQUIRED", "Client is required")
			}
			if cmd.SetValue && cmd.ClearValue {
				return usecase.Validation("CONFLICTING_VALUE_PATCH", "Cannot both set and clear value")
			}
			return nil
		},
		Authorize: func(ctx context.Context, cmd SetClientOverrideCommand) error {
			ac := auth.FromContext(ctx)
			if err := auth.CanSetFeatureFlagClientOverride(ac); err != nil {
				return err
			}
			if ac.IsApplicationScoped() || !ac.IsAnchor() {
				if !ac.CanAccessApplication(string(cmd.ApplicationID)) {
					return usecase.Authorization("FORBIDDEN", "Not authorised for application '"+cmd.ApplicationCode+"'")
				}
			}
			if !auth.IsFeatureFlagOperator(ac) {
				if cmd.Locked != nil {
					return usecase.Authorization("FLAG_LOCK_OPERATORS_ONLY", "Only platform operators may lock or unlock a client override")
				}
				if !ac.IsAnchor() && !ac.CanAccessClient(string(cmd.ClientID)) {
					return usecase.Authorization("FORBIDDEN", "Not authorised for this client")
				}
				if clientConfigs == nil {
					return usecase.Internal("MISCONFIGURED", "client application config lookup is not configured", nil)
				}
				cfg, err := clientConfigs.FindByApplicationAndClient(ctx, string(cmd.ApplicationID), string(cmd.ClientID))
				if err != nil {
					return usecase.Internal("REPO", "lookup client application config failed", err)
				}
				if cfg == nil || !cfg.Enabled {
					return usecase.Authorization("CLIENT_NOT_ENABLED_FOR_APPLICATION", "Client is not active and enabled for this application")
				}
				active, err := repo.IsClientActive(ctx, cmd.ClientID)
				if err != nil {
					return usecase.Internal("REPO", "lookup client status failed", err)
				}
				if !active {
					return usecase.Authorization("CLIENT_NOT_ENABLED_FOR_APPLICATION", "Client is not active and enabled for this application")
				}
			}
			return nil
		},
		Execute: func(ctx context.Context, cmd SetClientOverrideCommand, ec usecase.ExecutionContext) (usecaseop.Plan[FeatureFlagClientOverrideSet], error) {
			ac := auth.FromContext(ctx)
			isOperator := auth.IsFeatureFlagOperator(ac)

			var effectiveOBO *string
			if cmd.OnBehalfOf != nil {
				obo, err := featureflag.OnBehalfOf(ac, *cmd.OnBehalfOf)
				if err != nil {
					return nil, err
				}
				if obo != "" {
					effectiveOBO = &obo
				}
			}

			fl, err := repo.FindByAppAndKey(ctx, cmd.ApplicationID, cmd.Key)
			if err != nil {
				return nil, usecase.Internal("REPO", "find feature flag failed", err)
			}
			if fl == nil {
				return nil, usecase.NotFound("FEATURE_FLAG_NOT_FOUND", "Feature flag not found")
			}
			if !isOperator && fl.Governance != featureflag.GovernanceClientManaged {
				return nil, usecase.Authorization("FLAG_OPERATORS_ONLY", "Feature flag is managed by platform operators only")
			}

			ov, err := repo.FindOverride(ctx, fl.ID, cmd.ClientID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find client override failed", err)
			}
			if ov != nil && ov.Locked && !isOperator {
				return nil, usecase.Authorization("FLAG_LOCKED", "Client override is locked by a platform operator")
			}
			if ov == nil {
				ov = featureflag.NewClientOverride(fl, cmd.ClientID)
			} else {
				ov.Version++
			}

			if cmd.ClearValue {
				ov.Value = nil
			} else if cmd.SetValue {
				ov.Value = cmd.Value
			}
			if cmd.SetSubRules {
				if cmd.SubRules == nil {
					ov.SubRules = []featureflag.Rule{}
				} else {
					ov.SubRules = cmd.SubRules
				}
			}
			if cmd.Locked != nil {
				ov.Locked = *cmd.Locked
			}
			if err := ov.ValidateFor(fl); err != nil {
				return nil, usecase.Validation("INVALID_CLIENT_OVERRIDE", err.Error())
			}
			ov.UpdatedAt = time.Now().UTC()

			ev := FeatureFlagClientOverrideSet{
				Metadata:        usecase.NewEventMetadata(ec, FeatureFlagClientOverrideSetType, FeatureFlagSourceConst, flagSubject(fl.ID)),
				OverrideID:      ov.ID,
				FlagID:          fl.ID,
				ApplicationID:   fl.ApplicationID,
				ApplicationCode: cmd.ApplicationCode,
				Key:             fl.Key,
				ClientID:        ov.ClientID,
				Locked:          ov.Locked,
				OnBehalfOf:      effectiveOBO,
			}
			var persister usecasepgx.Persist[featureflag.ClientOverride] = repo.Overrides()
			if !isOperator {
				persister = repo.DelegatedOverrides()
			}
			return usecaseop.Save(ov, persister, ev), nil
		},
	}
}
