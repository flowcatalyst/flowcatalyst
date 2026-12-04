//go:build integration

package bridge

import (
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// An SSO sign-in that interrupts /oauth/authorize keeps the request's resource
// (RFC 8707, docs/mcp-auth-spec.md section 3.4), so the resumed request still
// asks for a token for it.
func TestLoginStateCarriesTheResource(t *testing.T) {
	repo := NewLoginStateRepo(testpg.Pool(t))
	st := NewLoginState("st-resource-"+t.Name(), "example.com", "idp_x", "edm_x", "n", "v")
	client, redirect, resource := "oac_agent", "https://agent.example/cb", "https://shop.example/mcp"
	st.OAuthClientID, st.OAuthRedirectURI, st.OAuthResource = &client, &redirect, &resource
	require.NoError(t, repo.Insert(t.Context(), st))

	found, err := repo.FindByState(t.Context(), st.State)
	require.NoError(t, err)
	require.NotNil(t, found)
	require.NotNil(t, found.OAuthResource)
	assert.Equal(t, resource, *found.OAuthResource)

	got, err := repo.Consume(t.Context(), st.State)
	require.NoError(t, err)
	require.NotNil(t, got)
	u, err := url.Parse(buildAuthorizeRedirect(got))
	require.NoError(t, err)
	assert.Equal(t, resource, u.Query().Get("resource"))
	assert.Equal(t, client, u.Query().Get("client_id"))

	// a sign-in without one resumes without one
	plain := NewLoginState("st-plain-"+t.Name(), "example.com", "idp_x", "edm_x", "n", "v")
	plain.OAuthClientID = &client
	require.NoError(t, repo.Insert(t.Context(), plain))
	got, err = repo.Consume(t.Context(), plain.State)
	require.NoError(t, err)
	assert.Nil(t, got.OAuthResource)
	assert.NotContains(t, buildAuthorizeRedirect(got), "resource=")
}
