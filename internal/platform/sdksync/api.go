// Package sdksync wires the SDK self-registration ("sync") routes, scoped
// under /api/applications/{appCode}. These are the declarative endpoints an
// application's SDK calls at boot to register its resources (event types,
// roles, subscriptions, dispatch pools, principals, processes, scheduled
// jobs, openapi spec) in one idempotent batch.
//
// Path, method,
// request body shape, and the shared SyncResultResponse
// {applicationCode, created, updated, deleted, syncedCodes} wire shape
// are pinned by the SDK contract.
//
// Each handler resolves {appCode} to an Application (404 when unknown),
// checks the resource's sync permission, then delegates to that resource's
// Sync<Resource> use case and maps its rollup event onto the response.
//
// Endpoints land incrementally; event-types is wired first (it reuses the
// existing, tested eventtype Sync use case). The remaining resources
// (roles, subscriptions, dispatch-pools, principals, processes,
// scheduled-jobs, openapi) follow the same shape.
package sdksync

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/appdocs"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/audit"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection"
	connectionops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/connection/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
	dispatchpoolops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype"
	eventtypeops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/meter"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/oauthresource"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/openapispecs"
	openapiops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/openapispecs/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	principalops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/process"
	processops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/process/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/pushgw"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	roleops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/role/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob"
	scheduledjobops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/scheduledjob/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription"
	subscriptionops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/subscription/operations"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

const tag = "sdk-sync"

// State bundles the deps shared by the SDK sync handlers.
type State struct {
	Apps          *application.Repository
	EventTypes    *eventtype.Repository
	Roles         *role.Repository
	Subscriptions *subscription.Repository
	Connections   *connection.Repository
	// Clients backs the connections sync's clientId resolution (id or
	// identifier, see resolveClientRef). Optional — nil passes the given
	// reference through unchanged (handler tests without a client repo).
	Clients       *client.Repository
	Processes     *process.Repository
	DispatchPools *dispatchpool.Repository
	Principals    *principal.Repository
	ScheduledJobs *scheduledjob.Repository
	Specs         *openapispecs.Repository
	// AppDocs backs docs/sync (application-pushed documentation). Optional —
	// nil disables the endpoint (fail closed).
	AppDocs *appdocs.Repository
	// Push backs push/sync and the push settings; Audit records both. Optional: nil disables the
	// push endpoints (fail closed) / skips the audit write.
	Push  *pushgw.ConfigRepo
	Audit *audit.Repository
	// Meters backs meters/sync (docs/metering-spec.md section 2). Optional: nil disables the
	// endpoint (fail closed).
	Meters *meter.Repository
	// MailTypes backs mail-types/sync (docs/mail-spec.md section 2.2). Optional: nil disables the
	// endpoint (fail closed).
	MailTypes *mailtype.Repository
	// SearchableKeys backs searchable-keys/sync. Optional: nil disables the endpoint (fail closed).
	SearchableKeys *searchkey.Repository
	// Resources backs resources/sync and the operator's list (docs/mcp-auth-spec.md section
	// 2). Optional: nil disables both (fail closed). IssuerOrigin is the canonical origin of the
	// platform's issuer, which no application may declare a resource on.
	Resources    *oauthresource.Repository
	IssuerOrigin string
	UoW          *usecasepgx.UnitOfWork
}

// SyncResultResponse is the shared result for the list-based sync
// endpoints (camelCase wire shape).
type SyncResultResponse struct {
	ApplicationCode string   `json:"applicationCode"`
	Created         uint32   `json:"created"`
	Updated         uint32   `json:"updated"`
	Deleted         uint32   `json:"deleted"`
	SyncedCodes     []string `json:"syncedCodes"`
	// PasswordHashIgnored (principal sync only): the emails whose passwordHash
	// was not applied because the user already existed (F13; Java's and
	// Rust's field). Omitted when empty, so every other sync is unchanged.
	PasswordHashIgnored []string `json:"passwordHashIgnored,omitempty" doc:"Principal sync only: emails whose passwordHash was ignored because the user already exists (omitted when none)"`
	// SkippedRoles (principal sync only): the role names that are not roles,
	// so were not assigned (F15). Omitted when empty, so every other sync is
	// unchanged.
	SkippedRoles []string `json:"skippedRoles,omitempty" doc:"Principal sync only: role names that are not roles and so were not assigned to anyone (lower-cased, each once, in payload order; omitted when none). The rest of the sync applied."`
}

// Register mounts the SDK sync endpoints on the supplied huma API,
// nested under /api/applications.
func Register(api huma.API, s *State) {
	g := apiroute.New(api, tag)
	apiroute.Post(g, "syncRoles", "/api/applications/{appCode}/roles/sync", "Sync an application's roles (SDK self-registration)", http.StatusOK, s.syncRoles)
	apiroute.Post(g, "syncEventTypes", "/api/applications/{appCode}/event-types/sync", "Sync an application's event types (SDK self-registration)", http.StatusOK, s.syncEventTypes)
	apiroute.Post(g, "syncSubscriptions", "/api/applications/{appCode}/subscriptions/sync", "Sync an application's subscriptions (SDK self-registration)", http.StatusOK, s.syncSubscriptions)
	apiroute.Post(g, "syncConnections", "/api/applications/{appCode}/connections/sync", "Sync an application's connections (SDK self-registration)", http.StatusOK, s.syncConnections)
	apiroute.Post(g, "syncDispatchPools", "/api/applications/{appCode}/dispatch-pools/sync", "Sync dispatch pools (SDK self-registration)", http.StatusOK, s.syncDispatchPools)
	apiroute.Post(g, "syncPrincipals", "/api/applications/{appCode}/principals/sync", "Sync an application's principals (SDK self-registration)", http.StatusOK, s.syncPrincipals)
	apiroute.Post(g, "syncAppDocs", "/api/applications/{appCode}/docs/sync", "Sync an application's documentation pages (SDK self-registration; declarative full replace)", http.StatusOK, s.syncAppDocs)
	apiroute.Post(g, "syncMeters", "/api/applications/{appCode}/meters/sync", "Sync an application's meters (SDK self-registration; the payload is the set: an unlisted meter is retired, never deleted)", http.StatusOK, s.syncMeters)
	apiroute.Post(g, "syncMailTypes", "/api/applications/{appCode}/mail-types/sync", "Sync an application's mail types (SDK self-registration; an unlisted type is kept; the operator's repeat window and essential mark are never changed)", http.StatusOK, s.syncMailTypes)
	apiroute.Post(g, "syncSearchableKeys", "/api/applications/{appCode}/searchable-keys/sync", "Sync an application's searchable keys (SDK self-registration; with removeUnlisted the keys a sync created are removed when unlisted, keys declared in the console never)", http.StatusOK, s.syncSearchableKeys)
	apiroute.Post(g, "syncResources", "/api/applications/{appCode}/resources/sync", "Sync an application's protected resources, such as its MCP endpoint (SDK self-registration; the payload is the set: an unlisted resource is deleted)", http.StatusOK, s.syncResources)
	rg := apiroute.New(api, "oauth-clients")
	apiroute.Get(rg, "listOAuthResources", "/api/oauth/resources", "List the protected resources applications declared (anchor-only)", s.listResources)
	apiroute.Post(g, "syncPush", "/api/applications/{appCode}/push/sync", "Sync an application's push gateway rules and ticket keys (SDK self-registration; declarative full replace)", http.StatusOK, s.syncPush)
	// the operator's controls (limits and pause) are a console area of their own
	pg := apiroute.New(api, "push-gateway")
	apiroute.Get(pg, "getPushSettings", "/api/applications/{appCode}/push/settings", "Read an application's push gateway limits and pause (anchor-only)", s.getPushSettings)
	apiroute.Put(pg, "putPushSettings", "/api/applications/{appCode}/push/settings", "Set an application's push gateway limits and pause (anchor-only, audited)", http.StatusOK, s.putPushSettings)
	apiroute.Post(g, "syncProcesses", "/api/applications/{appCode}/processes/sync", "Sync an application's processes (SDK self-registration)", http.StatusOK, s.syncProcesses)
	// SDK compatibility alias: the Laravel SDK's processes()->sync() posts to
	// /api/processes/sync with applicationCode in the body (unlike every other
	// resource, which is URL-scoped). Serve that path too so the SDK works.
	apiroute.Post(g, "syncProcessesByBody", "/api/processes/sync", "Sync processes (SDK alias; applicationCode in the body)", http.StatusOK, s.syncProcessesByBody)
	apiroute.Post(g, "syncScheduledJobs", "/api/applications/{appCode}/scheduled-jobs/sync", "Sync scheduled jobs (SDK self-registration)", http.StatusOK, s.syncScheduledJobs)
	apiroute.Post(g, "syncOpenapi", "/api/applications/{appCode}/openapi/sync", "Sync an application's OpenAPI document (SDK self-registration)", http.StatusOK, s.syncOpenapi)
}

// resolveApp loads the application by code, returning a 404 when unknown —
// the 404-on-unknown-application contract.
func (s *State) resolveApp(ctx context.Context, code string) (*application.Application, error) {
	app, err := s.Apps.FindByCode(ctx, code)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_code failed", err)
	}
	if app == nil {
		return nil, httperror.NotFound("Application", code)
	}
	return app, nil
}

// requireAppAccess enforces that the caller may manage this application's
// definitions. Authority is the principal's application scope: a caller with
// all-applications access may sync any application; an application-scoped caller
// (e.g. an application service account) may sync only the applications in its
// binding — even at anchor tier. Without this, any service account holding a
// sync permission could sync — and, with removeUnlisted, PRUNE — another
// application's roles/definitions. The per-app SDK syncs all funnel through here
// so removeUnlisted can only ever remove rows for an application the caller
// actually has access to. Platform CODE roles (no application binding) are
// additionally protected by the source check in the role sync use case.
func (s *State) requireAppAccess(ac *auth.AuthContext, app *application.Application) error {
	if ac.CanAccessApplication(string(app.ID)) {
		return nil
	}
	return httperror.Forbidden("Not authorised for application '" + app.Code + "'")
}

// ── Event types ─────────────────────────────────────────────────────────

type syncEventTypeInputRequest struct {
	Code        string  `json:"code" doc:"Full code (application:subdomain:aggregate:event)"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	StorageMode *string `json:"storageMode,omitempty" doc:"Storage mode: DURABLE (default) or STREAM"`
}

type syncEventTypesRequest struct {
	EventTypes []syncEventTypeInputRequest `json:"eventTypes"`
}

type syncEventTypesInput struct {
	AppCode        string `path:"appCode" doc:"Application code"`
	RemoveUnlisted bool   `query:"removeUnlisted" doc:"Remove API-sourced event types not in the list"`
	Body           syncEventTypesRequest
}

type syncResultOutput struct {
	Body SyncResultResponse
}

func (s *State) syncEventTypes(ctx context.Context, in *syncEventTypesInput) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncEventTypes(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	if err := s.requireAppAccess(ac, app); err != nil {
		return nil, err
	}

	inputs := make([]eventtypeops.SyncEventTypeInput, 0, len(in.Body.EventTypes))
	for _, et := range in.Body.EventTypes {
		inputs = append(inputs, eventtypeops.SyncEventTypeInput{
			Code:        et.Code,
			Name:        et.Name,
			Description: et.Description,
			StorageMode: et.StorageMode,
		})
	}

	cmd := eventtypeops.SyncEventTypesCommand{
		ApplicationCode: app.Code,
		EventTypes:      inputs,
		RemoveUnlisted:  in.RemoveUnlisted,
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	ev, err := usecaseop.Run(ctx, s.UoW, eventtypeops.SyncEventTypes(s.EventTypes), cmd, ec)
	if err != nil {
		return nil, err
	}
	return &syncResultOutput{Body: SyncResultResponse{
		ApplicationCode: ev.ApplicationCode,
		Created:         ev.Created,
		Updated:         ev.Updated,
		Deleted:         ev.Deleted,
		SyncedCodes:     ev.SyncedCodes,
	}}, nil
}

// ── Roles ─────────────────────────────────────────────────────────────────

type syncRoleInputRequest struct {
	Name          string   `json:"name"`
	DisplayName   *string  `json:"displayName,omitempty"`
	Description   *string  `json:"description,omitempty"`
	Permissions   []string `json:"permissions,omitempty"`
	ClientManaged bool     `json:"clientManaged,omitempty"`
}

type syncRolesRequest struct {
	Roles []syncRoleInputRequest `json:"roles"`
}

type syncRolesInput struct {
	AppCode        string `path:"appCode" doc:"Application code"`
	RemoveUnlisted bool   `query:"removeUnlisted" doc:"Remove SDK roles not in the list"`
	Body           syncRolesRequest
}

func (s *State) syncRoles(ctx context.Context, in *syncRolesInput) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncRoles(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}

	inputs := make([]roleops.SyncRoleInput, 0, len(in.Body.Roles))
	for _, r := range in.Body.Roles {
		inputs = append(inputs, roleops.SyncRoleInput{
			Name:          r.Name,
			DisplayName:   r.DisplayName,
			Description:   r.Description,
			Permissions:   r.Permissions,
			ClientManaged: r.ClientManaged,
		})
	}

	cmd := roleops.SyncRolesCommand{
		ApplicationCode: app.Code,
		ApplicationID:   string(app.ID),
		Roles:           inputs,
		RemoveUnlisted:  in.RemoveUnlisted,
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	ev, err := usecaseop.Run(ctx, s.UoW, roleops.SyncRoles(s.Roles), cmd, ec)
	if err != nil {
		return nil, err
	}
	return &syncResultOutput{Body: SyncResultResponse{
		ApplicationCode: ev.ApplicationCode,
		Created:         ev.Created,
		Updated:         ev.Updated,
		Deleted:         ev.Removed,
		SyncedCodes:     ev.SyncedCodes,
	}}, nil
}

// ── Subscriptions ─────────────────────────────────────────────────────────

type syncSubscriptionEventTypeRequest struct {
	EventTypeCode string `json:"eventTypeCode"`
	// Filter is refused unless blank (see subscription.EventTypeBinding):
	// binding filters were never defined or applied.
	Filter *string `json:"filter,omitempty" doc:"Not supported. Must be absent or empty; a non-empty filter is refused with 400 FILTER_NOT_SUPPORTED (filters were never applied: a binding receives every event of its type)."`
}

type syncSubscriptionInputRequest struct {
	Code           string  `json:"code"`
	Name           string  `json:"name"`
	Description    *string `json:"description,omitempty"`
	Target         string  `json:"target"`
	ConnectionID   *string `json:"connectionId,omitempty"`
	ConnectionCode *string `json:"connectionCode,omitempty" doc:"Connection code — stable across environments, unlike connectionId. By default resolves a connection owned by THIS application; set sharedConnection to resolve it among the shared (application-less) connections instead. Within either namespace, a client-scoped sync (clientId set) prefers its own client's connection, falling back to a global one; a client-less sync only resolves a global connection."`
	// SharedConnection resolves ConnectionCode among the shared
	// (application-less) connections instead of this application's own.
	// Requires connectionCode. There is no fallback between the two
	// namespaces (ruling 2026-09-21 #4) — see SyncSubscriptionInput in the
	// use case for why.
	SharedConnection bool                               `json:"sharedConnection,omitempty" doc:"Resolve connectionCode among the shared (application-less) connections instead of this application's own. Requires connectionCode."`
	EventTypes       []syncSubscriptionEventTypeRequest `json:"eventTypes"`
	DispatchPoolCode *string                            `json:"dispatchPoolCode,omitempty"`
	Mode             *string                            `json:"mode,omitempty"`
	MaxRetries       *int32                             `json:"maxRetries,omitempty"`
	TimeoutSeconds   *int32                             `json:"timeoutSeconds,omitempty"`
	DataOnly         bool                               `json:"dataOnly,omitempty"`
}

type syncSubscriptionsRequest struct {
	// ClientID names the tenant this batch of subscriptions belongs to —
	// either the client's id or its identifier slug, resolved the same way as
	// the connections sync (see resolveClientRef). Omitted/nil syncs the
	// application's global, client-less subscriptions — today's behaviour,
	// unchanged for callers that never send it.
	ClientID      *string                        `json:"clientId,omitempty"`
	Subscriptions []syncSubscriptionInputRequest `json:"subscriptions"`
}

type syncSubscriptionsInput struct {
	AppCode        string `path:"appCode" doc:"Application code"`
	RemoveUnlisted bool   `query:"removeUnlisted" doc:"Remove API/CODE subscriptions not in the list"`
	Body           syncSubscriptionsRequest
}

func (s *State) syncSubscriptions(ctx context.Context, in *syncSubscriptionsInput) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncSubscriptions(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}

	var clientID *string
	if in.Body.ClientID != nil && strings.TrimSpace(*in.Body.ClientID) != "" {
		resolved, rerr := s.resolveClientRef(ctx, strings.TrimSpace(*in.Body.ClientID))
		if rerr != nil {
			return nil, rerr
		}
		clientID = resolved
	}

	inputs := make([]subscriptionops.SyncSubscriptionInput, 0, len(in.Body.Subscriptions))
	for _, sub := range in.Body.Subscriptions {
		bindings := make([]subscriptionops.SyncEventTypeBindingInput, 0, len(sub.EventTypes))
		for _, et := range sub.EventTypes {
			bindings = append(bindings, subscriptionops.SyncEventTypeBindingInput{
				EventTypeCode: et.EventTypeCode,
				Filter:        et.Filter,
			})
		}
		inputs = append(inputs, subscriptionops.SyncSubscriptionInput{
			Code:             sub.Code,
			Name:             sub.Name,
			Description:      sub.Description,
			Target:           sub.Target,
			ConnectionID:     sub.ConnectionID,
			ConnectionCode:   sub.ConnectionCode,
			SharedConnection: sub.SharedConnection,
			EventTypes:       bindings,
			DispatchPoolCode: sub.DispatchPoolCode,
			Mode:             sub.Mode,
			MaxRetries:       sub.MaxRetries,
			TimeoutSeconds:   sub.TimeoutSeconds,
			DataOnly:         sub.DataOnly,
		})
	}

	cmd := subscriptionops.SyncSubscriptionsCommand{
		ApplicationID:   string(app.ID),
		ApplicationCode: app.Code,
		ClientID:        clientID,
		Subscriptions:   inputs,
		RemoveUnlisted:  in.RemoveUnlisted,
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	ev, err := usecaseop.Run(ctx, s.UoW, subscriptionops.SyncSubscriptions(s.Subscriptions, s.Connections, s.DispatchPools), cmd, ec)
	if err != nil {
		return nil, err
	}
	return &syncResultOutput{Body: SyncResultResponse{
		ApplicationCode: ev.ApplicationCode,
		Created:         ev.Created,
		Updated:         ev.Updated,
		Deleted:         ev.Deleted,
		SyncedCodes:     ev.SyncedCodes,
	}}, nil
}

// ── Connections ───────────────────────────────────────────────────────────

type syncConnectionInputRequest struct {
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	ExternalID  *string `json:"externalId,omitempty"`
}

type syncConnectionsRequest struct {
	// ClientID names the tenant this batch of connections belongs to —
	// either the client's id or its identifier slug, resolved the same way
	// as principal/api's user-scope requests (see resolveClientRef).
	// Omitted/nil syncs the application's shared, client-less connections —
	// still owned by this application, just tenant-less.
	ClientID    *string                      `json:"clientId,omitempty"`
	Connections []syncConnectionInputRequest `json:"connections"`
}

type syncConnectionsInput struct {
	AppCode        string `path:"appCode" doc:"Application code"`
	RemoveUnlisted bool   `query:"removeUnlisted" doc:"Remove API/CODE connections not in the list"`
	Body           syncConnectionsRequest
}

func (s *State) syncConnections(ctx context.Context, in *syncConnectionsInput) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncConnections(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}

	var clientID *string
	if in.Body.ClientID != nil && strings.TrimSpace(*in.Body.ClientID) != "" {
		resolved, rerr := s.resolveClientRef(ctx, strings.TrimSpace(*in.Body.ClientID))
		if rerr != nil {
			return nil, rerr
		}
		clientID = resolved
	}

	inputs := make([]connectionops.SyncConnectionEntry, 0, len(in.Body.Connections))
	for _, c := range in.Body.Connections {
		inputs = append(inputs, connectionops.SyncConnectionEntry{
			Code:        c.Code,
			Name:        c.Name,
			Description: c.Description,
			ExternalID:  c.ExternalID,
		})
	}

	cmd := connectionops.SyncConnectionsCommand{
		ApplicationID:   string(app.ID),
		ApplicationCode: app.Code,
		ClientID:        clientID,
		Connections:     inputs,
		RemoveUnlisted:  in.RemoveUnlisted,
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	ev, err := usecaseop.Run(ctx, s.UoW, connectionops.SyncConnections(s.Connections, s.Apps, s.Subscriptions), cmd, ec)
	if err != nil {
		return nil, err
	}
	return &syncResultOutput{Body: SyncResultResponse{
		ApplicationCode: ev.ApplicationCode,
		Created:         ev.Created,
		Updated:         ev.Updated,
		Deleted:         ev.Deleted,
		SyncedCodes:     ev.SyncedCodes,
	}}, nil
}

// resolveClientRef canonicalises a request's client reference — either the
// clt_ id or the client's identifier slug — to the client id. Unknown
// references fail closed (a typo'd identifier must not silently sync
// against the wrong tenant). Mirrors principal/api.State.resolveClientRef.
func (s *State) resolveClientRef(ctx context.Context, ref string) (*string, error) {
	if s.Clients == nil {
		return &ref, nil // handler tests without a client repo: pass through
	}
	c, err := s.Clients.FindByID(ctx, ref)
	if err != nil {
		return nil, usecase.Internal("REPO", "client lookup failed", err)
	}
	if c == nil {
		// Identifiers are lowercase-normalised at create time (CreateClient),
		// so match case-insensitively here.
		c, err = s.Clients.FindByIdentifier(ctx, strings.ToLower(ref))
		if err != nil {
			return nil, usecase.Internal("REPO", "client lookup failed", err)
		}
	}
	if c == nil {
		return nil, httperror.NotFound("Client", ref)
	}
	return ids.StringPtr(&c.ID), nil
}

// ── Principals ────────────────────────────────────────────────────────────

type syncPrincipalInputRequest struct {
	Email  string   `json:"email" doc:"User's email address (unique identifier for matching)"`
	Name   string   `json:"name"`
	Roles  []string `json:"roles,omitempty" doc:"Role names, the application's own (app:role, matched case-insensitively and not prefixed by the platform). A name that is not a role is not assigned and is reported in skippedRoles; another application's role refuses the sync (403 ROLE_APP_FORBIDDEN)."`
	Active *bool    `json:"active,omitempty" doc:"Whether the user is active (default true)"`
	// PasswordHash carries an already-hashed credential (e.g. an upstream
	// Laravel bcrypt/argon2i hash) so migrated users keep their existing
	// password. Stored verbatim — NOT re-hashed; the login flow verifies it
	// and transparently re-encodes it to the native scheme on first login.
	// Applied only to a user the sync creates; an existing user's hash is
	// never replaced (F13) and the response lists it in passwordHashIgnored.
	PasswordHash *string `json:"passwordHash,omitempty" doc:"Pre-hashed password (bcrypt/argon2i/argon2id), stored verbatim on a user the sync creates; migrated on first login. Never applied to an existing user (reported in passwordHashIgnored)."`
}

type syncPrincipalsRequest struct {
	Principals []syncPrincipalInputRequest `json:"principals"`
}

type syncPrincipalsInput struct {
	AppCode        string `path:"appCode" doc:"Application code"`
	RemoveUnlisted bool   `query:"removeUnlisted" doc:"Strip SDK_SYNC roles from unlisted principals"`
	Body           syncPrincipalsRequest
}

func (s *State) syncPrincipals(ctx context.Context, in *syncPrincipalsInput) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncPrincipals(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	if err := s.requireAppAccess(ac, app); err != nil {
		return nil, err
	}

	inputs := make([]principalops.SyncPrincipalInput, 0, len(in.Body.Principals))
	for _, p := range in.Body.Principals {
		active := true // serde default_active
		if p.Active != nil {
			active = *p.Active
		}
		inputs = append(inputs, principalops.SyncPrincipalInput{
			Email:        p.Email,
			Name:         p.Name,
			Roles:        p.Roles,
			Active:       active,
			PasswordHash: p.PasswordHash,
		})
	}

	cmd := principalops.SyncPrincipalsCommand{
		ApplicationCode: app.Code,
		ApplicationID:   string(app.ID),
		Principals:      inputs,
		RemoveUnlisted:  in.RemoveUnlisted,
	}
	// Read before the sync runs: the existing users whose hash it will not apply.
	ignored, err := principalops.PasswordHashesIgnored(ctx, s.Principals, inputs)
	if err != nil {
		return nil, err
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	ev, err := usecaseop.Run(ctx, s.UoW, principalops.SyncPrincipals(s.Principals, s.Roles, nil), cmd, ec)
	if err != nil {
		return nil, err
	}
	return &syncResultOutput{Body: SyncResultResponse{
		ApplicationCode:     ev.ApplicationCode,
		Created:             ev.Created,
		Updated:             ev.Updated,
		Deleted:             ev.Deactivated,
		SyncedCodes:         ev.SyncedEmails,
		PasswordHashIgnored: ignored,
		SkippedRoles:        ev.SkippedRoles,
	}}, nil
}

// ── Dispatch pools ────────────────────────────────────────────────────────

type syncDispatchPoolInputRequest struct {
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Description *string `json:"description,omitempty"`
	RateLimit   *int32  `json:"rateLimit,omitempty" doc:"Messages per minute; omit for concurrency-only"`
	// Concurrency defaults to 10 when omitted.
	Concurrency *int32 `json:"concurrency,omitempty"`
}

type syncDispatchPoolsRequest struct {
	Pools []syncDispatchPoolInputRequest `json:"pools"`
}

type syncDispatchPoolsInput struct {
	AppCode        string `path:"appCode" doc:"Application code"`
	RemoveUnlisted bool   `query:"removeUnlisted" doc:"Archive pools not in the list"`
	Body           syncDispatchPoolsRequest
}

func (s *State) syncDispatchPools(ctx context.Context, in *syncDispatchPoolsInput) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncDispatchPools(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	if err := s.requireAppAccess(ac, app); err != nil {
		return nil, err
	}

	inputs := make([]dispatchpoolops.SyncDispatchPoolInput, 0, len(in.Body.Pools))
	for _, p := range in.Body.Pools {
		concurrency := int32(10) // serde default_concurrency
		if p.Concurrency != nil {
			concurrency = *p.Concurrency
		}
		inputs = append(inputs, dispatchpoolops.SyncDispatchPoolInput{
			Code:        p.Code,
			Name:        p.Name,
			Description: p.Description,
			RateLimit:   p.RateLimit,
			Concurrency: concurrency,
		})
	}

	cmd := dispatchpoolops.SyncDispatchPoolsCommand{
		ApplicationID:   string(app.ID),
		ApplicationCode: app.Code,
		Pools:           inputs,
		RemoveUnlisted:  in.RemoveUnlisted,
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	ev, err := usecaseop.Run(ctx, s.UoW, dispatchpoolops.SyncDispatchPools(s.DispatchPools), cmd, ec)
	if err != nil {
		return nil, err
	}
	return &syncResultOutput{Body: SyncResultResponse{
		ApplicationCode: ev.ApplicationCode,
		Created:         ev.Created,
		Updated:         ev.Updated,
		Deleted:         ev.Deleted,
		SyncedCodes:     ev.SyncedCodes,
	}}, nil
}

// ── Processes ─────────────────────────────────────────────────────────────

type syncProcessInputRequest struct {
	Code        string   `json:"code" doc:"Full code (application:subdomain:process-name)"`
	Name        string   `json:"name"`
	Description *string  `json:"description,omitempty"`
	Body        string   `json:"body,omitempty" doc:"Diagram body (typically Mermaid source)"`
	DiagramType *string  `json:"diagramType,omitempty"`
	Tags        []string `json:"tags,omitempty"`
}

type syncProcessesRequest struct {
	Processes []syncProcessInputRequest `json:"processes"`
}

type syncProcessesInput struct {
	AppCode        string `path:"appCode" doc:"Application code"`
	RemoveUnlisted bool   `query:"removeUnlisted" doc:"Remove API/CODE processes not in the list"`
	Body           syncProcessesRequest
}

func (s *State) syncProcesses(ctx context.Context, in *syncProcessesInput) (*syncResultOutput, error) {
	return s.runProcessSync(ctx, in.AppCode, in.Body.Processes, in.RemoveUnlisted)
}

// syncProcessesByBodyRequest is the SDK-shaped body for POST /api/processes/sync:
// the application code travels in the body, not the URL.
type syncProcessesByBodyRequest struct {
	ApplicationCode string                    `json:"applicationCode" doc:"Application code (carried in the body for /api/processes/sync)"`
	Processes       []syncProcessInputRequest `json:"processes"`
}

type syncProcessesByBodyInput struct {
	RemoveUnlisted bool `query:"removeUnlisted" doc:"Remove API/CODE processes not in the list"`
	Body           syncProcessesByBodyRequest
}

// syncProcessesByBody serves POST /api/processes/sync — the path the Laravel
// SDK's processes()->sync() uses (it sends applicationCode in the body rather
// than the URL). Aliases the application-scoped handler 1:1 so the SDK works
// against Go unchanged. (Every other resource's sync() is URL-scoped; only
// processes is body-scoped on the SDK side.)
func (s *State) syncProcessesByBody(ctx context.Context, in *syncProcessesByBodyInput) (*syncResultOutput, error) {
	return s.runProcessSync(ctx, in.Body.ApplicationCode, in.Body.Processes, in.RemoveUnlisted)
}

// runProcessSync is the shared core for both the URL-scoped and body-scoped
// process-sync endpoints.
func (s *State) runProcessSync(ctx context.Context, appCode string, processes []syncProcessInputRequest, removeUnlisted bool) (*syncResultOutput, error) {
	ac := auth.FromContext(ctx)
	// Coarse permission + application resolution are the controller's job; the
	// per-application access check moved into the SyncProcesses use case
	// (Authorize against the resolved ApplicationID).
	if err := auth.CanSyncProcesses(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveApp(ctx, appCode)
	if err != nil {
		return nil, err
	}

	inputs := make([]processops.SyncProcessInput, 0, len(processes))
	for _, p := range processes {
		inputs = append(inputs, processops.SyncProcessInput{
			Code:        p.Code,
			Name:        p.Name,
			Description: p.Description,
			Body:        p.Body,
			DiagramType: p.DiagramType,
			Tags:        p.Tags,
		})
	}

	cmd := processops.SyncProcessesCommand{
		ApplicationID:   string(app.ID),
		ApplicationCode: app.Code,
		Processes:       inputs,
		RemoveUnlisted:  removeUnlisted,
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	ev, err := usecaseop.Run(ctx, s.UoW, processops.SyncProcesses(s.Processes), cmd, ec)
	if err != nil {
		return nil, err
	}
	return &syncResultOutput{Body: SyncResultResponse{
		ApplicationCode: ev.ApplicationCode,
		Created:         ev.Created,
		Updated:         ev.Updated,
		Deleted:         ev.Deleted,
		SyncedCodes:     ev.SyncedCodes,
	}}, nil
}

// ── Scheduled jobs ────────────────────────────────────────────────────────

// SyncScheduledJobsResultResponse is the scheduled-job sync result. Unlike
// the list-based resources it returns the affected job IDs (not counts) and
// uses archive (not delete) semantics.
type SyncScheduledJobsResultResponse struct {
	ApplicationCode string   `json:"applicationCode"`
	Created         []string `json:"created"`
	Updated         []string `json:"updated"`
	Archived        []string `json:"archived"`
}

type syncScheduledJobInputRequest struct {
	Code                string          `json:"code"`
	Name                string          `json:"name"`
	Description         *string         `json:"description,omitempty"`
	Crons               []string        `json:"crons"`
	Timezone            string          `json:"timezone,omitempty" doc:"IANA timezone (default UTC)"`
	Payload             json.RawMessage `json:"payload,omitempty"`
	Concurrent          bool            `json:"concurrent,omitempty"`
	TracksCompletion    bool            `json:"tracksCompletion,omitempty"`
	TimeoutSeconds      *int32          `json:"timeoutSeconds,omitempty"`
	DeliveryMaxAttempts *int32          `json:"deliveryMaxAttempts,omitempty" doc:"Default 3 when omitted"`
	TargetURL           *string         `json:"targetUrl,omitempty"`
}

type syncScheduledJobsRequest struct {
	// ClientID nil/omitted = platform-scoped jobs (anchor only).
	ClientID        *string                        `json:"clientId,omitempty"`
	Jobs            []syncScheduledJobInputRequest `json:"jobs"`
	ArchiveUnlisted bool                           `json:"archiveUnlisted,omitempty"`
}

type syncScheduledJobsInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
	Body    syncScheduledJobsRequest
}

type syncScheduledJobsOutput struct {
	Body SyncScheduledJobsResultResponse
}

func (s *State) syncScheduledJobs(ctx context.Context, in *syncScheduledJobsInput) (*syncScheduledJobsOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncScheduledJobs(ac); err != nil {
		return nil, err
	}
	// The caller must be able to manage the application in the path. The
	// client check (or anchor/super-admin for platform-scoped jobs) and the
	// application check are repeated in the SyncScheduledJobs use case's
	// Authorize phase, against cmd.ClientID and cmd.ApplicationID.
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	if err := s.requireAppAccess(ac, app); err != nil {
		return nil, err
	}

	jobs := make([]scheduledjobops.ScheduledJobSyncEntry, 0, len(in.Body.Jobs))
	for _, j := range in.Body.Jobs {
		tz := j.Timezone // serde default_tz
		if tz == "" {
			tz = "UTC"
		}
		maxAttempts := int32(3) // serde default_attempts
		if j.DeliveryMaxAttempts != nil {
			maxAttempts = *j.DeliveryMaxAttempts
		}
		jobs = append(jobs, scheduledjobops.ScheduledJobSyncEntry{
			Code:                j.Code,
			Name:                j.Name,
			Description:         j.Description,
			Crons:               j.Crons,
			Timezone:            tz,
			Payload:             j.Payload,
			Concurrent:          j.Concurrent,
			TracksCompletion:    j.TracksCompletion,
			TimeoutSeconds:      j.TimeoutSeconds,
			DeliveryMaxAttempts: maxAttempts,
			TargetURL:           j.TargetURL,
		})
	}

	cmd := scheduledjobops.SyncScheduledJobsCommand{
		ApplicationCode: app.Code,
		ApplicationID:   string(app.ID),
		ClientID:        in.Body.ClientID,
		Jobs:            jobs,
		ArchiveUnlisted: in.Body.ArchiveUnlisted,
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	ev, err := usecaseop.Run(ctx, s.UoW, scheduledjobops.SyncScheduledJobs(s.ScheduledJobs), cmd, ec)
	if err != nil {
		return nil, err
	}
	return &syncScheduledJobsOutput{Body: SyncScheduledJobsResultResponse{
		ApplicationCode: app.Code,
		Created:         defaultEmptySlice(ev.Created),
		Updated:         defaultEmptySlice(ev.Updated),
		Archived:        defaultEmptySlice(ev.Archived),
	}}, nil
}

// defaultEmptySlice returns a non-nil empty slice so the JSON arrays serialize
// as [] rather than null.
func defaultEmptySlice(xs []string) []string {
	if xs == nil {
		return []string{}
	}
	return xs
}

// ── OpenAPI document ──────────────────────────────────────────────────────

// SyncOpenApiSpecResponse is the openapi sync result. Unlike the list-based
// resources this is a single-document, versioned sync, so it has its own
// shape.
type SyncOpenApiSpecResponse struct {
	ApplicationCode      string  `json:"applicationCode"`
	SpecID               string  `json:"specId"`
	Version              string  `json:"version"`
	Status               string  `json:"status"`
	ArchivedPriorVersion *string `json:"archivedPriorVersion,omitempty"`
	HasBreaking          bool    `json:"hasBreaking"`
	Unchanged            bool    `json:"unchanged"`
}

type syncOpenapiRequest struct {
	Spec json.RawMessage `json:"spec" doc:"The OpenAPI document (OpenAPI 3.x or Swagger 2.x)"`
}

type syncOpenapiInput struct {
	AppCode string `path:"appCode" doc:"Application code"`
	Body    syncOpenapiRequest
}

type syncOpenapiOutput struct {
	Body SyncOpenApiSpecResponse
}

func (s *State) syncOpenapi(ctx context.Context, in *syncOpenapiInput) (*syncOpenapiOutput, error) {
	ac := auth.FromContext(ctx)
	if err := auth.CanSyncApplicationOpenAPI(ac); err != nil {
		return nil, err
	}
	app, err := s.resolveApp(ctx, in.AppCode)
	if err != nil {
		return nil, err
	}
	if err := s.requireAppAccess(ac, app); err != nil {
		return nil, err
	}

	cmd := openapiops.SyncOpenApiSpecCommand{
		ApplicationID:   string(app.ID),
		ApplicationCode: app.Code,
		Spec:            in.Body.Spec,
	}
	ec := usecase.NewExecutionContext(ac.PrincipalID)
	ev, err := usecaseop.Run(ctx, s.UoW, openapiops.SyncOpenApiSpec(s.Specs), cmd, ec)
	if err != nil {
		return nil, err
	}
	status := "CURRENT"
	if ev.Unchanged {
		status = "UNCHANGED"
	}
	return &syncOpenapiOutput{Body: SyncOpenApiSpecResponse{
		ApplicationCode:      ev.ApplicationCode,
		SpecID:               ev.SpecID,
		Version:              ev.Version,
		Status:               status,
		ArchivedPriorVersion: ev.ArchivedPriorVersion,
		HasBreaking:          ev.HasBreaking,
		Unchanged:            ev.Unchanged,
	}}, nil
}
