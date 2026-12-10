package operations

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// SyncFlagInput is one code-declared feature flag sent by an application.
type SyncFlagInput struct {
	Key            string   `json:"key"`
	ValueType      string   `json:"valueType"`
	AllowedValues  []string `json:"allowedValues,omitempty"`
	DefaultValue   any      `json:"defaultValue"`
	Description    string   `json:"description,omitempty"`
	Lifecycle      string   `json:"lifecycle,omitempty"`
	Governance     string   `json:"governance,omitempty"`
	ExposeToClient bool     `json:"exposeToClient,omitempty"`
	ReviewAfter    string   `json:"reviewAfter,omitempty"`
}

// SyncFlagsCommand syncs an application's full set of code-declared feature flags.
type SyncFlagsCommand struct {
	ApplicationID   ids.ApplicationID `json:"applicationId"`
	ApplicationCode string            `json:"applicationCode"`
	Flags           []SyncFlagInput   `json:"flags"`
}

// SyncFlags upserts code-declared flag metadata for one application without
// overwriting runtime overrides (killed, defaultOverride, rules, salt, or
// client overrides). Existing flags omitted from the payload are marked
// orphaned (in_code = false) rather than deleted.
func SyncFlags(repo *featureflag.Repository) usecaseop.Operation[SyncFlagsCommand, FeatureFlagsSynced] {
	return usecaseop.Operation[SyncFlagsCommand, FeatureFlagsSynced]{
		Name: "SyncFeatureFlags",
		Validate: func(_ context.Context, cmd SyncFlagsCommand) error {
			if cmd.ApplicationID == "" || strings.TrimSpace(cmd.ApplicationCode) == "" {
				return usecase.Validation("APPLICATION_REQUIRED", "Application is required")
			}
			seen := make(map[string]bool, len(cmd.Flags))
			for _, in := range cmd.Flags {
				if seen[in.Key] {
					return usecase.Validation("DUPLICATE_FLAG_KEY", fmt.Sprintf("duplicate flag key %q in sync payload", in.Key))
				}
				seen[in.Key] = true
				if err := validateSyncFlagInput(in); err != nil {
					return usecase.Validation("INVALID_FLAG_DEFINITION", err.Error())
				}
			}
			return nil
		},
		Authorize: func(ctx context.Context, cmd SyncFlagsCommand) error {
			ac := auth.FromContext(ctx)
			if err := auth.CanSyncFeatureFlags(ac); err != nil {
				return err
			}
			if ac.IsApplicationScoped() || !ac.IsAnchor() {
				if !ac.CanAccessApplication(string(cmd.ApplicationID)) {
					return usecase.Authorization("FORBIDDEN", "Not authorised for application '"+cmd.ApplicationCode+"'")
				}
			}
			return nil
		},
		Execute: func(ctx context.Context, cmd SyncFlagsCommand, ec usecase.ExecutionContext) (usecaseop.Plan[FeatureFlagsSynced], error) {
			existing, err := repo.ListByApplication(ctx, cmd.ApplicationID)
			if err != nil {
				return nil, usecase.Internal("REPO", "list feature flags failed", err)
			}
			byKey := make(map[string]*featureflag.Flag, len(existing))
			for i := range existing {
				byKey[existing[i].Key] = &existing[i]
			}

			incomingKeys := make(map[string]bool, len(cmd.Flags))
			syncedKeys := make([]string, 0, len(cmd.Flags))
			var (
				toSave   []featureflag.Flag
				created  uint32
				updated  uint32
				orphaned uint32
				now      = time.Now().UTC()
			)

			for _, in := range cmd.Flags {
				incomingKeys[in.Key] = true
				syncedKeys = append(syncedKeys, in.Key)

				vt, _ := featureflag.ParseValueType(in.ValueType)
				lc := defaultLifecycle(in.Lifecycle)
				gov := defaultGovernance(in.Governance)
				desc := strings.TrimSpace(in.Description)
				allowed := in.AllowedValues
				if allowed == nil {
					allowed = []string{}
				}

				if cur, ok := byKey[in.Key]; ok {
					if cur.ValueType != vt {
						return nil, usecase.BusinessRule("FLAG_VALUE_TYPE_IMMUTABLE",
							fmt.Sprintf("flag %q already exists with valueType %s and cannot change to %s", in.Key, cur.ValueType, vt))
					}
					changed := !slices.Equal(cur.AllowedValues, allowed) ||
						!reflect.DeepEqual(cur.CodeDefault, in.DefaultValue) ||
						cur.Description != desc ||
						cur.Lifecycle != lc ||
						cur.Governance != gov ||
						cur.ExposeToClient != in.ExposeToClient ||
						cur.ReviewAfter != in.ReviewAfter ||
						!cur.InCode
					if !changed {
						continue
					}
					cp := *cur
					cp.AllowedValues = slices.Clone(allowed)
					cp.CodeDefault = in.DefaultValue
					cp.Description = desc
					cp.Lifecycle = lc
					cp.Governance = gov
					cp.ExposeToClient = in.ExposeToClient
					cp.ReviewAfter = in.ReviewAfter
					cp.InCode = true
					cp.Version++
					cp.UpdatedAt = now
					toSave = append(toSave, cp)
					updated++
					continue
				}

				fl, err := featureflag.NewFlag(cmd.ApplicationID, in.Key, vt, allowed, in.DefaultValue)
				if err != nil {
					return nil, usecase.Validation("INVALID_FLAG_DEFINITION", err.Error())
				}
				fl.Description = desc
				fl.Lifecycle = lc
				fl.Governance = gov
				fl.ExposeToClient = in.ExposeToClient
				fl.ReviewAfter = in.ReviewAfter
				fl.CreatedAt = now
				fl.UpdatedAt = now
				toSave = append(toSave, *fl)
				created++
			}

			for _, cur := range existing {
				if incomingKeys[cur.Key] || !cur.InCode {
					continue
				}
				cp := cur
				cp.InCode = false
				cp.Version++
				cp.UpdatedAt = now
				toSave = append(toSave, cp)
				orphaned++
			}

			event := FeatureFlagsSynced{
				Metadata: usecase.NewEventMetadata(ec, FeatureFlagsSyncedType, FeatureFlagSourceConst,
					"platform.feature-flags."+cmd.ApplicationCode),
				ApplicationID:   cmd.ApplicationID,
				ApplicationCode: cmd.ApplicationCode,
				Created:         created,
				Updated:         updated,
				Orphaned:        orphaned,
				SyncedKeys:      syncedKeys,
			}
			return usecaseop.SaveAll(toSave, repo.SyncPersister(), event), nil
		},
	}
}

func defaultLifecycle(raw string) featureflag.Lifecycle {
	if raw == "" {
		return featureflag.LifecycleRelease
	}
	lc, _ := featureflag.ParseLifecycle(raw)
	return lc
}

func defaultGovernance(raw string) featureflag.Governance {
	if raw == "" {
		return featureflag.GovernanceOperatorsOnly
	}
	gov, _ := featureflag.ParseGovernance(raw)
	return gov
}

func validateSyncFlagInput(in SyncFlagInput) error {
	if !featureflag.IsValidKey(in.Key) {
		return fmt.Errorf("flag key %q must match ^[a-z][a-z0-9._-]{0,99}$", in.Key)
	}
	vt, ok := featureflag.ParseValueType(in.ValueType)
	if !ok {
		return fmt.Errorf("flag %q has invalid valueType %q (must be BOOL or ENUM)", in.Key, in.ValueType)
	}
	if utf8.RuneCountInString(strings.TrimSpace(in.Description)) > featureflag.MaxDescriptionLength {
		return fmt.Errorf("flag %q description exceeds %d characters", in.Key, featureflag.MaxDescriptionLength)
	}
	if in.Lifecycle != "" {
		if _, ok := featureflag.ParseLifecycle(in.Lifecycle); !ok {
			return fmt.Errorf("flag %q has invalid lifecycle %q", in.Key, in.Lifecycle)
		}
	}
	if in.Governance != "" {
		if _, ok := featureflag.ParseGovernance(in.Governance); !ok {
			return fmt.Errorf("flag %q has invalid governance %q", in.Key, in.Governance)
		}
	}
	if in.ReviewAfter != "" {
		if _, err := time.Parse(time.DateOnly, in.ReviewAfter); err != nil {
			return fmt.Errorf("flag %q reviewAfter %q must be YYYY-MM-DD", in.Key, in.ReviewAfter)
		}
	}
	switch vt {
	case featureflag.ValueBool:
		if len(in.AllowedValues) > 0 {
			return fmt.Errorf("bool flag %q must not declare allowedValues", in.Key)
		}
		if _, ok := in.DefaultValue.(bool); !ok {
			return fmt.Errorf("bool flag %q defaultValue must be a boolean", in.Key)
		}
	case featureflag.ValueEnum:
		if len(in.AllowedValues) == 0 {
			return fmt.Errorf("enum flag %q must declare at least one allowed value", in.Key)
		}
		seen := make(map[string]bool, len(in.AllowedValues))
		for _, v := range in.AllowedValues {
			if !featureflag.IsValidEnumValue(v) {
				return fmt.Errorf("enum flag %q has invalid allowed value %q", in.Key, v)
			}
			if seen[v] {
				return fmt.Errorf("enum flag %q duplicates allowed value %q", in.Key, v)
			}
			seen[v] = true
		}
		s, ok := in.DefaultValue.(string)
		if !ok || !seen[s] {
			return fmt.Errorf("enum flag %q defaultValue %v must be in allowedValues", in.Key, in.DefaultValue)
		}
	}
	return nil
}
