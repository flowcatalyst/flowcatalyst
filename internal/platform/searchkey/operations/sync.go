package operations

import (
	"context"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// SyncSearchableKeysCommand declares an application's searchable keys from
// its code. RemoveUnlisted removes the keys of source API that Keys does not
// list; keys declared in the console (source UI) are never removed by a sync.
type SyncSearchableKeysCommand struct {
	ApplicationCode string   `json:"applicationCode"`
	Keys            []string `json:"keys"`
	RemoveUnlisted  bool     `json:"removeUnlisted,omitempty"`
}

// SyncSearchableKeys makes the listed keys searchable: a key not yet declared
// is created with source API; a key already declared is left as it is,
// whatever its source (a key the console declared and the code also lists
// stays UI, so a later removeUnlisted sync cannot remove it). With
// RemoveUnlisted, API keys absent from the list are removed. A key listed twice
// is one key. The application ends with at most MaxKeysPerApplication keys of
// both sources, or the whole sync is refused (TOO_MANY_KEYS) and nothing is
// written. Emits a KeyDeclared or KeyRemoved per key touched and one
// SearchableKeysSynced rollup, atomically with the rows; the caches are
// notified once, in the same transaction, and only when a key changed.
//
// Authorization is the handler's (the event-type sync permission and
// requireAppAccess on the application of the path), as for the other
// application syncs; the console's declare and remove keep their own rule.
func SyncSearchableKeys(repo *searchkey.Repository) usecaseop.Operation[SyncSearchableKeysCommand, SearchableKeysSynced] {
	return usecaseop.Operation[SyncSearchableKeysCommand, SearchableKeysSynced]{
		Name: "SyncSearchableKeys",
		Validate: func(_ context.Context, cmd SyncSearchableKeysCommand) error {
			if strings.TrimSpace(cmd.ApplicationCode) == "" {
				return usecase.Validation("APPLICATION_CODE_REQUIRED", "Application code is required")
			}
			for _, k := range cmd.Keys {
				if err := validateTarget(cmd.ApplicationCode, k); err != nil {
					return err
				}
			}
			return nil
		},
		Authorize: usecaseop.Public[SyncSearchableKeysCommand],
		Execute: func(ctx context.Context, cmd SyncSearchableKeysCommand, ec usecase.ExecutionContext) (usecaseop.Plan[SearchableKeysSynced], error) {
			existing, err := repo.ListByApplication(ctx, cmd.ApplicationCode)
			if err != nil {
				return nil, usecase.Internal("REPO", "list searchable keys failed", err)
			}
			have := make(map[string]*searchkey.SearchableKey, len(existing))
			for i := range existing {
				have[existing[i].Key] = &existing[i]
			}
			listed := make(map[string]struct{}, len(cmd.Keys))
			by := ec.PrincipalID
			now := time.Now().UTC()
			var (
				saves     []usecasepgx.SyncSaveItem[searchkey.SearchableKey]
				deletes   []usecasepgx.SyncDeleteItem[searchkey.SearchableKey]
				unchanged uint32
			)
			for _, key := range cmd.Keys {
				if _, dup := listed[key]; dup {
					continue
				}
				listed[key] = struct{}{}
				if _, ok := have[key]; ok {
					unchanged++
					continue
				}
				k := &searchkey.SearchableKey{ApplicationCode: cmd.ApplicationCode, Key: key, CreatedAt: now, CreatedBy: &by, Source: searchkey.SourceAPI}
				saves = append(saves, usecasepgx.SyncSaveItem[searchkey.SearchableKey]{
					Aggregate: k,
					Event: KeyDeclared{
						Metadata:        usecase.NewEventMetadata(ec, KeyDeclaredType, Source, subjectFor(k.ApplicationCode, k.Key)),
						ApplicationCode: k.ApplicationCode,
						Key:             k.Key,
					},
				})
			}
			if cmd.RemoveUnlisted {
				for _, cur := range existing {
					if _, ok := listed[cur.Key]; ok || cur.Source != searchkey.SourceAPI {
						continue // listed, or declared in the console: a sync never removes it
					}
					k := cur
					deletes = append(deletes, usecasepgx.SyncDeleteItem[searchkey.SearchableKey]{
						Aggregate: &k,
						Event: KeyRemoved{
							Metadata:        usecase.NewEventMetadata(ec, KeyRemovedType, Source, subjectFor(k.ApplicationCode, k.Key)),
							ApplicationCode: k.ApplicationCode,
							Key:             k.Key,
						},
					})
				}
			}
			if len(existing)+len(saves)-len(deletes) > searchkey.MaxKeysPerApplication {
				return nil, searchkey.TooManyKeys()
			}
			rollup := SearchableKeysSynced{
				Metadata:        usecase.NewEventMetadata(ec, KeysSyncedType, Source, "platform.searchablekeys."+cmd.ApplicationCode),
				ApplicationCode: cmd.ApplicationCode,
				Created:         uint32(len(saves)),   //nolint:gosec // bounded by MaxKeysPerApplication
				Removed:         uint32(len(deletes)), //nolint:gosec // bounded by MaxKeysPerApplication
				Unchanged:       unchanged,
			}
			deleteKeys := make([]string, len(deletes))
			for i, d := range deletes {
				deleteKeys[i] = d.Aggregate.Key
			}
			return usecaseop.Sync(repo.ForSync(deleteKeys), saves, deletes, rollup), nil
		},
	}
}
