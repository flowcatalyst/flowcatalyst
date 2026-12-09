package client

import "context"

// SyncSearchableKeysRequest is the body for the searchable-keys sync.
type SyncSearchableKeysRequest struct {
	// Keys are the application's searchable keys: 1 to 100 characters each,
	// no leading or trailing space, at most 20 per application.
	Keys []string `json:"keys"`
}

// SearchableKeysResource is the accessor for the application's searchable
// keys. Construct via FlowCatalystClient.SearchableKeys.
type SearchableKeysResource struct {
	c *FlowCatalystClient
}

// SearchableKeys returns the searchable-keys resource accessor.
func (c *FlowCatalystClient) SearchableKeys() *SearchableKeysResource {
	return &SearchableKeysResource{c: c}
}

// Sync — POST /api/applications/{appCode}/searchable-keys/sync. The request's
// keys become the application's declared keys. With removeUnlisted=true the
// platform removes the keys an earlier sync created that are not listed; keys
// declared in the console are never removed. Updated is always 0.
func (r *SearchableKeysResource) Sync(ctx context.Context, appCode string, req *SyncSearchableKeysRequest, removeUnlisted bool) (*SyncResult, error) {
	var out SyncResult
	// Repeatable: the platform applies a sync as one idempotent batch.
	if err := r.c.PostRepeatable(ctx, syncPath(appCode, "searchable-keys", removeUnlisted), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
