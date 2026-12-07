package operations

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// SyncEventTypeInput is one entry in a sync batch.
type SyncEventTypeInput struct {
	Code        string          `json:"code"`
	Name        string          `json:"name"`
	Description *string         `json:"description,omitempty"`
	StorageMode *string         `json:"storageMode,omitempty"`
	Schema      json.RawMessage `json:"schema,omitempty"`
}

// SyncEventTypesCommand is the input DTO. RemoveUnlisted=true removes
// API-sourced event types that aren't in EventTypes (UI/CODE sources
// are never touched by sync).
type SyncEventTypesCommand struct {
	ApplicationCode string               `json:"applicationCode"`
	EventTypes      []SyncEventTypeInput `json:"eventTypes"`
	RemoveUnlisted  bool                 `json:"removeUnlisted,omitempty"`
}

// SyncEventTypes bulk-upserts an application's event-type catalog within
// a single transaction. Emits a per-row [EventTypeCreated], [EventTypeUpdated],
// or [EventTypeDeleted] event for every row touched, alongside one
// [EventTypesSynced] rollup carrying the create/update/delete counts.
// All event writes are atomic with the row writes via [usecaseop.Sync].
//
// Authorization is intentionally [usecaseop.Public]: this op is reached by two
// entry points with different gating — the app-scoped SDK sync (CanSyncEventTypes
// + per-application access) and the anchor-only BFF platform-catalogue sync
// (which uses a "platform" pseudo-code, not a real application). Each entry
// point keeps its own gate; baking either into the op would break the other.
func SyncEventTypes(repo *eventtype.Repository) usecaseop.Operation[SyncEventTypesCommand, EventTypesSynced] {
	return usecaseop.Operation[SyncEventTypesCommand, EventTypesSynced]{
		Name: "SyncEventTypes",
		Validate: func(_ context.Context, cmd SyncEventTypesCommand) error {
			if strings.TrimSpace(cmd.ApplicationCode) == "" {
				return usecase.Validation("APPLICATION_CODE_REQUIRED", "Application code is required")
			}
			for _, in := range cmd.EventTypes {
				if in.StorageMode != nil && strings.TrimSpace(*in.StorageMode) != "" {
					if _, ok := eventtype.ParseStorageMode(strings.TrimSpace(*in.StorageMode)); !ok {
						return usecase.Validation("INVALID_STORAGE_MODE",
							fmt.Sprintf("storageMode must be DURABLE or STREAM (offending code: %q)", in.Code))
					}
				}
			}
			return nil
		},
		Authorize: usecaseop.Public[SyncEventTypesCommand],
		Execute: func(ctx context.Context, cmd SyncEventTypesCommand, ec usecase.ExecutionContext) (usecaseop.Plan[EventTypesSynced], error) {
			existing, err := repo.FindByApplication(ctx, cmd.ApplicationCode)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_application failed", err)
			}

			existingByCode := make(map[string]*eventtype.EventType, len(existing))
			for i := range existing {
				existingByCode[existing[i].Code] = &existing[i]
			}
			incomingCodes := make(map[string]struct{}, len(cmd.EventTypes))
			for _, in := range cmd.EventTypes {
				incomingCodes[in.Code] = struct{}{}
			}

			var (
				saves       []usecasepgx.SyncSaveItem[eventtype.EventType]
				deletes     []usecasepgx.SyncDeleteItem[eventtype.EventType]
				syncedCodes = make([]string, 0, len(cmd.EventTypes))
				created     int
				updated     int
				deleted     int
			)

			var schemas schemaTally
			for _, in := range cmd.EventTypes {
				syncedCodes = append(syncedCodes, in.Code)
				if cur, ok := existingByCode[in.Code]; ok {
					changed := cur.Name != in.Name || !sameText(cur.Description, in.Description)
					cur.Name = in.Name
					cur.Description = in.Description
					if in.StorageMode != nil && strings.TrimSpace(*in.StorageMode) != "" {
						mode, _ := eventtype.ParseStorageMode(strings.TrimSpace(*in.StorageMode))
						if cur.StorageMode != mode {
							if mode == eventtype.StorageStream {
								if err := checkNoBlockingSubscriptions(ctx, repo, cur.Code); err != nil {
									return nil, err
								}
							}
							cur.StorageMode = mode
							changed = true
						}
					}
					if schemas.apply(cur, in.Schema) {
						changed = true
					}
					if !changed {
						// Unchanged: neither written nor counted as updated.
						continue
					}
					cur.UpdatedAt = time.Now().UTC()
					saves = append(saves, usecasepgx.SyncSaveItem[eventtype.EventType]{
						Aggregate: cur,
						Event: EventTypeUpdated{
							Metadata:    usecase.NewEventMetadata(ec, EventTypeUpdatedType, EventTypeSourceConst, subjectFor(cur.ID)),
							EventTypeID: cur.ID,
							Name:        cur.Name,
							Description: cur.Description,
						},
					})
					updated++
					continue
				}
				et, err := eventtype.New(in.Code, in.Name)
				if err != nil {
					// Name the offending code: sync aborts on the first bad row, and a
					// bare format message gives no clue which of N codes failed.
					return nil, usecase.Validation("INVALID_CODE",
						fmt.Sprintf("%s (offending code: %q)", err.Error(), in.Code))
				}
				et.Description = in.Description
				et.Source = eventtype.SourceAPI
				if in.StorageMode != nil && strings.TrimSpace(*in.StorageMode) != "" {
					mode, _ := eventtype.ParseStorageMode(strings.TrimSpace(*in.StorageMode))
					et.StorageMode = mode
				}
				if et.StorageMode == eventtype.StorageStream {
					if err := checkNoBlockingSubscriptions(ctx, repo, et.Code); err != nil {
						return nil, err
					}
				}
				schemas.apply(et, in.Schema)
				saves = append(saves, usecasepgx.SyncSaveItem[eventtype.EventType]{
					Aggregate: et,
					Event: EventTypeCreated{
						Metadata:    usecase.NewEventMetadata(ec, EventTypeCreatedType, EventTypeSourceConst, subjectFor(et.ID)),
						EventTypeID: et.ID,
						Code:        et.Code,
						Name:        et.Name,
						Description: et.Description,
						Application: et.Application,
						Subdomain:   et.Subdomain,
						Aggregate:   et.Aggregate,
						EventName:   et.EventName,
						ClientID:    ids.StringPtr(et.ClientID),
					},
				})
				created++
			}

			if cmd.RemoveUnlisted {
				for code, cur := range existingByCode {
					if _, present := incomingCodes[code]; present {
						continue
					}
					if cur.Source != eventtype.SourceAPI {
						continue // never touch UI/CODE-managed rows
					}
					deletes = append(deletes, usecasepgx.SyncDeleteItem[eventtype.EventType]{
						Aggregate: cur,
						Event: EventTypeDeleted{
							Metadata:    usecase.NewEventMetadata(ec, EventTypeDeletedType, EventTypeSourceConst, subjectFor(cur.ID)),
							EventTypeID: cur.ID,
							Code:        cur.Code,
						},
					})
					deleted++
				}
			}

			rollup := EventTypesSynced{
				Metadata: usecase.NewEventMetadata(ec, EventTypesSyncedType, EventTypeSourceConst,
					"platform.eventtypes."+cmd.ApplicationCode),
				ApplicationCode:  cmd.ApplicationCode,
				Created:          uint32(created),
				Updated:          uint32(updated),
				Deleted:          uint32(deleted),
				SyncedCodes:      syncedCodes,
				SchemasCreated:   schemas.created,
				SchemasUpdated:   schemas.updated,
				SchemasUnchanged: schemas.unchanged,
			}
			return usecaseop.Sync(repo, saves, deletes, rollup), nil
		},
	}
}

// syncSchemaVersion is the spec version a sync's schema is: the type's first
// version, as create mints it.
const syncSchemaVersion = "1.0"

// schemaTally applies a sync's schemas and counts what each did. It used to
// be missing altogether: a sync ignored every schema it was sent, and the
// sync-platform response reported a tally of zeros whatever it did.
type schemaTally struct {
	created, updated, unchanged uint32
}

// apply sets et's spec version 1.0 to schema: minted when absent (as create
// mints it), rewritten when its content differs, left alone when the same. A
// type sent without a schema is unchanged. Reports whether it changed et.
func (t *schemaTally) apply(et *eventtype.EventType, schema json.RawMessage) bool {
	if len(schema) == 0 || string(schema) == "null" {
		t.unchanged++
		return false
	}
	for i := range et.SpecVersions {
		sv := &et.SpecVersions[i]
		if sv.Version != syncSchemaVersion {
			continue
		}
		if sameJSON(sv.SchemaContent, schema) {
			t.unchanged++
			return false
		}
		sv.SchemaContent = schema
		sv.UpdatedAt = time.Now().UTC()
		t.updated++
		return true
	}
	et.SpecVersions = append(et.SpecVersions, eventtype.NewSpecVersion(et.ID, syncSchemaVersion, schema))
	t.created++
	return true
}

// sameText compares two optional texts by value (nil equals nil only).
func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// sameJSON compares two JSON documents by value: the stored copy comes back
// from JSONB with its keys reordered and its whitespace dropped, so a byte
// comparison would call every unchanged schema changed.
func sameJSON(a, b json.RawMessage) bool {
	var va, vb any
	if json.Unmarshal(a, &va) != nil || json.Unmarshal(b, &vb) != nil {
		return string(a) == string(b)
	}
	return reflect.DeepEqual(va, vb)
}
