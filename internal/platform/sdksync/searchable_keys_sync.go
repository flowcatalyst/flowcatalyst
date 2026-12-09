package sdksync

import (
	"context"

	searchkeyops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// Searchable keys sync: POST /api/applications/{appCode}/searchable-keys/sync. An application
// declares in code the event context keys (and job metadata keys) it wants findable by value. A
// listed key that is not yet declared is created with source API; a declared one is left as it
// is whatever its source; with removeUnlisted the keys of source API that are not listed are
// removed (a key declared in the console is never removed by a sync).

type syncSearchableKeysRequest struct {
	Keys []string `json:"keys" doc:"The searchable keys: each 1 to 100 characters with no leading or trailing space; at most 20 per application counting those declared in the console; a key listed twice is one key"`
}

type syncSearchableKeysInput struct {
	AppCode        string `path:"appCode" doc:"Application code"`
	RemoveUnlisted bool   `query:"removeUnlisted" doc:"Remove the keys this application's sync created (source API) that are not in the list; keys declared in the console are never removed"`
	Body           syncSearchableKeysRequest
}

// SyncSearchableKeysResponse is the result of a searchable-keys sync: the event-types sync's
// shape (updated is always 0, a key having nothing to update) plus how many listed keys were
// already declared.
type SyncSearchableKeysResponse struct {
	ApplicationCode string   `json:"applicationCode"`
	Created         uint32   `json:"created"`
	Updated         uint32   `json:"updated" doc:"Always 0: a key has nothing to update"`
	Deleted         uint32   `json:"deleted" doc:"Keys removed (removeUnlisted)"`
	Unchanged       uint32   `json:"unchanged" doc:"Listed keys that were already declared"`
	SyncedCodes     []string `json:"syncedCodes" doc:"The listed keys, each once, in payload order"`
}

type syncSearchableKeysOutput struct {
	Body SyncSearchableKeysResponse
}

func (s *State) syncSearchableKeys(ctx context.Context, in *syncSearchableKeysInput) (*syncSearchableKeysOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncEventTypes(ac); err != nil {
		return nil, err
	}
	if s.SearchableKeys == nil {
		return nil, usecase.Internal("SEARCHABLE_KEYS", "searchable-key sync is not wired", nil)
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	if err := s.requireAppAccess(ac, app); err != nil {
		return nil, err
	}
	cmd := searchkeyops.SyncSearchableKeysCommand{
		ApplicationCode: app.Code,
		Keys:            in.Body.Keys,
		RemoveUnlisted:  in.RemoveUnlisted,
	}
	ev, err := usecaseop.Run(ctx, s.UoW, searchkeyops.SyncSearchableKeys(s.SearchableKeys), cmd, auth.NewExecutionContext(ctx))
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(in.Body.Keys))
	seen := make(map[string]struct{}, len(in.Body.Keys))
	for _, k := range in.Body.Keys {
		if _, dup := seen[k]; !dup {
			seen[k] = struct{}{}
			codes = append(codes, k)
		}
	}
	return &syncSearchableKeysOutput{Body: SyncSearchableKeysResponse{
		ApplicationCode: ev.ApplicationCode,
		Created:         ev.Created,
		Deleted:         ev.Removed,
		Unchanged:       ev.Unchanged,
		SyncedCodes:     codes,
	}}, nil
}
