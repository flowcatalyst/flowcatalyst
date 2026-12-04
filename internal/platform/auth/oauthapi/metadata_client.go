package oauthapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/clientmetadata"
)

// Clients identified by a metadata document (docs/mcp-auth-spec.md section 4).
// A client_id that no registered client has, and that is an https URL while
// the operator's switch is on, is resolved from the document it names. The
// result is an *auth.OAuthClient marked MetadataDocument: public, PKCE
// required, the authorization-code grant (and refresh when the document lists
// it), never apiAccess, never a portal client, never stored.

// clientMetadataEnabled is the operator's switch, as the discovery documents
// report it.
func (s *State) clientMetadataEnabled() bool { return s.ClientMetadata.Enabled() }

// findClient resolves clientID: a registered client first, then a metadata
// document. (nil, nil) is an unknown client. A metadata failure wraps
// clientmetadata.ErrInvalid or clientmetadata.ErrUnavailable; any other error
// is a failed lookup.
func (s *State) findClient(ctx context.Context, clientID string) (*auth.OAuthClient, error) {
	c, err := s.OAuthClients.FindByClientID(ctx, clientID)
	if err != nil || c != nil || !s.ClientMetadata.IsCandidate(clientID) {
		return c, err
	}
	mc, err := s.ClientMetadata.Resolve(ctx, clientID)
	if err != nil {
		return nil, err
	}
	return metadataOAuthClient(mc), nil
}

// metadataOAuthClient is the client a document describes, with the fixed
// properties of section 4.5.
func metadataOAuthClient(mc *clientmetadata.Client) *auth.OAuthClient {
	grants := []string{"authorization_code"}
	if mc.Refresh {
		grants = append(grants, "refresh_token")
	}
	return &auth.OAuthClient{
		ClientID:         mc.ClientID,
		ClientName:       mc.Name,
		ClientType:       auth.OAuthClientPublic,
		RedirectURIs:     mc.RedirectURIs,
		GrantTypes:       grants,
		PKCERequired:     true,
		Active:           true,
		MetadataDocument: true,
	}
}

// clientLookupError is the OAuth answer to a failed findClient: an
// unavailable document is 503 temporarily_unavailable, an unacceptable one
// invalidStatus invalid_client (400 at the authorization endpoint, 401 at the
// token endpoint), anything else a server error.
func clientLookupError(err error, invalidStatus int) *oauthError {
	switch {
	case errors.Is(err, clientmetadata.ErrUnavailable):
		return newOAuthError(http.StatusServiceUnavailable, "temporarily_unavailable",
			"The client's metadata document cannot be read now; try again shortly")
	case errors.Is(err, clientmetadata.ErrInvalid):
		return newOAuthError(invalidStatus, "invalid_client", err.Error())
	default:
		return newOAuthError(http.StatusInternalServerError, "server_error", "")
	}
}
