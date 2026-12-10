package operations

import (
	"context"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// DeleteClientOverrideCommand removes one client's override for a feature flag.
type DeleteClientOverrideCommand struct {
	ApplicationID   ids.ApplicationID `json:"applicationId"`
	ApplicationCode string            `json:"applicationCode"`
	Key             string            `json:"key"`
	ClientID        ids.ClientID      `json:"clientId"`
	OnBehalfOf      *string           `json:"onBehalfOf,omitempty"`
}

// DeleteClientOverride removes a client override with the same operator vs
// delegated-application governance and lock rules as SetClientOverride.
func DeleteClientOverride(repo *featureflag.Repository, clientConfigs ClientAppConfigLookup) usecaseop.Operation[DeleteClientOverrideCommand, FeatureFlagClientOverrideDeleted] {
	return usecaseop.Operation[DeleteClientOverrideCommand, FeatureFlagClientOverrideDeleted]{
		Name: "DeleteFeatureFlagClientOverride",
		Validate: func(_ context.Context, cmd DeleteClientOverrideCommand) error {
			if cmd.ApplicationID == "" || strings.TrimSpace(cmd.ApplicationCode) == "" {
				return usecase.Validation("APPLICATION_REQUIRED", "Application is required")
			}
			if !featureflag.IsValidKey(cmd.Key) {
				return usecase.Validation("INVALID_FLAG_KEY", "Invalid feature flag key")
			}
			if cmd.ClientID == "" {
				return usecase.Validation("CLIENT_REQUIRED", "Client is required")
			}
			return nil
		},
		Authorize: func(ctx context.Context, cmd DeleteClientOverrideCommand) error {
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
		Execute: func(ctx context.Context, cmd DeleteClientOverrideCommand, ec usecase.ExecutionContext) (usecaseop.Plan[FeatureFlagClientOverrideDeleted], error) {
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
			if ov == nil {
				return nil, usecase.NotFound("CLIENT_OVERRIDE_NOT_FOUND", "Client override not found")
			}
			if ov.Locked && !isOperator {
				return nil, usecase.Authorization("FLAG_LOCKED", "Client override is locked by a platform operator")
			}

			ev := FeatureFlagClientOverrideDeleted{
				Metadata:        usecase.NewEventMetadata(ec, FeatureFlagClientOverrideDeletedType, FeatureFlagSourceConst, flagSubject(fl.ID)),
				OverrideID:      ov.ID,
				FlagID:          fl.ID,
				ApplicationID:   fl.ApplicationID,
				ApplicationCode: cmd.ApplicationCode,
				Key:             fl.Key,
				ClientID:        ov.ClientID,
				OnBehalfOf:      effectiveOBO,
			}
			var persister usecasepgx.Persist[featureflag.ClientOverride] = repo.Overrides()
			if !isOperator {
				persister = repo.DelegatedOverrides()
			}
			return usecaseop.Delete(ov, persister, ev), nil
		},
	}
}
