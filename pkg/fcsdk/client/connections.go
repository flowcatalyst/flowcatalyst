package client

import (
	"context"
	"net/url"
)

// ─── Request DTOs ────────────────────────────────────────────────────

// CreateConnectionRequest — POST /api/connections.
type CreateConnectionRequest struct {
	Code             string `json:"code"`
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	ServiceAccountID string `json:"serviceAccountId"`
	ExternalID       string `json:"externalId,omitempty"`
	ClientID         string `json:"clientId,omitempty"`
	// ApplicationCode owns the connection to that application; empty
	// leaves it unowned.
	ApplicationCode string `json:"applicationCode,omitempty"`
}

// UpdateConnectionRequest — PUT /api/connections/{id}.
type UpdateConnectionRequest struct {
	// Name is required by the platform on every update.
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	ExternalID  *string `json:"externalId,omitempty"`
	// Status is ACTIVE, PAUSED or DISABLED.
	Status *string `json:"status,omitempty"`
	// ApplicationCode re-homes the connection to that application.
	ApplicationCode *string `json:"applicationCode,omitempty"`
}

// ─── Response DTOs ───────────────────────────────────────────────────

// ConnectionResponse is the platform's connection aggregate.
type ConnectionResponse struct {
	ID          string `json:"id"`
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ExternalID  string `json:"externalId,omitempty"`
	// Status is ACTIVE, PAUSED (jobs are held) or DISABLED (its
	// subscriptions make no jobs).
	Status           string `json:"status"`
	ServiceAccountID string `json:"serviceAccountId"`
	ClientID         string `json:"clientId,omitempty"`
	ClientIdentifier string `json:"clientIdentifier,omitempty"`
	// ApplicationCode is the owning application, empty for a shared connection.
	ApplicationCode string `json:"applicationCode,omitempty"`
	// Source is how the connection was created (e.g. UI or SDK).
	Source    string `json:"source"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

// ConnectionsListResponse — GET /api/connections.
type ConnectionsListResponse struct {
	Connections []ConnectionResponse `json:"connections"`
	Total       uint64               `json:"total,omitempty"`
}

// SyncConnectionItem — one connection in the per-app sync payload. A
// connection carries nothing environment-specific: the platform assigns the
// application's own service account, so one definition serves every
// environment. It exists so a subscription's ConnectionCode resolves.
type SyncConnectionItem struct {
	Code        string `json:"code"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	ExternalID  string `json:"externalId,omitempty"`
}

// SyncConnectionsRequest — body for the per-app sync endpoint. ClientID
// scopes the batch to one client: its id or its identifier slug (prefer the
// slug). Empty syncs global connections.
type SyncConnectionsRequest struct {
	ClientID    string               `json:"clientId,omitempty"`
	Connections []SyncConnectionItem `json:"connections"`
}

// ─── Resource ────────────────────────────────────────────────────────

// ConnectionsResource — /api/connections/*.
type ConnectionsResource struct {
	c *FlowCatalystClient
}

// Create — POST /api/connections. The platform answers 201 with the whole
// connection.
func (r *ConnectionsResource) Create(ctx context.Context, req *CreateConnectionRequest) (*ConnectionResponse, error) {
	var out ConnectionResponse
	if err := r.c.Post(ctx, "/api/connections", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get — GET /api/connections/{id}.
func (r *ConnectionsResource) Get(ctx context.Context, id string) (*ConnectionResponse, error) {
	var out ConnectionResponse
	if err := r.c.Get(ctx, "/api/connections/"+url.PathEscape(id), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// List — GET /api/connections?clientId=&status=. Empty strings are omitted.
func (r *ConnectionsResource) List(ctx context.Context, clientID, status string) (*ConnectionsListResponse, error) {
	q := NewQuery().
		String("clientId", clientID).
		String("status", status).
		Encode()
	var out ConnectionsListResponse
	if err := r.c.Get(ctx, "/api/connections"+q, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update — PUT /api/connections/{id}. The platform answers 204 No Content.
func (r *ConnectionsResource) Update(ctx context.Context, id string, req *UpdateConnectionRequest) error {
	return r.c.Put(ctx, "/api/connections/"+url.PathEscape(id), req, nil)
}

// Delete — DELETE /api/connections/{id}.
func (r *ConnectionsResource) Delete(ctx context.Context, id string) error {
	return r.c.Delete(ctx, "/api/connections/"+url.PathEscape(id), nil)
}

// Pause — POST /api/connections/{id}/pause. Holds the connection: jobs for
// its subscriptions are still made and wait, pending, until Activate.
// Returns the updated connection.
func (r *ConnectionsResource) Pause(ctx context.Context, id string) (*ConnectionResponse, error) {
	return r.transition(ctx, id, "pause")
}

// Activate — POST /api/connections/{id}/activate. Moves a PAUSED connection
// back to ACTIVE and releases its held jobs. The platform refuses a DISABLED
// connection with 409 CONNECTION_DISABLED (use Enable). Returns the updated
// connection.
func (r *ConnectionsResource) Activate(ctx context.Context, id string) (*ConnectionResponse, error) {
	return r.transition(ctx, id, "activate")
}

// Disable — POST /api/connections/{id}/disable. Turns the connection off:
// its subscriptions make no jobs until Enable, and a new dispatch job naming
// it is refused with 409 CONNECTION_DISABLED; jobs already pending stay held.
// Returns the updated connection.
func (r *ConnectionsResource) Disable(ctx context.Context, id string) (*ConnectionResponse, error) {
	return r.transition(ctx, id, "disable")
}

// Enable — POST /api/connections/{id}/enable. Moves a DISABLED connection
// back to ACTIVE. The platform refuses a PAUSED connection with 409
// CONNECTION_PAUSED (use Activate). Returns the updated connection.
func (r *ConnectionsResource) Enable(ctx context.Context, id string) (*ConnectionResponse, error) {
	return r.transition(ctx, id, "enable")
}

// transition posts one of the connection's status routes and decodes the
// connection the platform answers with.
func (r *ConnectionsResource) transition(ctx context.Context, id, action string) (*ConnectionResponse, error) {
	var out ConnectionResponse
	if err := r.c.Post(ctx, "/api/connections/"+url.PathEscape(id)+"/"+action, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Sync — POST /api/applications/{appCode}/connections/sync. Sync
// connections before the subscriptions that name them by ConnectionCode.
func (r *ConnectionsResource) Sync(ctx context.Context, appCode string, req *SyncConnectionsRequest, removeUnlisted bool) (*SyncResult, error) {
	var out SyncResult
	// Repeatable: the platform applies a sync as one idempotent batch
	// (internal/platform/sdksync), so a repeat leaves the same state.
	if err := r.c.PostRepeatable(ctx, syncPath(appCode, "connections", removeUnlisted), req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
