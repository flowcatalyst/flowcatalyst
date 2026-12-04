package operations

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// SyncMeterInput is one meter of a sync.
type SyncMeterInput struct {
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	Unit        string  `json:"unit"`
}

// SyncMetersCommand replaces an application's set of meters: the payload is the set.
type SyncMetersCommand struct {
	ApplicationID   string           `json:"applicationId"`
	ApplicationCode string           `json:"applicationCode"`
	Meters          []SyncMeterInput `json:"meters"`
}

// The refusals of a meters sync. Every one refuses the whole sync; nothing is written.
const (
	CodeMeterCodeInvalid  = "METER_CODE_INVALID"
	CodeMeterNotOwned     = "METER_NOT_OWNED"
	CodeMeterDuplicate    = "METER_DUPLICATE"
	CodeMeterUnitInvalid  = "METER_UNIT_INVALID"
	CodeMeterInvalid      = "METER_INVALID"
	CodeMeterUnitChanged  = "METER_UNIT_CHANGED"
	codeApplicationNeeded = "APPLICATION_REQUIRED"
)

// SyncMeters makes the application's meters the listed set: a new code is created, a listed
// meter's name and description are updated, an unlisted one is retired (never deleted) and a
// retired one that is listed again is restored. A listed meter whose unit differs from the stored
// one refuses the whole sync (409 METER_UNIT_CHANGED): a statement that added bytes to kilobytes
// would be wrong without anyone noticing.
//
// Authorization is the handler's (the sync permission and requireAppAccess on the application of
// the path): the op is reached only through that route, and Validate confines every code to the
// command's application.
func SyncMeters(repo *meter.Repository) usecaseop.Operation[SyncMetersCommand, MetersSynced] {
	return usecaseop.Operation[SyncMetersCommand, MetersSynced]{
		Name:      "SyncMeters",
		Validate:  validateSync,
		Authorize: usecaseop.Public[SyncMetersCommand],
		Execute: func(ctx context.Context, cmd SyncMetersCommand, ec usecase.ExecutionContext) (usecaseop.Plan[MetersSynced], error) {
			existing, err := repo.FindByApplication(ctx, cmd.ApplicationID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find meters failed", err)
			}
			byCode := make(map[string]*meter.Meter, len(existing))
			for i := range existing {
				byCode[existing[i].Code] = &existing[i]
			}
			now := time.Now().UTC()
			var (
				changed                   []meter.Meter
				created, updated, retired uint32
				listed                    = make(map[string]bool, len(cmd.Meters))
				codes                     = make([]string, 0, len(cmd.Meters))
			)
			for _, in := range cmd.Meters {
				listed[in.Code] = true
				codes = append(codes, in.Code)
				cur, ok := byCode[in.Code]
				if !ok {
					seg, _ := meter.ParseCode(in.Code) // validated
					changed = append(changed, *meter.New(cmd.ApplicationID, seg, in.Code, in.Name, in.Description, in.Unit, now))
					created++
					continue
				}
				if cur.Unit != in.Unit {
					return nil, usecase.Conflict(CodeMeterUnitChanged, fmt.Sprintf(
						"the unit of meter %s is %q and cannot change to %q: declare a new meter for a new unit", in.Code, cur.Unit, in.Unit))
				}
				if cur.Name == in.Name && sameText(cur.Description, in.Description) && !cur.Retired {
					continue
				}
				cur.Name, cur.Description, cur.Retired, cur.UpdatedAt = in.Name, in.Description, false, now
				changed = append(changed, *cur)
				updated++
			}
			for _, cur := range existing {
				if listed[cur.Code] || cur.Retired {
					continue
				}
				cur.Retired, cur.UpdatedAt = true, now
				changed = append(changed, cur)
				retired++
			}
			event := MetersSynced{
				Metadata:        usecase.NewEventMetadata(ec, MetersSyncedType, MeterSourceConst, "platform.meters."+cmd.ApplicationCode),
				ApplicationCode: cmd.ApplicationCode,
				Created:         created, Updated: updated, Retired: retired,
				SyncedCodes: codes,
			}
			return usecaseop.SaveAll(changed, repo, event), nil
		},
	}
}

func validateSync(_ context.Context, cmd SyncMetersCommand) error {
	if strings.TrimSpace(cmd.ApplicationID) == "" || strings.TrimSpace(cmd.ApplicationCode) == "" {
		return usecase.Validation(codeApplicationNeeded, "the application is required")
	}
	seen := make(map[string]bool, len(cmd.Meters))
	for _, in := range cmd.Meters {
		seg, err := meter.ParseCode(in.Code)
		if err != nil {
			return usecase.Validation(CodeMeterCodeInvalid, err.Error())
		}
		if seg.Application != cmd.ApplicationCode {
			return usecase.Validation(CodeMeterNotOwned, fmt.Sprintf(
				"the meter %s belongs to application %s, not %s: an application syncs its own meters", in.Code, seg.Application, cmd.ApplicationCode))
		}
		if seen[in.Code] {
			return usecase.Validation(CodeMeterDuplicate, "the meter "+in.Code+" is listed twice")
		}
		seen[in.Code] = true
		if !meter.ValidUnit(in.Unit) {
			return usecase.Validation(CodeMeterUnitInvalid, fmt.Sprintf("the unit of meter %s is [a-z][a-z0-9-]{0,31}: %q", in.Code, in.Unit))
		}
		if n := len([]rune(strings.TrimSpace(in.Name))); n == 0 || n > meter.MaxNameLength {
			return usecase.Validation(CodeMeterInvalid, fmt.Sprintf("the name of meter %s is 1 to %d characters", in.Code, meter.MaxNameLength))
		}
		if in.Description != nil && len([]rune(*in.Description)) > meter.MaxDescriptionLength {
			return usecase.Validation(CodeMeterInvalid, fmt.Sprintf("the description of meter %s is at most %d characters", in.Code, meter.MaxDescriptionLength))
		}
	}
	return nil
}

// sameText compares two optional texts by value (nil equals nil only).
func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}
