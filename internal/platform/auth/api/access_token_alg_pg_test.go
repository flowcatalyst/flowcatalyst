//go:build integration

package api

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apicommon"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// accessTokenSignedResponseAlg is readable and writable through the OAuth-client
// create / update / get handlers: RS256 and ML-DSA-65, NULL (omitted or reset
// with ""), and nothing else.
func TestOAuthClientAccessTokenSignedResponseAlgEndpoints(t *testing.T) {
	pool := testpg.Pool(t)
	s := &State{Repo: auth.NewRepository(pool), UoW: testpg.NewUoW(t), SigningAlgs: auth.SigningAlgs{MLDSA65: true}}
	admin := caller("platform:auth:oauth-client:view", "platform:auth:oauth-client:create", "platform:auth:oauth-client:update")
	str := func(v string) *string { return &v }

	created, err := s.createOAuthClient(admin, &apicommon.In[CreateOAuthClientRequest]{Body: CreateOAuthClientRequest{
		ClientName: "access alg api", ClientType: "PUBLIC", AccessTokenSignedResponseAlg: str("ML-DSA-65"),
	}})
	require.NoError(t, err)
	assert.Equal(t, "ML-DSA-65", created.Body.Client.AccessTokenSignedResponseAlg)
	id := created.Body.Client.ID

	read := func() string {
		got, err := s.getOAuthClient(admin, &apicommon.IDInput{ID: id})
		require.NoError(t, err)
		return got.Body.AccessTokenSignedResponseAlg
	}
	update := func(alg *string) error {
		_, err := s.updateOAuthClient(admin, &updateOAuthClientInput{ID: id, Body: UpdateOAuthClientRequest{AccessTokenSignedResponseAlg: alg}})
		return err
	}
	assert.Equal(t, "ML-DSA-65", read())

	require.NoError(t, update(str("RS256")))
	assert.Equal(t, "RS256", read(), "RS256 pinned explicitly is not the same as the default")
	require.NoError(t, update(nil))
	assert.Equal(t, "RS256", read(), "omitted keeps")
	require.NoError(t, update(str("ML-DSA-65")))
	require.NoError(t, update(str("")))
	assert.Equal(t, "", read(), "empty resets to the platform default (NULL)")

	for _, bad := range []string{"EdDSA", "ML-DSA-44", "HS256", "garbage"} {
		err := update(str(bad))
		testpg.RequireUsecaseError(t, err, usecase.KindValidation, "INVALID_ACCESS_TOKEN_SIGNING_ALG")
		_, err = s.createOAuthClient(admin, &apicommon.In[CreateOAuthClientRequest]{Body: CreateOAuthClientRequest{
			ClientName: "bad " + bad, ClientType: "PUBLIC", AccessTokenSignedResponseAlg: str(bad),
		}})
		testpg.RequireUsecaseError(t, err, usecase.KindValidation, "INVALID_ACCESS_TOKEN_SIGNING_ALG")
	}
	assert.Equal(t, "", read(), "a refused update changes nothing")
}

// With ML-DSA-65 off (the State's zero value) the handlers refuse it in either
// field, on create and on update, and the other values still pass.
func TestOAuthClientEndpointsRefuseMLDSAWhenNotEnabled(t *testing.T) {
	pool := testpg.Pool(t)
	s := &State{Repo: auth.NewRepository(pool), UoW: testpg.NewUoW(t)}
	admin := caller("platform:auth:oauth-client:view", "platform:auth:oauth-client:create", "platform:auth:oauth-client:update")
	str := func(v string) *string { return &v }

	for _, req := range []CreateOAuthClientRequest{
		{ClientName: "off id", ClientType: "PUBLIC", IDTokenSignedResponseAlg: str("ML-DSA-65")},
		{ClientName: "off access", ClientType: "PUBLIC", AccessTokenSignedResponseAlg: str("ML-DSA-65")},
	} {
		_, err := s.createOAuthClient(admin, &apicommon.In[CreateOAuthClientRequest]{Body: req})
		testpg.RequireUsecaseError(t, err, usecase.KindValidation, "SIGNING_ALG_NOT_ENABLED")
	}

	created, err := s.createOAuthClient(admin, &apicommon.In[CreateOAuthClientRequest]{Body: CreateOAuthClientRequest{
		ClientName: "off ok", ClientType: "PUBLIC", IDTokenSignedResponseAlg: str("EdDSA"), AccessTokenSignedResponseAlg: str("RS256"),
	}})
	require.NoError(t, err)
	id := created.Body.Client.ID
	for _, body := range []UpdateOAuthClientRequest{
		{IDTokenSignedResponseAlg: str("ML-DSA-65")},
		{AccessTokenSignedResponseAlg: str("ML-DSA-65")},
	} {
		_, err := s.updateOAuthClient(admin, &updateOAuthClientInput{ID: id, Body: body})
		testpg.RequireUsecaseError(t, err, usecase.KindValidation, "SIGNING_ALG_NOT_ENABLED")
	}
}
