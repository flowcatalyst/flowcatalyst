// Package api wires admin HTTP routes for the auth subdomain via huma.
// Runtime routes (/oauth/token, /oauth/authorize, /.well-known/*, OIDC
// login/callback) remain registered by the provider package.
package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/danielgtaylor/huma/v2"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/credentialpublish"
	cpapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/credentialpublish/api"
	cpops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/credentialpublish/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/portalidentity"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/role"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	platformauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/jsontime"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// State bundles deps.
type State struct {
	Repo *auth.Repository
	// Roles resolves the platform role an IdP role mapping points at (F33).
	Roles *role.Repository
	// Applications resolves oauth_client_application_ids to {id, name}
	// display refs for OAuthClientResponse.Applications. Optional: nil
	// leaves Applications empty (clients can still use applicationIds).
	Applications *application.Repository
	// PortalApps resolves an OAuth client's portalAppId to its owning client
	// (which becomes portalClientId). Optional — nil rejects portalAppId.
	PortalApps *portalidentity.AppRepository
	UoW        *usecasepgx.UnitOfWork
	// Enc encrypts the auth-config OIDC client secret before it is persisted,
	// so a plaintext secret is never stored verbatim. May be nil when
	// FLOWCATALYST_APP_KEY is unset (saving a plaintext secret is then rejected).
	Enc *encryption.Service
	// CredentialPublish is the deployment's publishing setting (zero: not
	// offered); Publications reads the state. Without Publications the
	// credential-publication routes answer as if publishing were not configured.
	CredentialPublish credentialpublish.Config
	Publications      *credentialpublish.Repository
	// SigningAlgs are the optional signing algorithms this deployment has on
	// (FC_JWT_MLDSA_ENABLED); a client setting that names one that is off is refused.
	SigningAlgs auth.SigningAlgs
}

// encryptOIDCSecretRef encrypts a plaintext OIDC client secret inline before
// storage (see encryption.EncryptSecretRef), mapping errors to API envelopes.
func encryptOIDCSecretRef(enc *encryption.Service, ref *string) (*string, error) {
	// The API takes the secret's value (or an external reference), never a
	// stored ciphertext, which would be decrypted when the secret is used.
	if err := encryption.RefuseStoredCiphertext(ref); err != nil {
		return nil, err
	}
	out, err := encryption.EncryptSecretRef(enc, ref)
	switch {
	case errors.Is(err, encryption.ErrNotConfigured):
		return nil, usecase.Validation("ENCRYPTION_NOT_CONFIGURED",
			"cannot store OIDC client secret: FLOWCATALYST_APP_KEY is not configured")
	case errors.Is(err, encryption.ErrUnsupportedScheme):
		// The caller sent a secret-manager reference we cannot resolve —
		// their input, so 400 with the message naming the supported schemes,
		// not a 500 that reads as our fault.
		return nil, usecase.Validation("UNSUPPORTED_SECRET_SCHEME", err.Error())
	case err != nil:
		return nil, usecase.Internal("ENCRYPT", "encrypt OIDC client secret", err)
	}
	return out, nil
}

// fillApplicationRefs populates each response's Applications ({id,name})
// from its ApplicationIDs, resolving names via the application repo in a
// single deduped pass. Unresolved ids (e.g. a deleted application) fall
// back to the id as the name so the SPA still renders a chip. No-op when
// the application repo isn't wired.
func (s *State) fillApplicationRefs(ctx context.Context, resps ...*OAuthClientResponse) error {
	if s.Applications == nil {
		return nil
	}
	idSet := map[string]struct{}{}
	for _, r := range resps {
		for _, id := range r.ApplicationIDs {
			if id != "" {
				idSet[id] = struct{}{}
			}
		}
	}
	if len(idSet) == 0 {
		return nil
	}
	nameByID := make(map[string]string, len(idSet))
	for id := range idSet {
		app, err := s.Applications.FindByID(ctx, id)
		if err != nil {
			return usecase.Internal("REPO", "find_application failed", err)
		}
		if app != nil {
			nameByID[id] = app.Name
		}
	}
	for _, r := range resps {
		r.Applications = apicommon.MapSlice(r.ApplicationIDs, func(id *string) OAuthClientApplicationRef {
			name := nameByID[*id]
			if name == "" {
				name = *id
			}
			return OAuthClientApplicationRef{ID: *id, Name: name}
		})
	}
	return nil
}

const (
	tagOAuth          = "oauth-clients"
	tagAnchorDomains  = "anchor-domains"
	tagAuthConfigs    = "auth-configs"
	tagIdpRoleMapping = "idp-role-mappings"
)

// Register mounts the auth admin endpoints. Anchor-only.
func Register(api huma.API, s *State) {
	gClients := apiroute.New(api, tagOAuth)
	gDomains := apiroute.New(api, tagAnchorDomains)
	gConfigs := apiroute.New(api, tagAuthConfigs)
	gMappings := apiroute.New(api, tagIdpRoleMapping)

	// OAuth clients
	apiroute.Get(gClients, "listOAuthClients", "/api/oauth-clients", "List OAuth clients", s.listOAuthClients)
	apiroute.Post(gClients, "createOAuthClient", "/api/oauth-clients", "Create an OAuth client", http.StatusCreated, s.createOAuthClient)
	apiroute.Get(gClients, "getOAuthClient", "/api/oauth-clients/{id}", "Get an OAuth client by id", s.getOAuthClient)
	apiroute.Put(gClients, "updateOAuthClient", "/api/oauth-clients/{id}", "Update an OAuth client", http.StatusNoContent, s.updateOAuthClient)
	apiroute.Post(gClients, "activateOAuthClient", "/api/oauth-clients/{id}/activate", "Activate an OAuth client", http.StatusOK, s.activateOAuthClient)
	apiroute.Post(gClients, "deactivateOAuthClient", "/api/oauth-clients/{id}/deactivate", "Deactivate an OAuth client", http.StatusOK, s.deactivateOAuthClient)
	apiroute.Post(gClients, "rotateOAuthClientSecret", "/api/oauth-clients/{id}/rotate-secret", "Rotate an OAuth client's secret", http.StatusOK, s.rotateOAuthClientSecret)
	// SDK-compatibility aliases. The Laravel SDK client calls
	// /api/oauth-clients/{id}/regenerate-secret (same as rotate-secret) and
	// looks clients up by their client_id via /by-client-id/{clientId}.
	apiroute.Post(gClients, "regenerateOAuthClientSecret", "/api/oauth-clients/{id}/regenerate-secret", "Regenerate an OAuth client's secret (SDK alias of rotate-secret)", http.StatusOK, s.rotateOAuthClientSecret)
	apiroute.Post(gClients, "revokeOAuthClientPreviousSecret", "/api/oauth-clients/{id}/revoke-previous-secret", "End a secret-rotation overlap immediately", http.StatusOK, s.revokeOAuthClientPreviousSecret)
	apiroute.Get(gClients, "getOAuthClientByClientID", "/api/oauth-clients/by-client-id/{clientId}", "Get an OAuth client by its client_id (SDK lookup)", s.getOAuthClientByClientID)
	apiroute.Get(gClients, "getOAuthClientCredentialPublication", "/api/oauth-clients/{id}/credential-publication",
		"Read whether and where an OAuth client's credentials are published", s.getPublication)
	apiroute.Put(gClients, "enableOAuthClientCredentialPublication", "/api/oauth-clients/{id}/credential-publication",
		"Switch on publishing a confidential OAuth client's credentials to the configured store", http.StatusOK, s.enablePublication)
	apiroute.Delete(gClients, "disableOAuthClientCredentialPublication", "/api/oauth-clients/{id}/credential-publication",
		"Switch off publishing; the published parameters are deleted", http.StatusNoContent, s.disablePublication)
	apiroute.Post(gClients, "retryOAuthClientCredentialPublication", "/api/oauth-clients/{id}/credential-publication/retry",
		"Retry the waiting publishes now", http.StatusNoContent, s.retryPublication)
	apiroute.Delete(gClients, "deleteOAuthClient", "/api/oauth-clients/{id}", "Delete an OAuth client", http.StatusNoContent, s.deleteOAuthClient)

	// Anchor domains
	apiroute.Get(gDomains, "listAnchorDomains", "/api/anchor-domains", "List anchor domains", s.listAnchorDomains)
	apiroute.Post(gDomains, "createAnchorDomain", "/api/anchor-domains", "Create an anchor domain", http.StatusCreated, s.createAnchorDomain)
	apiroute.Put(gDomains, "updateAnchorDomain", "/api/anchor-domains/{id}", "Update an anchor domain", http.StatusNoContent, s.updateAnchorDomain)
	apiroute.Delete(gDomains, "deleteAnchorDomain", "/api/anchor-domains/{id}", "Delete an anchor domain", http.StatusNoContent, s.deleteAnchorDomain)

	// Auth configs
	apiroute.Get(gConfigs, "listAuthConfigs", "/api/auth-configs", "List client auth configs", s.listAuthConfigs)
	apiroute.Post(gConfigs, "createAuthConfig", "/api/auth-configs", "Create a client auth config", http.StatusCreated, s.createAuthConfig)
	apiroute.Put(gConfigs, "updateAuthConfig", "/api/auth-configs/{id}", "Update a client auth config", http.StatusNoContent, s.updateAuthConfig)
	apiroute.Delete(gConfigs, "deleteAuthConfig", "/api/auth-configs/{id}", "Delete a client auth config", http.StatusNoContent, s.deleteAuthConfig)

	// IDP role mappings
	apiroute.Get(gMappings, "listIdpRoleMappings", "/api/idp-role-mappings", "List IDP role mappings", s.listIdpRoleMappings)
	apiroute.Post(gMappings, "createIdpRoleMapping", "/api/idp-role-mappings", "Create an IDP role mapping", http.StatusCreated, s.createIdpRoleMapping)
	apiroute.Delete(gMappings, "deleteIdpRoleMapping", "/api/idp-role-mappings/{id}", "Delete an IDP role mapping", http.StatusNoContent, s.deleteIdpRoleMapping)
}

// ── shared helpers ────────────────────────────────────────────────────────

// authedWith is reach THEN authority: every route here is anchor-only, and
// each also needs the permission its family's roles grant. The check func is
// the family's own Can* helper, which applies both.
func authedWith(ctx context.Context, check func(*platformauth.AuthContext) error) (*platformauth.AuthContext, error) {
	ac := platformauth.FromContext(ctx)
	if err := check(ac); err != nil {
		return nil, err
	}
	return ac, nil
}

// ── OAuthClient ───────────────────────────────────────────────────────────

func (s *State) listOAuthClients(ctx context.Context, _ *apicommon.Empty) (*apicommon.Out[OAuthClientListResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanReadOAuthClients); err != nil {
		return nil, err
	}
	rows, err := s.Repo.OAuthClients.FindAll(ctx)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_all failed", err)
	}
	out := apicommon.MapSlice(rows, oauthClientFromEntity)
	ptrs := make([]*OAuthClientResponse, len(out))
	for i := range out {
		ptrs[i] = &out[i]
	}
	if err := s.fillApplicationRefs(ctx, ptrs...); err != nil {
		return nil, err
	}
	return &apicommon.Out[OAuthClientListResponse]{Body: OAuthClientListResponse{Clients: out}}, nil
}

func (s *State) getOAuthClient(ctx context.Context, in *apicommon.IDInput) (*apicommon.Out[OAuthClientResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanReadOAuthClients); err != nil {
		return nil, err
	}
	c, err := s.Repo.OAuthClients.FindByID(ctx, in.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if c == nil {
		return nil, httperror.NotFound("OAuthClient", in.ID)
	}
	resp := oauthClientFromEntity(c)
	if err := s.fillApplicationRefs(ctx, &resp); err != nil {
		return nil, err
	}
	return &apicommon.Out[OAuthClientResponse]{Body: resp}, nil
}

type clientIDPathInput struct {
	ClientID string `path:"clientId"`
}

// getOAuthClientByClientID backs GET /api/oauth-clients/by-client-id/{clientId}
// (SDK lookup by the OAuth client_id rather than the internal TSID).
func (s *State) getOAuthClientByClientID(ctx context.Context, in *clientIDPathInput) (*apicommon.Out[OAuthClientResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanReadOAuthClients); err != nil {
		return nil, err
	}
	c, err := s.Repo.OAuthClients.FindByClientID(ctx, in.ClientID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_client_id failed", err)
	}
	if c == nil {
		return nil, httperror.NotFound("OAuthClient", in.ClientID)
	}
	resp := oauthClientFromEntity(c)
	if err := s.fillApplicationRefs(ctx, &resp); err != nil {
		return nil, err
	}
	return &apicommon.Out[OAuthClientResponse]{Body: resp}, nil
}

func (s *State) createOAuthClient(ctx context.Context, in *apicommon.In[CreateOAuthClientRequest]) (*apicommon.Out[CreateOAuthClientResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanCreateOAuthClients); err != nil {
		return nil, err
	}
	if err := s.resolvePortalApp(ctx, in.Body.PortalAppID, &in.Body.PortalClientID); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	event, err := usecaseop.Run(ctx, s.UoW, operations.CreateOAuthClient(s.Repo.OAuthClients, s.CredentialPublish, s.SigningAlgs), in.Body.toCommand(), ec)
	if err != nil {
		return nil, err
	}
	// Re-fetch the persisted client so the SPA receives the full
	// OAuthClientResponse under `client` (oauth-clients.ts:56).
	c, err := s.Repo.OAuthClients.FindByID(ctx, event.OAuthClientID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if c == nil {
		return nil, usecase.Internal("REPO", "oauth client created but row not found", nil)
	}
	resp := CreateOAuthClientResponse{Client: oauthClientFromEntity(c)}
	if err := s.fillApplicationRefs(ctx, &resp.Client); err != nil {
		return nil, err
	}
	if plaintext, ok := operations.PopStashedSecret(event.OAuthClientID); ok {
		resp.ClientSecret = plaintext
	}
	return &apicommon.Out[CreateOAuthClientResponse]{Body: resp}, nil
}

type updateOAuthClientInput struct {
	ID   string `path:"id"`
	Body UpdateOAuthClientRequest
}

func (s *State) updateOAuthClient(ctx context.Context, in *updateOAuthClientInput) (*apicommon.Empty, error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateOAuthClients); err != nil {
		return nil, err
	}
	if err := s.resolvePortalApp(ctx, in.Body.PortalAppID, &in.Body.PortalClientID); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.UpdateOAuthClient(s.Repo.OAuthClients, s.SigningAlgs), in.Body.toCommand(in.ID), ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// activate/deactivate carry the {success, message?} body
// (SuccessResponse). The SPA reads `.message` (oauth-clients.ts:109-117), which
// is preserved. Returns 200 + body rather than 204 so apiFetch does not
// resolve to undefined.
func (s *State) activateOAuthClient(ctx context.Context, in *apicommon.IDInput) (*apicommon.Out[apicommon.SuccessResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateOAuthClients); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.ActivateOAuthClient(s.Repo.OAuthClients),
		operations.ActivateOAuthClientCommand{ID: in.ID}, ec); err != nil {
		return nil, err
	}
	return &apicommon.Out[apicommon.SuccessResponse]{Body: apicommon.SuccessResponse{Success: true, Message: "OAuth client activated"}}, nil
}

func (s *State) deactivateOAuthClient(ctx context.Context, in *apicommon.IDInput) (*apicommon.Out[apicommon.SuccessResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateOAuthClients); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.DeactivateOAuthClient(s.Repo.OAuthClients),
		operations.DeactivateOAuthClientCommand{ID: in.ID}, ec); err != nil {
		return nil, err
	}
	return &apicommon.Out[apicommon.SuccessResponse]{Body: apicommon.SuccessResponse{Success: true, Message: "OAuth client deactivated"}}, nil
}

// rotateOAuthClientSecretInput carries an optional body: the SPA and the SDK
// alias both POST body-less, which must keep working, so Body is a pointer
// (a value body would make huma reject those calls as "request body is
// required").
type rotateOAuthClientSecretInput struct {
	ID   string `path:"id"`
	Body *RotateOAuthClientSecretRequest
}

func (s *State) rotateOAuthClientSecret(ctx context.Context, in *rotateOAuthClientSecretInput) (*apicommon.Out[RotateOAuthClientSecretResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanRotateOAuthClientSecrets); err != nil {
		return nil, err
	}
	cmd := operations.RotateOAuthClientSecretCommand{ID: in.ID}
	if in.Body != nil {
		cmd.GraceSeconds = in.Body.GraceSeconds
	}
	ec := platformauth.NewExecutionContext(ctx)
	event, err := usecaseop.Run(ctx, s.UoW, operations.RotateOAuthClientSecret(s.Repo.OAuthClients), cmd, ec)
	if err != nil {
		return nil, err
	}
	// The SPA expects the public client_id string, not the internal id
	// (oauth-clients.ts:62-65). Re-fetch to obtain it.
	c, err := s.Repo.OAuthClients.FindByID(ctx, event.OAuthClientID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if c == nil {
		return nil, httperror.NotFound("OAuthClient", event.OAuthClientID)
	}
	resp := RotateOAuthClientSecretResponse{ClientID: c.ClientID}
	if plaintext, ok := operations.PopStashedSecret(event.OAuthClientID); ok {
		resp.ClientSecret = plaintext
	}
	if event.PreviousSecretExpiresAt != nil {
		t := jsontime.New(*event.PreviousSecretExpiresAt)
		resp.PreviousSecretExpiresAt = &t
	}
	return &apicommon.Out[RotateOAuthClientSecretResponse]{Body: resp}, nil
}

// revokeOAuthClientPreviousSecret ends a rotation overlap early — the
// superseded secret stops authenticating immediately rather than lapsing on
// its timer. Idempotent, so it is safe to call after the window has already
// closed.
func (s *State) revokeOAuthClientPreviousSecret(ctx context.Context, in *apicommon.IDInput) (*apicommon.Out[apicommon.SuccessResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanRotateOAuthClientSecrets); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.RevokeOAuthClientPreviousSecret(s.Repo.OAuthClients),
		operations.RevokeOAuthClientPreviousSecretCommand{ID: in.ID}, ec); err != nil {
		return nil, err
	}
	return &apicommon.Out[apicommon.SuccessResponse]{
		Body: apicommon.SuccessResponse{Success: true, Message: "Previous client secret revoked"},
	}, nil
}

func (s *State) deleteOAuthClient(ctx context.Context, in *apicommon.IDInput) (*apicommon.Empty, error) {
	if _, err := authedWith(ctx, platformauth.CanDeleteOAuthClients); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.DeleteOAuthClient(s.Repo.OAuthClients),
		operations.DeleteOAuthClientCommand{ID: in.ID}, ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── credential publishing ───────────────────────────────────────────────

func oauthPublicationOwner(id string) credentialpublish.Owner {
	return credentialpublish.Owner{Type: credentialpublish.OwnerOAuthClient, ID: id}
}

var errPublishingNotConfigured = func() error {
	return usecase.Validation(credentialpublish.CodeUnavailable, "credential publishing is not configured on this platform")
}

// getPublication: a client wired to a service account's principal reports that
// account, whose publication carries its credentials.
func (s *State) getPublication(ctx context.Context, in *apicommon.IDInput) (*apicommon.Out[cpapi.PublicationResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanReadOAuthClients); err != nil {
		return nil, err
	}
	c, err := s.Repo.OAuthClients.FindByID(ctx, in.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if c == nil {
		return nil, httperror.NotFound("OAuthClient", in.ID)
	}
	if s.Publications == nil {
		return &apicommon.Out[cpapi.PublicationResponse]{Body: cpapi.PublicationResponse{Items: []cpapi.ItemResponse{}}}, nil
	}
	linked, err := s.Publications.LinkedServiceAccount(ctx, in.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "linked service account lookup failed", err)
	}
	body, err := cpapi.Status(ctx, s.CredentialPublish, s.Publications, oauthPublicationOwner(in.ID), linked)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[cpapi.PublicationResponse]{Body: body}, nil
}

type enablePublicationInput struct {
	ID   string `path:"id"`
	Body *cpapi.EnableRequest
}

func (s *State) enablePublication(ctx context.Context, in *enablePublicationInput) (*apicommon.Out[cpapi.PublicationResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateOAuthClients); err != nil {
		return nil, err
	}
	if s.Publications == nil {
		return nil, errPublishingNotConfigured()
	}
	cmd := cpops.EnableCommand{OwnerType: credentialpublish.OwnerOAuthClient, OwnerID: in.ID}
	if in.Body != nil {
		cmd.BasePath = in.Body.BasePath
	}
	// The service account, principal and application repositories are for the
	// service account branch of the operation; a client uses none of them.
	if _, err := usecaseop.Run(ctx, s.UoW,
		cpops.EnableCredentialPublishing(s.CredentialPublish, nil, nil, s.Repo.OAuthClients, nil),
		cmd, platformauth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return s.getPublication(ctx, &apicommon.IDInput{ID: in.ID})
}

func (s *State) disablePublication(ctx context.Context, in *apicommon.IDInput) (*apicommon.Empty, error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateOAuthClients); err != nil {
		return nil, err
	}
	if s.Publications == nil {
		return nil, errPublishingNotConfigured()
	}
	if _, err := usecaseop.Run(ctx, s.UoW,
		cpops.DisableCredentialPublishing(nil, s.Repo.OAuthClients, s.Publications),
		cpops.DisableCommand{OwnerType: credentialpublish.OwnerOAuthClient, OwnerID: in.ID},
		platformauth.NewExecutionContext(ctx)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

func (s *State) retryPublication(ctx context.Context, in *apicommon.IDInput) (*apicommon.Empty, error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateOAuthClients); err != nil {
		return nil, err
	}
	if s.Publications == nil {
		return nil, errPublishingNotConfigured()
	}
	c, err := s.Repo.OAuthClients.FindByID(ctx, in.ID)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_by_id failed", err)
	}
	if c == nil {
		return nil, httperror.NotFound("OAuthClient", in.ID)
	}
	if err := cpops.RetryCredentialPublishing(ctx, s.Publications, oauthPublicationOwner(in.ID)); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── AnchorDomain ──────────────────────────────────────────────────────────

func (s *State) listAnchorDomains(ctx context.Context, _ *apicommon.Empty) (*apicommon.Out[AnchorDomainListResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanReadAnchorDomains); err != nil {
		return nil, err
	}
	rows, err := s.Repo.AnchorDomains.FindAll(ctx)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_all failed", err)
	}
	out := apicommon.MapSlice(rows, anchorDomainFromEntity)
	return &apicommon.Out[AnchorDomainListResponse]{Body: AnchorDomainListResponse{Items: out}}, nil
}

func (s *State) createAnchorDomain(ctx context.Context, in *apicommon.In[CreateAnchorDomainRequest]) (*apicommon.Out[apicommon.CreatedResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanCreateAnchorDomains); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	event, err := usecaseop.Run(ctx, s.UoW, operations.CreateAnchorDomain(s.Repo.AnchorDomains), in.Body.toCommand(), ec)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[apicommon.CreatedResponse]{Body: apicommon.CreatedResponse{ID: event.AnchorDomainID}}, nil
}

type updateAnchorDomainInput struct {
	ID   string `path:"id"`
	Body UpdateAnchorDomainRequest
}

func (s *State) updateAnchorDomain(ctx context.Context, in *updateAnchorDomainInput) (*apicommon.Empty, error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateAnchorDomains); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.UpdateAnchorDomain(s.Repo.AnchorDomains), in.Body.toCommand(in.ID), ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

func (s *State) deleteAnchorDomain(ctx context.Context, in *apicommon.IDInput) (*apicommon.Empty, error) {
	if _, err := authedWith(ctx, platformauth.CanDeleteAnchorDomains); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.DeleteAnchorDomain(s.Repo.AnchorDomains),
		operations.DeleteAnchorDomainCommand{ID: in.ID}, ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── AuthConfig ────────────────────────────────────────────────────────────

func (s *State) listAuthConfigs(ctx context.Context, _ *apicommon.Empty) (*apicommon.Out[AuthConfigListResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanReadAuthConfigs); err != nil {
		return nil, err
	}
	rows, err := s.Repo.ClientAuthConfigs.FindAll(ctx)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_all failed", err)
	}
	out := apicommon.MapSlice(rows, authConfigFromEntity)
	return &apicommon.Out[AuthConfigListResponse]{Body: AuthConfigListResponse{Items: out}}, nil
}

func (s *State) createAuthConfig(ctx context.Context, in *apicommon.In[CreateAuthConfigRequest]) (*apicommon.Out[apicommon.CreatedResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanCreateAuthConfigs); err != nil {
		return nil, err
	}
	secretRef, err := encryptOIDCSecretRef(s.Enc, in.Body.OIDCClientSecretRef)
	if err != nil {
		return nil, err
	}
	in.Body.OIDCClientSecretRef = secretRef
	ec := platformauth.NewExecutionContext(ctx)
	event, err := usecaseop.Run(ctx, s.UoW, operations.CreateAuthConfig(s.Repo.ClientAuthConfigs), in.Body.toCommand(), ec)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[apicommon.CreatedResponse]{Body: apicommon.CreatedResponse{ID: event.AuthConfigID}}, nil
}

type updateAuthConfigInput struct {
	ID   string `path:"id"`
	Body UpdateAuthConfigRequest
}

func (s *State) updateAuthConfig(ctx context.Context, in *updateAuthConfigInput) (*apicommon.Empty, error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateAuthConfigs); err != nil {
		return nil, err
	}
	secretRef, err := encryptOIDCSecretRef(s.Enc, in.Body.OIDCClientSecretRef)
	if err != nil {
		return nil, err
	}
	in.Body.OIDCClientSecretRef = secretRef
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.UpdateAuthConfig(s.Repo.ClientAuthConfigs), in.Body.toCommand(in.ID), ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

func (s *State) deleteAuthConfig(ctx context.Context, in *apicommon.IDInput) (*apicommon.Empty, error) {
	if _, err := authedWith(ctx, platformauth.CanDeleteAuthConfigs); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.DeleteAuthConfig(s.Repo.ClientAuthConfigs),
		operations.DeleteAuthConfigCommand{ID: in.ID}, ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// ── IdpRoleMapping ────────────────────────────────────────────────────────

func (s *State) listIdpRoleMappings(ctx context.Context, _ *apicommon.Empty) (*apicommon.Out[IdpRoleMappingListResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanReadIdentityProviders); err != nil {
		return nil, err
	}
	rows, err := s.Repo.IdpRoleMappings.FindAll(ctx)
	if err != nil {
		return nil, usecase.Internal("REPO", "find_all failed", err)
	}
	out := apicommon.MapSlice(rows, idpRoleMappingFromEntity)
	return &apicommon.Out[IdpRoleMappingListResponse]{Body: IdpRoleMappingListResponse{Items: out}}, nil
}

func (s *State) createIdpRoleMapping(ctx context.Context, in *apicommon.In[CreateIdpRoleMappingRequest]) (*apicommon.Out[apicommon.CreatedResponse], error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateIdentityProviders); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	event, err := usecaseop.Run(ctx, s.UoW, operations.CreateIdpRoleMapping(s.Repo.IdpRoleMappings, s.Roles), in.Body.toCommand(), ec)
	if err != nil {
		return nil, err
	}
	return &apicommon.Out[apicommon.CreatedResponse]{Body: apicommon.CreatedResponse{ID: event.MappingID}}, nil
}

func (s *State) deleteIdpRoleMapping(ctx context.Context, in *apicommon.IDInput) (*apicommon.Empty, error) {
	if _, err := authedWith(ctx, platformauth.CanUpdateIdentityProviders); err != nil {
		return nil, err
	}
	ec := platformauth.NewExecutionContext(ctx)
	if _, err := usecaseop.Run(ctx, s.UoW, operations.DeleteIdpRoleMapping(s.Repo.IdpRoleMappings),
		operations.DeleteIdpRoleMappingCommand{ID: in.ID}, ec); err != nil {
		return nil, err
	}
	return &apicommon.Empty{}, nil
}

// resolvePortalApp makes a linked portal app authoritative for the portal
// owner (see ResolvePortalApp).
func (s *State) resolvePortalApp(ctx context.Context, appID *string, portalClientID **string) error {
	return ResolvePortalApp(ctx, s.PortalApps, appID, portalClientID)
}

// ResolvePortalApp makes a linked portal app authoritative for the portal
// owner: portalAppId (when non-empty) must name an existing app, and
// portalClientId becomes that app's client — a conflicting explicit
// portalClientId is refused rather than silently overridden. The create and
// update handlers and the server-rendered UI share it.
func ResolvePortalApp(ctx context.Context, apps *portalidentity.AppRepository, appID *string, portalClientID **string) error {
	if appID == nil || strings.TrimSpace(*appID) == "" {
		return nil
	}
	if apps == nil {
		return usecase.Internal("PORTAL_APPS", "portal app repo not wired", nil)
	}
	app, err := apps.FindByID(ctx, strings.TrimSpace(*appID))
	if err != nil {
		return usecase.Internal("REPO", "find_portal_app failed", err)
	}
	if app == nil {
		return httperror.NotFound("PortalApp", *appID)
	}
	if pc := *portalClientID; pc != nil && strings.TrimSpace(*pc) != "" && strings.TrimSpace(*pc) != app.ClientID {
		return usecase.Validation("PORTAL_APP_CLIENT_MISMATCH",
			"portalAppId belongs to a different client than portalClientId")
	}
	owner := app.ClientID
	*portalClientID = &owner
	return nil
}
