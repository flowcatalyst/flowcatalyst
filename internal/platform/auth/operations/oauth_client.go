package operations

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/credentialpublish"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecaseop"
)

// ── Create ────────────────────────────────────────────────────────────────

type CreateOAuthClientCommand struct {
	ClientID                 string   `json:"clientId"`
	ClientName               string   `json:"clientName"`
	ClientType               string   `json:"clientType"`
	RedirectURIs             []string `json:"redirectUris,omitempty"`
	PostLogoutRedirectURIs   []string `json:"postLogoutRedirectUris,omitempty"`
	GrantTypes               []string `json:"grantTypes,omitempty"`
	Scopes                   []string `json:"scopes,omitempty"`
	AllowedOrigins           []string `json:"allowedOrigins,omitempty"`
	ApplicationIDs           []string `json:"applicationIds,omitempty"`
	PrincipalID              *string  `json:"principalId,omitempty"`
	PKCERequired             *bool    `json:"pkceRequired,omitempty"`
	PortalClientID           *string  `json:"portalClientId,omitempty"`
	PortalAppID              *string  `json:"portalAppId,omitempty"`
	APIAccess                *bool    `json:"apiAccess,omitempty"`
	IDTokenSignedResponseAlg *string  `json:"idTokenSignedResponseAlg,omitempty"`
	// AccessTokenSignedResponseAlg: RS256 or ML-DSA-65; "" = the platform default.
	AccessTokenSignedResponseAlg *string `json:"accessTokenSignedResponseAlg,omitempty"`
	// PublishCredentials copies a CONFIDENTIAL client's id and secret to the
	// configured store (docs/credential-publishing.md). nil takes the
	// deployment's default, which a PUBLIC client or one wired to a service
	// account's principal quietly does not follow; true for either is refused.
	PublishCredentials *bool `json:"publishCredentials,omitempty"`
	// PublishBasePath replaces the template's path before {credential}.
	PublishBasePath *string `json:"publishBasePath,omitempty"`
}

// CreateOAuthClient validates the command, persists the OAuth client, and
// emits [OAuthClientCreated]. OAuth clients are platform-level config: the
// "ClientID" is the OAuth2 client_id string, not a tenant, so there is no
// per-client resource dimension and the operation is intentionally open
// (Authorize: Public). The controller gates writes with auth.RequireAnchor.
func CreateOAuthClient(repo *auth.OAuthClientRepo, publish credentialpublish.Config, algs auth.SigningAlgs) usecaseop.Operation[CreateOAuthClientCommand, OAuthClientCreated] {
	return usecaseop.Operation[CreateOAuthClientCommand, OAuthClientCreated]{
		Name: "CreateOAuthClient",
		Validate: func(_ context.Context, cmd CreateOAuthClientCommand) error {
			if strings.TrimSpace(cmd.ClientName) == "" {
				return usecase.Validation("CLIENT_NAME_REQUIRED", "clientName is required")
			}
			if _, ok := auth.ParseOAuthClientType(cmd.ClientType); !ok {
				return usecase.Validation("INVALID_CLIENT_TYPE", "clientType must be PUBLIC or CONFIDENTIAL")
			}
			if err := validateIDTokenAlg(cmd.IDTokenSignedResponseAlg, algs); err != nil {
				return err
			}
			if err := validateAccessTokenAlg(cmd.AccessTokenSignedResponseAlg, algs); err != nil {
				return err
			}
			if _, err := publish.Want(cmd.PublishCredentials); err != nil {
				return err
			}
			if cmd.PublishCredentials != nil && *cmd.PublishCredentials && cmd.ClientType != string(auth.OAuthClientConfidential) {
				return usecase.Validation(credentialpublish.CodeNotConfidential,
					"only a CONFIDENTIAL client has credentials to publish")
			}
			return nil
		},
		Authorize: usecaseop.Public[CreateOAuthClientCommand],
		Execute: func(ctx context.Context, cmd CreateOAuthClientCommand, ec usecase.ExecutionContext) (usecaseop.Plan[OAuthClientCreated], error) {
			// The OAuth2 client_id is backend-generated — a branded TSID, exactly
			// like the service-account provision flows — when the caller omits it.
			// Callers that supply their own (SDK/legacy) keep working and still hit
			// the uniqueness check below.
			clientID := strings.TrimSpace(cmd.ClientID)
			if clientID == "" {
				clientID = tsid.Generate(tsid.OAuthClient)
			}
			existing, err := repo.FindByClientID(ctx, clientID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_client_id failed", err)
			}
			if existing != nil {
				return nil, usecase.Conflict("CLIENT_ID_EXISTS", "OAuth client_id '"+clientID+"' already exists")
			}
			// Already restricted to a known value in Validate above.
			t, ok := auth.ParseOAuthClientType(cmd.ClientType)
			if !ok {
				return nil, usecase.Internal("INVARIANT_CLIENT_TYPE", "validated clientType failed to parse", nil)
			}
			c := auth.NewOAuthClient(clientID, cmd.ClientName, t)
			c.RedirectURIs = cmd.RedirectURIs
			c.PostLogoutRedirectURIs = cmd.PostLogoutRedirectURIs
			c.GrantTypes = cmd.GrantTypes
			c.Scopes = cmd.Scopes
			c.AllowedOrigins = cmd.AllowedOrigins
			c.ApplicationIDs = cmd.ApplicationIDs
			c.PrincipalID = cmd.PrincipalID
			if cmd.PortalClientID != nil && strings.TrimSpace(*cmd.PortalClientID) != "" {
				trimmed := strings.TrimSpace(*cmd.PortalClientID)
				c.PortalClientID = &trimmed
			}
			if cmd.PortalAppID != nil && strings.TrimSpace(*cmd.PortalAppID) != "" {
				trimmed := strings.TrimSpace(*cmd.PortalAppID)
				c.PortalAppID = &trimmed
			}
			if cmd.APIAccess != nil {
				c.APIAccess = *cmd.APIAccess
			}
			if cmd.IDTokenSignedResponseAlg != nil {
				c.IDTokenSignedResponseAlg = *cmd.IDTokenSignedResponseAlg
			}
			if cmd.AccessTokenSignedResponseAlg != nil {
				c.AccessTokenSignedResponseAlg = *cmd.AccessTokenSignedResponseAlg
			}
			if err := validatePlaneFlags(c); err != nil {
				return nil, err
			}
			if cmd.PKCERequired != nil {
				c.PKCERequired = *cmd.PKCERequired
			}
			if t == auth.OAuthClientConfidential {
				plaintext, ref, err := generateSecret()
				if err != nil {
					return nil, usecase.Internal("SECRET", "generate client secret failed", err)
				}
				c.SetSecretRef(ref)
				stashSecret(c.ID, plaintext)
				if err := queueCreatePublication(ctx, repo, publish, c, cmd, ec.PrincipalID, plaintext); err != nil {
					return nil, err
				}
			}

			event := OAuthClientCreated{
				Metadata:      usecase.NewEventMetadata(ec, OAuthClientCreatedType, Source, oauthSubject(c.ID)),
				OAuthClientID: c.ID,
				ClientID:      c.ClientID,
				ClientName:    c.ClientName,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}

// queueCreatePublication sets the publish of a new confidential client: its id
// and the secret just minted, under a path of its own. A client wired to a
// service account's principal is that account's client and publishes with the
// account, so it neither enables nor accepts an explicit true.
func queueCreatePublication(ctx context.Context, repo *auth.OAuthClientRepo, publish credentialpublish.Config,
	c *auth.OAuthClient, cmd CreateOAuthClientCommand, enabledBy, plaintext string,
) error {
	on, err := publish.Want(cmd.PublishCredentials)
	if err != nil || !on {
		return err
	}
	if c.PrincipalID != nil && *c.PrincipalID != "" {
		linked, err := repo.IsServiceAccountPrincipal(ctx, *c.PrincipalID)
		if err != nil {
			return usecase.Internal("REPO", "principal lookup failed", err)
		}
		if linked {
			if cmd.PublishCredentials != nil {
				return usecase.Validation(credentialpublish.CodeLinked,
					"this client belongs to a service account and is published with it")
			}
			return nil
		}
	}
	base, err := publish.ResolveBasePath(credentialpublish.OwnerOAuthClient,
		credentialpublish.Vars{OAuthClient: c.ClientID}, cmd.PublishBasePath)
	if err != nil {
		return err
	}
	c.Publish = credentialpublish.Pending{
		Enable: &credentialpublish.EnableRequest{BasePath: base, EnabledBy: enabledBy},
		Changes: []credentialpublish.Change{
			{Credential: credentialpublish.CredClientID},
			{Credential: credentialpublish.CredClientSecret, Plaintext: &plaintext},
		},
	}
	return nil
}

// ── Update ────────────────────────────────────────────────────────────────

type UpdateOAuthClientCommand struct {
	ID                       string   `json:"id"`
	ClientName               *string  `json:"clientName,omitempty"`
	RedirectURIs             []string `json:"redirectUris,omitempty"`
	PostLogoutRedirectURIs   []string `json:"postLogoutRedirectUris,omitempty"`
	GrantTypes               []string `json:"grantTypes,omitempty"`
	Scopes                   []string `json:"scopes,omitempty"`
	AllowedOrigins           []string `json:"allowedOrigins,omitempty"`
	ApplicationIDs           []string `json:"applicationIds,omitempty"`
	PKCERequired             *bool    `json:"pkceRequired,omitempty"`
	PortalClientID           *string  `json:"portalClientId,omitempty"`
	PortalAppID              *string  `json:"portalAppId,omitempty"`
	APIAccess                *bool    `json:"apiAccess,omitempty"`
	IDTokenSignedResponseAlg *string  `json:"idTokenSignedResponseAlg,omitempty"`
	// AccessTokenSignedResponseAlg: RS256 or ML-DSA-65; "" = the platform default.
	AccessTokenSignedResponseAlg *string `json:"accessTokenSignedResponseAlg,omitempty"`
}

// UpdateOAuthClient mutates the supplied fields and emits [OAuthClientUpdated].
// Platform-level config (Authorize: Public); the controller gates on anchor.
func UpdateOAuthClient(repo *auth.OAuthClientRepo, algs auth.SigningAlgs) usecaseop.Operation[UpdateOAuthClientCommand, OAuthClientUpdated] {
	return usecaseop.Operation[UpdateOAuthClientCommand, OAuthClientUpdated]{
		Name: "UpdateOAuthClient",
		Validate: func(_ context.Context, cmd UpdateOAuthClientCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "id is required")
			}
			if cmd.ClientName != nil && strings.TrimSpace(*cmd.ClientName) == "" {
				return usecase.Validation("CLIENT_NAME_REQUIRED", "clientName cannot be empty")
			}
			if err := validateIDTokenAlg(cmd.IDTokenSignedResponseAlg, algs); err != nil {
				return err
			}
			if err := validateAccessTokenAlg(cmd.AccessTokenSignedResponseAlg, algs); err != nil {
				return err
			}
			return nil
		},
		Authorize: usecaseop.Public[UpdateOAuthClientCommand],
		Execute: func(ctx context.Context, cmd UpdateOAuthClientCommand, ec usecase.ExecutionContext) (usecaseop.Plan[OAuthClientUpdated], error) {
			c, err := repo.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if c == nil {
				return nil, httperror.NotFound("OAuthClient", cmd.ID)
			}
			if cmd.ClientName != nil {
				c.ClientName = strings.TrimSpace(*cmd.ClientName)
			}
			if cmd.RedirectURIs != nil {
				c.RedirectURIs = cmd.RedirectURIs
			}
			if cmd.PostLogoutRedirectURIs != nil {
				c.PostLogoutRedirectURIs = cmd.PostLogoutRedirectURIs
			}
			if cmd.GrantTypes != nil {
				c.GrantTypes = cmd.GrantTypes
			}
			if cmd.Scopes != nil {
				c.Scopes = cmd.Scopes
			}
			if cmd.AllowedOrigins != nil {
				c.AllowedOrigins = cmd.AllowedOrigins
			}
			if cmd.ApplicationIDs != nil {
				c.ApplicationIDs = cmd.ApplicationIDs
			}
			if cmd.PKCERequired != nil {
				c.PKCERequired = *cmd.PKCERequired
			}
			if cmd.PortalClientID != nil {
				// Empty string clears the portal flag; a value sets it.
				if trimmed := strings.TrimSpace(*cmd.PortalClientID); trimmed == "" {
					c.PortalClientID = nil
					c.PortalAppID = nil // no portal, no portal app
				} else {
					c.PortalClientID = &trimmed
				}
			}
			if cmd.PortalAppID != nil {
				// Empty string unlinks the portal app; a value links it.
				if trimmed := strings.TrimSpace(*cmd.PortalAppID); trimmed == "" {
					c.PortalAppID = nil
				} else {
					c.PortalAppID = &trimmed
				}
			}
			if cmd.APIAccess != nil {
				c.APIAccess = *cmd.APIAccess
			}
			if cmd.IDTokenSignedResponseAlg != nil {
				c.IDTokenSignedResponseAlg = *cmd.IDTokenSignedResponseAlg
			}
			if cmd.AccessTokenSignedResponseAlg != nil {
				c.AccessTokenSignedResponseAlg = *cmd.AccessTokenSignedResponseAlg
			}
			if err := validatePlaneFlags(c); err != nil {
				return nil, err
			}

			event := OAuthClientUpdated{
				Metadata:      usecase.NewEventMetadata(ec, OAuthClientUpdatedType, Source, oauthSubject(c.ID)),
				OAuthClientID: c.ID,
				ClientName:    c.ClientName,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}

// validatePlaneFlags rejects the nonsensical portal+apiAccess combination:
// portal identities carry no platform authority, so a portal client must
// never mint authority-bearing tokens.
func validatePlaneFlags(c *auth.OAuthClient) error {
	isPortal := c.PortalClientID != nil && *c.PortalClientID != ""
	if c.APIAccess && isPortal {
		return usecase.Validation("PORTAL_API_ACCESS_CONFLICT",
			"a portal client cannot have apiAccess — portal identities never carry platform authority")
	}
	if c.PortalAppID != nil && *c.PortalAppID != "" && !isPortal {
		return usecase.Validation("PORTAL_APP_REQUIRES_PORTAL_CLIENT",
			"a portal app can only be linked to a portal client (portalClientId)")
	}
	return nil
}

// ── Activate ──────────────────────────────────────────────────────────────

type ActivateOAuthClientCommand struct {
	ID string `json:"id"`
}

// ActivateOAuthClient flips the client Active and emits [OAuthClientActivated].
// Platform-level config (Authorize: Public); the controller gates on anchor.
func ActivateOAuthClient(repo *auth.OAuthClientRepo) usecaseop.Operation[ActivateOAuthClientCommand, OAuthClientActivated] {
	return usecaseop.Operation[ActivateOAuthClientCommand, OAuthClientActivated]{
		Name: "ActivateOAuthClient",
		Validate: func(_ context.Context, cmd ActivateOAuthClientCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "id is required")
			}
			return nil
		},
		Authorize: usecaseop.Public[ActivateOAuthClientCommand],
		Execute: func(ctx context.Context, cmd ActivateOAuthClientCommand, ec usecase.ExecutionContext) (usecaseop.Plan[OAuthClientActivated], error) {
			c, err := repo.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if c == nil {
				return nil, httperror.NotFound("OAuthClient", cmd.ID)
			}
			c.Activate()
			event := OAuthClientActivated{
				Metadata:      usecase.NewEventMetadata(ec, OAuthClientActivatedType, Source, oauthSubject(c.ID)),
				OAuthClientID: c.ID,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}

// ── Deactivate ────────────────────────────────────────────────────────────

type DeactivateOAuthClientCommand struct {
	ID string `json:"id"`
}

// DeactivateOAuthClient flips the client inactive and emits
// [OAuthClientDeactivated]. Platform-level config (Authorize: Public); the
// controller gates on anchor.
func DeactivateOAuthClient(repo *auth.OAuthClientRepo) usecaseop.Operation[DeactivateOAuthClientCommand, OAuthClientDeactivated] {
	return usecaseop.Operation[DeactivateOAuthClientCommand, OAuthClientDeactivated]{
		Name: "DeactivateOAuthClient",
		Validate: func(_ context.Context, cmd DeactivateOAuthClientCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "id is required")
			}
			return nil
		},
		Authorize: usecaseop.Public[DeactivateOAuthClientCommand],
		Execute: func(ctx context.Context, cmd DeactivateOAuthClientCommand, ec usecase.ExecutionContext) (usecaseop.Plan[OAuthClientDeactivated], error) {
			c, err := repo.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if c == nil {
				return nil, httperror.NotFound("OAuthClient", cmd.ID)
			}
			c.Deactivate()
			event := OAuthClientDeactivated{
				Metadata:      usecase.NewEventMetadata(ec, OAuthClientDeactivatedType, Source, oauthSubject(c.ID)),
				OAuthClientID: c.ID,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}

// ── Delete ────────────────────────────────────────────────────────────────

type DeleteOAuthClientCommand struct {
	ID string `json:"id"`
}

// DeleteOAuthClient removes the client and emits [OAuthClientDeleted].
// Platform-level config (Authorize: Public); the controller gates on anchor.
func DeleteOAuthClient(repo *auth.OAuthClientRepo) usecaseop.Operation[DeleteOAuthClientCommand, OAuthClientDeleted] {
	return usecaseop.Operation[DeleteOAuthClientCommand, OAuthClientDeleted]{
		Name: "DeleteOAuthClient",
		Validate: func(_ context.Context, cmd DeleteOAuthClientCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "id is required")
			}
			return nil
		},
		Authorize: usecaseop.Public[DeleteOAuthClientCommand],
		Execute: func(ctx context.Context, cmd DeleteOAuthClientCommand, ec usecase.ExecutionContext) (usecaseop.Plan[OAuthClientDeleted], error) {
			c, err := repo.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if c == nil {
				return nil, httperror.NotFound("OAuthClient", cmd.ID)
			}
			event := OAuthClientDeleted{
				Metadata:      usecase.NewEventMetadata(ec, OAuthClientDeletedType, Source, oauthSubject(c.ID)),
				OAuthClientID: c.ID,
				ClientID:      c.ClientID,
			}
			return usecaseop.Delete(c, repo, event), nil
		},
	}
}

// ── RotateSecret ──────────────────────────────────────────────────────────

// DefaultSecretGrace is how long the outgoing secret keeps working after a
// rotation unless the caller says otherwise. Long enough to roll a fleet
// across a normal deployment window without being an open-ended second
// credential.
const DefaultSecretGrace = 24 * time.Hour

type RotateOAuthClientSecretCommand struct {
	ID string `json:"id"`
	// GraceSeconds is how long the outgoing secret stays acceptable. nil takes
	// DefaultSecretGrace; 0 is an immediate cutover, which is what you want for
	// a secret believed compromised — it drops the old one on the spot rather
	// than leaving it usable for another day.
	GraceSeconds *int64 `json:"graceSeconds,omitempty"`
}

// RotateOAuthClientSecret mints a fresh secret for a CONFIDENTIAL client,
// stashes the plaintext for one-shot retrieval, keeps the outgoing secret
// acceptable for the grace window, and emits [OAuthClientSecretRotated].
// Platform-level config (Authorize: Public); the controller gates on anchor.
func RotateOAuthClientSecret(repo *auth.OAuthClientRepo) usecaseop.Operation[RotateOAuthClientSecretCommand, OAuthClientSecretRotated] {
	return usecaseop.Operation[RotateOAuthClientSecretCommand, OAuthClientSecretRotated]{
		Name: "RotateOAuthClientSecret",
		Validate: func(_ context.Context, cmd RotateOAuthClientSecretCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "id is required")
			}
			if cmd.GraceSeconds != nil && *cmd.GraceSeconds < 0 {
				return usecase.Validation("GRACE_INVALID", "graceSeconds must not be negative")
			}
			return nil
		},
		Authorize: usecaseop.Public[RotateOAuthClientSecretCommand],
		Execute: func(ctx context.Context, cmd RotateOAuthClientSecretCommand, ec usecase.ExecutionContext) (usecaseop.Plan[OAuthClientSecretRotated], error) {
			c, err := repo.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if c == nil {
				return nil, httperror.NotFound("OAuthClient", cmd.ID)
			}
			if c.ClientType != auth.OAuthClientConfidential {
				return nil, usecase.Conflict("NOT_CONFIDENTIAL", "Only CONFIDENTIAL clients have rotatable secrets")
			}
			plaintext, ref, err := generateSecret()
			if err != nil {
				return nil, usecase.Internal("SECRET", "generate client secret failed", err)
			}
			grace := DefaultSecretGrace
			if cmd.GraceSeconds != nil {
				grace = time.Duration(*cmd.GraceSeconds) * time.Second
			}
			previousExpiresAt := c.RotateSecretRef(ref, grace)
			stashSecret(c.ID, plaintext)
			// The new secret is published when the client (or the service account
			// it belongs to) publishes: QueueInTx files it under the right owner
			// and ignores it otherwise. The plaintext exists nowhere else.
			c.Publish = credentialpublish.Pending{Changes: []credentialpublish.Change{
				{Credential: credentialpublish.CredClientSecret, Plaintext: &plaintext},
			}}

			event := OAuthClientSecretRotated{
				Metadata:                usecase.NewEventMetadata(ec, OAuthClientSecretRotatedType, Source, oauthSubject(c.ID)),
				OAuthClientID:           c.ID,
				PreviousSecretExpiresAt: previousExpiresAt,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}

// ── RevokePreviousSecret ──────────────────────────────────────────────────

type RevokeOAuthClientPreviousSecretCommand struct {
	ID string `json:"id"`
}

// RevokeOAuthClientPreviousSecret ends a rotation overlap immediately, so the
// superseded secret stops authenticating before its window would have lapsed.
// This is the "I rotated, the fleet is already redeployed, close the second
// door now" action — and the containment step when an old secret turns out to
// be compromised after the rotation.
//
// Idempotent: revoking when no overlap is in flight succeeds and changes
// nothing, so an operator hitting it twice (or after the timer already fired)
// doesn't get an error. Platform-level config (Authorize: Public); the
// controller gates on anchor.
func RevokeOAuthClientPreviousSecret(repo *auth.OAuthClientRepo) usecaseop.Operation[RevokeOAuthClientPreviousSecretCommand, OAuthClientPreviousSecretRevoked] {
	return usecaseop.Operation[RevokeOAuthClientPreviousSecretCommand, OAuthClientPreviousSecretRevoked]{
		Name: "RevokeOAuthClientPreviousSecret",
		Validate: func(_ context.Context, cmd RevokeOAuthClientPreviousSecretCommand) error {
			if strings.TrimSpace(cmd.ID) == "" {
				return usecase.Validation("ID_REQUIRED", "id is required")
			}
			return nil
		},
		Authorize: usecaseop.Public[RevokeOAuthClientPreviousSecretCommand],
		Execute: func(ctx context.Context, cmd RevokeOAuthClientPreviousSecretCommand, ec usecase.ExecutionContext) (usecaseop.Plan[OAuthClientPreviousSecretRevoked], error) {
			c, err := repo.FindByID(ctx, cmd.ID)
			if err != nil {
				return nil, usecase.Internal("REPO", "find_by_id failed", err)
			}
			if c == nil {
				return nil, httperror.NotFound("OAuthClient", cmd.ID)
			}
			c.RevokePreviousSecret()

			event := OAuthClientPreviousSecretRevoked{
				Metadata:      usecase.NewEventMetadata(ec, OAuthClientPreviousSecretRevokedType, Source, oauthSubject(c.ID)),
				OAuthClientID: c.ID,
			}
			return usecaseop.Save(c, repo, event), nil
		},
	}
}

// ── helpers ───────────────────────────────────────────────────────────────

// generateSecret mints a random client secret and returns it alongside its
// at-rest reference (the value stored in client_secret_ref): a keyed hash,
// "hashed:v1:" + HMAC-SHA256(FLOWCATALYST_APP_KEY, plaintext). This is a
// verify-only secret — /oauth/token only ever checks a caller-supplied guess
// against it, never sends or signs with it — so the ref cannot be reversed
// back to the plaintext even with the app key. Fails if no app key is
// configured rather than storing a plaintext or unverifiable secret. (Older
// rows may still hold a reversibly-encrypted ref from before this existed;
// /oauth/token verifies that shape too and migrates it to hashed: lazily.)
func generateSecret() (plaintext, ref string, err error) {
	b := make([]byte, 32)
	if _, err = rand.Read(b); err != nil {
		return "", "", err
	}
	plaintext = base64.RawURLEncoding.EncodeToString(b)
	enc, err := encryption.FromEnv()
	if err != nil {
		return "", "", err
	}
	if enc == nil {
		return "", "", errors.New("FLOWCATALYST_APP_KEY not configured; cannot hash client secret")
	}
	return plaintext, enc.Hash(plaintext), nil
}

// GenerateClientSecret mints a fresh confidential-client secret: the
// plaintext (show once, never store) and the hashed ref for
// OAuthClient.SetSecretRef. For orchestrations that create an OAuth client
// inside their own transaction (e.g. portal-app provisioning).
func GenerateClientSecret() (plaintext, ref string, err error) { return generateSecret() }

// validateIDTokenAlg rejects an unknown id_token_signed_response_alg. nil
// leaves it unchanged (update) or defaulted (create); "" is the default.
func validateIDTokenAlg(alg *string, algs auth.SigningAlgs) error {
	if alg != nil && !auth.ValidIDTokenSigningAlg(*alg) {
		return usecase.Validation("INVALID_ID_TOKEN_SIGNING_ALG",
			"idTokenSignedResponseAlg must be one of "+auth.IDTokenAlgRS256+", "+auth.IDTokenAlgEdDSA+", "+auth.IDTokenAlgMLDSA65)
	}
	return checkSigningAlgEnabled(alg, algs)
}

// validateAccessTokenAlg rejects an unknown access_token_signed_response_alg.
// nil leaves it unchanged (update) or defaulted (create); "" is the platform
// default. EdDSA is deliberately not selectable per client.
func validateAccessTokenAlg(alg *string, algs auth.SigningAlgs) error {
	if alg != nil && !auth.ValidAccessTokenSigningAlg(*alg) {
		return usecase.Validation("INVALID_ACCESS_TOKEN_SIGNING_ALG",
			"accessTokenSignedResponseAlg must be one of "+auth.AccessTokenAlgRS256+", "+auth.AccessTokenAlgMLDSA65)
	}
	return checkSigningAlgEnabled(alg, algs)
}

// checkSigningAlgEnabled refuses an algorithm the deployment has not turned
// on, even when the client already stores it and the same value is sent again.
// nil leaves the field unchanged and is never refused.
func checkSigningAlgEnabled(alg *string, algs auth.SigningAlgs) error {
	if alg != nil && !algs.Allows(*alg) {
		return usecase.Validation("SIGNING_ALG_NOT_ENABLED",
			*alg+" is not enabled on this platform (FC_JWT_MLDSA_ENABLED)")
	}
	return nil
}
