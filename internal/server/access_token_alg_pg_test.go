//go:build integration

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/tsid"
)

// An ML-DSA-65 access token (about 5 KB) is accepted as an API bearer on a real
// authenticated route of the fully wired router, through the real middleware
// stack and every size limit on the request path; an ML-DSA-65 ID token and a
// field access token are still refused there.
func TestMLDSAAccessTokenIsAnAPIBearerOnTheWiredRouter(t *testing.T) {
	t.Run("configured keys", func(t *testing.T) { mldsaBearerOnTheWiredRouter(t, false) })
	// The database keyring: its accepted-algorithm list is wired separately.
	t.Run("keyring", func(t *testing.T) { mldsaBearerOnTheWiredRouter(t, true) })
}

func mldsaBearerOnTheWiredRouter(t *testing.T, keyring bool) {
	ctx := context.Background()
	if keyring {
		key, err := encryption.GenerateKey()
		require.NoError(t, err)
		t.Setenv("FLOWCATALYST_APP_KEY", key)
		t.Setenv("FC_JWT_KEY_STORE", "database")
	}
	pool := testpg.Pool(t)
	if keyring {
		// The keyring's rows are sealed with this test's own app key. The
		// database is shared by the package's tests, so none may be left for a
		// test that runs a keyring under another key: it could not open them.
		clearKeyring := func() {
			_, err := pool.Exec(context.Background(), `DELETE FROM jwt_signing_keys`)
			require.NoError(t, err)
		}
		clearKeyring()
		t.Cleanup(clearKeyring)
	}

	dir := t.TempDir()
	keyPath, err := EnsureSigningKeyFile(filepath.Join(dir, "jwt.pem"))
	require.NoError(t, err)
	mldsaPEM, err := authservice.GenerateMLDSAPrivateKeyPEM()
	require.NoError(t, err)
	mldsaPath := filepath.Join(dir, "mldsa.pem")
	require.NoError(t, os.WriteFile(mldsaPath, mldsaPEM, 0o600))

	cfg := EnvCfg{
		JWTIssuer: xoPublicBase, JWTSigningKeyPath: keyPath, JWTMLDSAKeyPath: mldsaPath, JWTMLDSAEnabled: true,
		SessionTTLSecs: 3600, AccessTokenTTLSecs: 3600, RefreshTokenTTLSecs: 3600,
		FunctionsArtifactStore: "file://" + t.TempDir(),
	}
	r := chi.NewRouter()
	_, err = WirePlatform(r, pool, cfg, dispatch.Settings{})
	require.NoError(t, err)

	repos := buildRepos(pool)
	svcs, err := buildServices(cfg, pool, repos)
	require.NoError(t, err)

	// A principal that may list clients.
	pid := ids.NewPrincipalID()
	roleID := tsid.Generate(tsid.Role)
	roleName := "mldsa:admin-" + strings.ToLower(string(pid))
	_, err = pool.Exec(ctx, `INSERT INTO iam_principals (id, type, scope, name, active, email)
		VALUES ($1, 'USER', 'ANCHOR', 'MLDSA Admin', TRUE, $2)`, pid, strings.ToLower(string(pid))+"@mldsa.example.com")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO iam_roles (id, name, display_name) VALUES ($1, $2, 'MLDSA Admin')`, roleID, roleName)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO iam_role_permissions (role_id, permission) VALUES ($1, 'platform:admin:client:view')`, roleID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO iam_principal_roles (principal_id, role_name, assignment_source) VALUES ($1, $2, 'TEST')`, pid, roleName)
	require.NoError(t, err)
	p, err := repos.principalRepo.FindByID(ctx, pid)
	require.NoError(t, err)

	get := func(tok string) int {
		req := httptest.NewRequest(http.MethodGet, "http://platform.example.com/api/clients", nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w.Code
	}

	perms := []string{"platform:admin:client:view"}
	rs, err := svcs.authSvc.GenerateAccessTokenWithScopeFor(p, perms, "clt_app", "")
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, get(rs), "RS256 control")

	ml, err := svcs.authSvc.GenerateAccessTokenWithScopeFor(p, perms, "clt_app", "ML-DSA-65")
	require.NoError(t, err)
	require.Greater(t, len(ml), 5000, "an ML-DSA-65 access token is about 5 KB")
	assert.Equal(t, http.StatusOK, get(ml), "ML-DSA-65 access token as an API bearer")

	// Over a real net/http server too, so its header parsing limits apply.
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/clients", nil)
	require.NoError(t, err)
	req.Header.Set("Authorization", "Bearer "+ml)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	_ = resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode, "over a live HTTP server")

	idTok, err := svcs.authSvc.GenerateIDTokenWithRoles(p, "clt_app", nil, nil, time.Time{}, "ML-DSA-65")
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, get(idTok), "an ML-DSA-65 ID token is not an API bearer")

	field, err := svcs.authSvc.GenerateFieldAccessToken(authservice.FieldSubject{
		WorkerID: "fw_1", AppCode: cfg.JWTIssuer, DeviceMode: "UNENROLLED", AuthTime: time.Now(), JKT: "j",
	})
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, get(field), "a field access token is not an API bearer")
}
