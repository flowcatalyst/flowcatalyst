package client

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
)

// ─── Request DTOs ────────────────────────────────────────────────────

// CreateApplicationRequest — POST /api/applications.
type CreateApplicationRequest struct {
	Code            string `json:"code"`
	Name            string `json:"name"`
	Description     string `json:"description,omitempty"`
	ApplicationType string `json:"type,omitempty"`
	DefaultBaseURL  string `json:"defaultBaseUrl,omitempty"`
	IconURL         string `json:"iconUrl,omitempty"`
	// Logo is inline logo markup (e.g. SVG); LogoMimeType names its media type.
	Logo         string `json:"logo,omitempty"`
	LogoMimeType string `json:"logoMimeType,omitempty"`
	Website      string `json:"website,omitempty"`
}

// UpdateApplicationRequest — PUT /api/applications/{id}.
type UpdateApplicationRequest struct {
	Name           *string `json:"name,omitempty"`
	Description    *string `json:"description,omitempty"`
	DefaultBaseURL *string `json:"defaultBaseUrl,omitempty"`
	IconURL        *string `json:"iconUrl,omitempty"`
	Logo           *string `json:"logo,omitempty"`
	LogoMimeType   *string `json:"logoMimeType,omitempty"`
	Website        *string `json:"website,omitempty"`
}

// LinkServiceAccountRequest — body for POST /api/applications/{id}/service-account.
// Both members are required; the platform checks they name the same account.
type LinkServiceAccountRequest struct {
	ServiceAccountID   string `json:"serviceAccountId"`
	ServiceAccountCode string `json:"serviceAccountCode"`
}

// ─── Response DTOs ───────────────────────────────────────────────────

// ApplicationResponse is the platform's application aggregate.
// ServiceAccountID is the id of the service account's SERVICE principal, not
// of the service account: read the account with GetServiceAccount(app.ID).
type ApplicationResponse struct {
	ID               string `json:"id"`
	Code             string `json:"code"`
	Name             string `json:"name"`
	Description      string `json:"description,omitempty"`
	ApplicationType  string `json:"type"`
	DefaultBaseURL   string `json:"defaultBaseUrl,omitempty"`
	IconURL          string `json:"iconUrl,omitempty"`
	Logo             string `json:"logo,omitempty"`
	LogoMimeType     string `json:"logoMimeType,omitempty"`
	Website          string `json:"website,omitempty"`
	ServiceAccountID string `json:"serviceAccountId,omitempty"`
	// HasLoginClient reports whether a login OAuth client is provisioned
	// for the application.
	HasLoginClient bool   `json:"hasLoginClient"`
	Active         bool   `json:"active"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

// ApplicationListResponse — GET /api/applications.
type ApplicationListResponse struct {
	Applications []ApplicationResponse `json:"applications"`
	Total        uint64                `json:"total,omitempty"`
}

// ServiceAccountCredentials is the service account created by
// ProvisionServiceAccount, with the OAuth client that authenticates it.
type ServiceAccountCredentials struct {
	Name        string                 `json:"name"`
	PrincipalID string                 `json:"principalId"`
	OAuthClient OAuthClientCredentials `json:"oauthClient"`
	// Webhook is the account's webhook credentials, present only in the
	// response that created them (nil from a platform that predates it).
	Webhook *ServiceAccountWebhookSecrets `json:"webhook,omitempty"`
}

// ServiceAccountWebhookSecrets is a service account's webhook credentials:
// the bearer token the platform sends on its deliveries to the application,
// and the HMAC-SHA256 signing secret it signs them with (the application's
// webhook.Validator verifies with it).
type ServiceAccountWebhookSecrets struct {
	AuthToken     string `json:"authToken"`
	SigningSecret string `json:"signingSecret"`
}

// OAuthClientCredentials identifies an OAuth client. ClientSecret is
// present only in the response that created it.
type OAuthClientCredentials struct {
	ID           string `json:"id"`
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret,omitempty"`
}

// ProvisionServiceAccountResponse — POST /api/applications/{id}/provision-service-account.
type ProvisionServiceAccountResponse struct {
	Message        string                    `json:"message"`
	ServiceAccount ServiceAccountCredentials `json:"serviceAccount"`
}

// ClientConfigResponse — one application-to-client configuration, as
// returned by GET /api/applications/{id}/clients.
type ClientConfigResponse struct {
	ID              string `json:"id"`
	ApplicationID   string `json:"applicationId"`
	ClientID        string `json:"clientId"`
	Enabled         bool   `json:"enabled"`
	BaseURLOverride string `json:"baseUrlOverride,omitempty"`
	// ConfigJSON is the free-form per-client configuration document.
	ConfigJSON json.RawMessage `json:"configJson,omitempty"`
	CreatedAt  string          `json:"createdAt"`
	UpdatedAt  string          `json:"updatedAt"`
}

// ClientConfigsResponse — GET /api/applications/{id}/clients, which wraps
// the entries in `items`.
type ClientConfigsResponse struct {
	ClientConfigs []ClientConfigResponse `json:"items"`
}

// ClientStateResponse is what the platform says about one client to one
// application (GET /api/applications/{appCode}/client-states/{clientId}): the
// client's identifier and status, whether the application is enabled for it,
// and a Revision that rises with every change to any of these. It holds no
// name, status reason or note.
type ClientStateResponse struct {
	ClientID   string `json:"clientId"`
	Identifier string `json:"identifier"`
	// Status is ACTIVE, SUSPENDED or INACTIVE.
	Status  string `json:"status"`
	Enabled bool   `json:"enabled"`
	// EntitledAt is when the entitlement row was created (RFC 3339).
	EntitledAt string `json:"entitledAt"`
	// Offboarding is the open offboarding of the client for the application;
	// nil when there is none, or once it is cancelled or reported.
	Offboarding *ClientStateOffboarding `json:"offboarding,omitempty"`
	// Revision rises with every change to this answer; 0 when it has not
	// changed since the platform began counting.
	Revision int64 `json:"revision"`
}

// ClientStateOffboarding is the open offboarding of a client for the
// application: an operator's decision that the application must have destroyed
// the client's data by OffboardDate.
type ClientStateOffboarding struct {
	// ID is the offboarding's id (cof_...), named by the claim and the report.
	ID string `json:"id"`
	// AnnouncedAt and OffboardDate are RFC 3339 instants.
	AnnouncedAt  string `json:"announcedAt"`
	OffboardDate string `json:"offboardDate"`
	// ClaimedAt is set once the application has claimed it.
	ClaimedAt *string `json:"claimedAt,omitempty"`
}

// ClaimClientOffboardingResponse is the claim's answer: Result is ACCEPTED
// (purge; ClaimedAt is the first claim's instant), CANCELLED (the operator
// cancelled it: do not purge) or UNKNOWN (no such offboarding of this
// application).
type ClaimClientOffboardingResponse struct {
	Result    string  `json:"result"`
	ClaimedAt *string `json:"claimedAt,omitempty"`
}

// ClaimClientOffboarding — POST
// /api/applications/{appCode}/client-offboardings/{offboardingId}/claim: the
// application's answer whether to purge. A second claim answers ACCEPTED with
// the first claimedAt. For the application's own service account (permission
// platform:application-service:client-offboarding:claim).
func (r *ApplicationsResource) ClaimClientOffboarding(ctx context.Context, appCode, offboardingID string) (*ClaimClientOffboardingResponse, error) {
	var out ClaimClientOffboardingResponse
	path := fmt.Sprintf("/api/applications/%s/client-offboardings/%s/claim", url.PathEscape(appCode), url.PathEscape(offboardingID))
	if err := r.c.Post(ctx, path, nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ReportClientOffboardingRequest is the report of a claimed offboarding:
// RFC 3339 instants only. KeyDestroyedAt is nil when the application held no
// data key for the client.
type ReportClientOffboardingRequest struct {
	PurgeStartedAt string  `json:"purgeStartedAt"`
	KeyDestroyedAt *string `json:"keyDestroyedAt,omitempty"`
	PurgedAt       string  `json:"purgedAt"`
	NoCopyAfter    string  `json:"noCopyAfter"`
}

// ReportClientOffboardingResponse is the report's answer.
type ReportClientOffboardingResponse struct {
	ReportedAt string `json:"reportedAt"`
}

// ReportClientOffboarding — POST
// /api/applications/{appCode}/client-offboardings/{offboardingId}/report:
// records the purge; the platform then removes the application's entitlement
// for the client and its per-client values, and the client-state read answers
// 404. A repeat answers the first reportedAt; before a claim it is a 409
// (OFFBOARDING_NOT_CLAIMED). Permission
// platform:application-service:client-offboarding:report.
func (r *ApplicationsResource) ReportClientOffboarding(ctx context.Context, appCode, offboardingID string, req ReportClientOffboardingRequest) (*ReportClientOffboardingResponse, error) {
	var out ReportClientOffboardingResponse
	path := fmt.Sprintf("/api/applications/%s/client-offboardings/%s/report", url.PathEscape(appCode), url.PathEscape(offboardingID))
	if err := r.c.Post(ctx, path, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ClientStatesResponse — GET /api/applications/{appCode}/client-states.
type ClientStatesResponse struct {
	Items []ClientStateResponse `json:"items"`
}

// CreatedResponse — returned by create endpoints that emit only an id.
type CreatedResponse struct {
	ID string `json:"id"`
}

// ─── Resource ────────────────────────────────────────────────────────

// ApplicationsResource — /api/applications/*.
type ApplicationsResource struct {
	c *FlowCatalystClient
}

// Create — POST /api/applications. Returns the new application's id.
func (r *ApplicationsResource) Create(ctx context.Context, req *CreateApplicationRequest) (*CreatedResponse, error) {
	var out CreatedResponse
	if err := r.c.Post(ctx, "/api/applications", req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// List — GET /api/applications?type=&active=. The platform returns every
// matching application in one response (there is no paging). Pass an empty
// appType and a nil active to list them all.
func (r *ApplicationsResource) List(ctx context.Context, appType string, active *bool) (*ApplicationListResponse, error) {
	q := NewQuery().String("type", appType).Bool("active", active).Encode()
	var out ApplicationListResponse
	if err := r.c.Get(ctx, "/api/applications"+q, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Get — GET /api/applications/{id}.
func (r *ApplicationsResource) Get(ctx context.Context, id string) (*ApplicationResponse, error) {
	var out ApplicationResponse
	if err := r.c.Get(ctx, "/api/applications/"+url.PathEscape(id), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetByCode — GET /api/applications/by-code/{code}.
func (r *ApplicationsResource) GetByCode(ctx context.Context, code string) (*ApplicationResponse, error) {
	var out ApplicationResponse
	if err := r.c.Get(ctx, "/api/applications/by-code/"+url.PathEscape(code), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Update — PUT /api/applications/{id}. The platform answers 204 No
// Content; call Get(id) for the updated record.
func (r *ApplicationsResource) Update(ctx context.Context, id string, req *UpdateApplicationRequest) error {
	return r.c.Put(ctx, "/api/applications/"+url.PathEscape(id), req, nil)
}

// Delete — DELETE /api/applications/{id}.
func (r *ApplicationsResource) Delete(ctx context.Context, id string) error {
	return r.c.Delete(ctx, "/api/applications/"+url.PathEscape(id), nil)
}

// Activate — POST /api/applications/{id}/activate.
func (r *ApplicationsResource) Activate(ctx context.Context, id string) (*ApplicationResponse, error) {
	var out ApplicationResponse
	if err := r.c.Post(ctx, "/api/applications/"+url.PathEscape(id)+"/activate", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// Deactivate — POST /api/applications/{id}/deactivate.
func (r *ApplicationsResource) Deactivate(ctx context.Context, id string) (*ApplicationResponse, error) {
	var out ApplicationResponse
	if err := r.c.Post(ctx, "/api/applications/"+url.PathEscape(id)+"/deactivate", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ProvisionServiceAccount — POST /api/applications/{id}/provision-service-account.
// The response carries the new client secret exactly once.
func (r *ApplicationsResource) ProvisionServiceAccount(ctx context.Context, id string) (*ProvisionServiceAccountResponse, error) {
	var out ProvisionServiceAccountResponse
	if err := r.c.Post(ctx, "/api/applications/"+url.PathEscape(id)+"/provision-service-account", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetServiceAccount — GET /api/applications/{id}/service-account. The
// application's service account (never a secret). The platform answers 404
// when the application is unknown or has no service account. It needs read
// access to the application and service-account:view.
//
// Use this rather than ServiceAccounts().Get(app.ServiceAccountID):
// ApplicationResponse.ServiceAccountID is the id of the account's service
// principal, not of the service account, so that lookup answers 404.
func (r *ApplicationsResource) GetServiceAccount(ctx context.Context, id string) (*ServiceAccountResponse, error) {
	var out ServiceAccountResponse
	if err := r.c.Get(ctx, "/api/applications/"+url.PathEscape(id)+"/service-account", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// LinkServiceAccount — POST /api/applications/{id}/service-account. Points
// the application at an existing service account (the platform answers 204).
// Read the application's account with GetServiceAccount.
func (r *ApplicationsResource) LinkServiceAccount(ctx context.Context, id string, req *LinkServiceAccountRequest) error {
	return r.c.Post(ctx, "/api/applications/"+url.PathEscape(id)+"/service-account", req, nil)
}

// ListRoles — GET /api/applications/by-id/{id}/roles. The platform
// answers `{ roles: [name, ...] }`; this returns the role names.
//
// The platform mounts the admin TSID lookup under /by-id so it doesn't
// collide with the SDK's /{appCode}/roles/sync route.
func (r *ApplicationsResource) ListRoles(ctx context.Context, id string) ([]string, error) {
	var out struct {
		Roles []string `json:"roles"`
	}
	if err := r.c.Get(ctx, "/api/applications/by-id/"+url.PathEscape(id)+"/roles", &out); err != nil {
		return nil, err
	}
	return out.Roles, nil
}

// ListClients — GET /api/applications/{id}/clients.
func (r *ApplicationsResource) ListClients(ctx context.Context, id string) (*ClientConfigsResponse, error) {
	var out ClientConfigsResponse
	if err := r.c.Get(ctx, "/api/applications/"+url.PathEscape(id)+"/clients", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetClientConfig — GET /api/applications/{id}/clients/{clientId}: the
// application's configuration for one client. The platform has no route
// that edits it; EnableForClient / DisableForClient flip it on and off.
func (r *ApplicationsResource) GetClientConfig(ctx context.Context, id, clientID string) (*ClientConfigResponse, error) {
	var out ClientConfigResponse
	if err := r.c.Get(ctx, fmt.Sprintf("/api/applications/%s/clients/%s", url.PathEscape(id), url.PathEscape(clientID)), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// ListClientStates — GET /api/applications/{appCode}/client-states: every
// client the application has an entitlement row for (enabled or not) and that
// still exists, ordered by client id. For the application's own service
// account (permission platform:application-service:client-state:view).
func (r *ApplicationsResource) ListClientStates(ctx context.Context, appCode string) (*ClientStatesResponse, error) {
	var out ClientStatesResponse
	if err := r.c.Get(ctx, "/api/applications/"+url.PathEscape(appCode)+"/client-states", &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// GetClientState — GET /api/applications/{appCode}/client-states/{clientId}:
// one client's state for the application. A client with no entitlement row for
// the application, or that no longer exists, is a 404 (APIError.IsNotFound).
func (r *ApplicationsResource) GetClientState(ctx context.Context, appCode, clientID string) (*ClientStateResponse, error) {
	var out ClientStateResponse
	if err := r.c.Get(ctx, fmt.Sprintf("/api/applications/%s/client-states/%s", url.PathEscape(appCode), url.PathEscape(clientID)), &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// EnableForClient — POST /api/applications/{id}/clients/{clientId}/enable
// (204 No Content).
func (r *ApplicationsResource) EnableForClient(ctx context.Context, id, clientID string) error {
	return r.c.Post(ctx, fmt.Sprintf("/api/applications/%s/clients/%s/enable", url.PathEscape(id), url.PathEscape(clientID)), nil, nil)
}

// DisableForClient — POST /api/applications/{id}/clients/{clientId}/disable
// (204 No Content).
func (r *ApplicationsResource) DisableForClient(ctx context.Context, id, clientID string) error {
	return r.c.Post(ctx, fmt.Sprintf("/api/applications/%s/clients/%s/disable", url.PathEscape(id), url.PathEscape(clientID)), nil, nil)
}
