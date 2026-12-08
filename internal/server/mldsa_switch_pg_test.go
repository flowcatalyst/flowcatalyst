//go:build integration

package server

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/authservice"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatch"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
	"github.com/flowcatalyst/go-sdk/tsid"
)

const mldsaAlg = "ML-DSA-65"

// mldsaRig is one start of the platform's wiring over the shared database.
type mldsaRig struct {
	router chi.Router
	svcs   *serviceSet
	p      *principal.Principal
}

func mldsaCfg(t *testing.T, enabled bool, withMLDSAKey bool) EnvCfg {
	t.Helper()
	dir := t.TempDir()
	keyPath, err := EnsureSigningKeyFile(filepath.Join(dir, "jwt.pem"))
	require.NoError(t, err)
	cfg := EnvCfg{
		JWTIssuer: xoPublicBase, JWTSigningKeyPath: keyPath, JWTMLDSAEnabled: enabled,
		SessionTTLSecs: 3600, AccessTokenTTLSecs: 3600, RefreshTokenTTLSecs: 3600,
		FunctionsArtifactStore: "file://" + t.TempDir(),
	}
	if withMLDSAKey {
		pem, err := authservice.GenerateMLDSAPrivateKeyPEM()
		require.NoError(t, err)
		cfg.JWTMLDSAKeyPath = filepath.Join(dir, "mldsa.pem")
		require.NoError(t, os.WriteFile(cfg.JWTMLDSAKeyPath, pem, 0o600))
	}
	return cfg
}

// useKeyring selects the database key store under a fresh app key and empties
// jwt_signing_keys before and after: its rows are sealed with this test's app
// key, and the database is shared by the package's tests.
func useKeyring(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	key, err := encryption.GenerateKey()
	require.NoError(t, err)
	t.Setenv("FLOWCATALYST_APP_KEY", key)
	t.Setenv("FC_JWT_KEY_STORE", "database")
	clear := func() {
		_, err := pool.Exec(context.Background(), `DELETE FROM jwt_signing_keys`)
		require.NoError(t, err)
	}
	clear()
	t.Cleanup(clear)
}

func startMLDSARig(t *testing.T, pool *pgxpool.Pool, cfg EnvCfg) *mldsaRig {
	t.Helper()
	ctx := context.Background()
	r := chi.NewRouter()
	_, err := WirePlatform(r, pool, cfg, dispatch.Settings{})
	require.NoError(t, err)
	repos := buildRepos(pool)
	svcs, err := buildServices(cfg, pool, repos)
	require.NoError(t, err)

	pid := ids.NewPrincipalID()
	roleID := tsid.Generate(tsid.Role)
	roleName := "mldsa-switch:admin-" + strings.ToLower(string(pid))
	_, err = pool.Exec(ctx, `INSERT INTO iam_principals (id, type, scope, name, active, email)
		VALUES ($1, 'USER', 'ANCHOR', 'Switch Admin', TRUE, $2)`, pid, strings.ToLower(string(pid))+"@mldsa.example.com")
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO iam_roles (id, name, display_name) VALUES ($1, $2, 'Switch Admin')`, roleID, roleName)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO iam_role_permissions (role_id, permission) VALUES ($1, 'platform:admin:client:view')`, roleID)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `INSERT INTO iam_principal_roles (principal_id, role_name, assignment_source) VALUES ($1, $2, 'TEST')`, pid, roleName)
	require.NoError(t, err)
	p, err := repos.principalRepo.FindByID(ctx, pid)
	require.NoError(t, err)
	return &mldsaRig{router: r, svcs: svcs, p: p}
}

func (m *mldsaRig) get(t *testing.T, path, bearer string) (int, []byte) {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "http://platform.example.com"+path, nil)
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	w := httptest.NewRecorder()
	m.router.ServeHTTP(w, req)
	return w.Code, w.Body.Bytes()
}

// jwksKeyTypes is the kty of every key in the published JWKS.
func (m *mldsaRig) jwksKeyTypes(t *testing.T) []string {
	t.Helper()
	code, body := m.get(t, "/.well-known/jwks.json", "")
	require.Equal(t, http.StatusOK, code)
	var doc struct {
		Keys []map[string]any `json:"keys"`
	}
	require.NoError(t, json.Unmarshal(body, &doc))
	var out []string
	for _, k := range doc.Keys {
		out = append(out, k["kty"].(string))
	}
	return out
}

func (m *mldsaRig) discoveryAlgs(t *testing.T) (idAlgs, accessAlgs []string) {
	t.Helper()
	code, body := m.get(t, "/.well-known/openid-configuration", "")
	require.Equal(t, http.StatusOK, code)
	var doc struct {
		ID     []string `json:"id_token_signing_alg_values_supported"`
		Access []string `json:"access_token_signing_alg_values_supported"`
	}
	require.NoError(t, json.Unmarshal(body, &doc))
	return doc.ID, doc.Access
}

func mldsaRows(t *testing.T, pool *pgxpool.Pool) (kid, status string, n int) {
	t.Helper()
	rows, err := pool.Query(context.Background(), `SELECT kid, status FROM jwt_signing_keys WHERE alg = $1 ORDER BY created_at`, mldsaAlg)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		require.NoError(t, rows.Scan(&kid, &status))
		n++
	}
	require.NoError(t, rows.Err())
	return kid, status, n
}

// Keyring mode, switch off: no ML-DSA-65 row, nothing published or advertised.
func TestMLDSAOffKeyringHasNoMLDSA(t *testing.T) {
	pool := testpg.Pool(t)
	useKeyring(t, pool)
	rig := startMLDSARig(t, pool, mldsaCfg(t, false, false))

	_, _, n := mldsaRows(t, pool)
	assert.Zero(t, n, "no ML-DSA-65 row is generated")
	var total int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM jwt_signing_keys`).Scan(&total))
	assert.Equal(t, 3, total, "RS256, EdDSA and HS256 only")

	assert.NotContains(t, rig.jwksKeyTypes(t), "AKP")
	idAlgs, accessAlgs := rig.discoveryAlgs(t)
	assert.NotContains(t, idAlgs, mldsaAlg)
	assert.NotContains(t, accessAlgs, mldsaAlg)
	assert.NotEmpty(t, idAlgs)
	assert.NotEmpty(t, accessAlgs)
}

// A stored ACTIVE ML-DSA-65 row is ignored while off and used again, unchanged,
// when on.
func TestMLDSAOffIgnoresAStoredKeyAndOnUsesIt(t *testing.T) {
	pool := testpg.Pool(t)
	useKeyring(t, pool)

	on := startMLDSARig(t, pool, mldsaCfg(t, true, false))
	kid, status, n := mldsaRows(t, pool)
	require.Equal(t, 1, n)
	require.Equal(t, "ACTIVE", status)
	assert.Contains(t, on.jwksKeyTypes(t), "AKP")
	perms := []string{"platform:admin:client:view"}
	signed, err := on.svcs.authSvc.GenerateAccessTokenWithScopeFor(on.p, perms, "clt_app", mldsaAlg)
	require.NoError(t, err)
	code, _ := on.get(t, "/api/clients", signed)
	require.Equal(t, http.StatusOK, code, "control: accepted while on")

	off := startMLDSARig(t, pool, mldsaCfg(t, false, false))
	kid2, status2, n2 := mldsaRows(t, pool)
	assert.Equal(t, []any{kid, "ACTIVE", 1}, []any{kid2, status2, n2}, "the row is left exactly as it was")
	assert.NotContains(t, off.jwksKeyTypes(t), "AKP")
	idAlgs, accessAlgs := off.discoveryAlgs(t)
	assert.NotContains(t, idAlgs, mldsaAlg)
	assert.NotContains(t, accessAlgs, mldsaAlg)
	code, _ = off.get(t, "/api/clients", signed)
	assert.Equal(t, http.StatusUnauthorized, code, "a token signed with the ignored key is not a bearer")
	_, err = off.svcs.authSvc.GenerateAccessTokenWithScopeFor(off.p, perms, "clt_app", mldsaAlg)
	assert.True(t, errors.Is(err, authservice.ErrSigningAlgUnavailable), "a client set to ML-DSA-65 fails closed: %v", err)

	back := startMLDSARig(t, pool, mldsaCfg(t, true, false))
	kid3, status3, n3 := mldsaRows(t, pool)
	assert.Equal(t, []any{kid, "ACTIVE", 1}, []any{kid3, status3, n3}, "the same key again")
	assert.Contains(t, back.jwksKeyTypes(t), "AKP")
	code, _ = back.get(t, "/api/clients", signed)
	assert.Equal(t, http.StatusOK, code, "the token signed before is a bearer again")
}

// Configuration keys: a configured ML-DSA key is ignored while off, loaded when on.
func TestMLDSAConfiguredKeyOffAndOn(t *testing.T) {
	pool := testpg.Pool(t)
	t.Setenv("FLOWCATALYST_APP_KEY", "")
	t.Setenv("FC_JWT_KEY_STORE", KeyStoreConfig)

	off := startMLDSARig(t, pool, mldsaCfg(t, false, true))
	assert.NotContains(t, off.jwksKeyTypes(t), "AKP")
	idAlgs, _ := off.discoveryAlgs(t)
	assert.NotContains(t, idAlgs, mldsaAlg)

	on := startMLDSARig(t, pool, mldsaCfg(t, true, true))
	assert.Contains(t, on.jwksKeyTypes(t), "AKP")
	idAlgs, accessAlgs := on.discoveryAlgs(t)
	assert.Contains(t, idAlgs, mldsaAlg)
	assert.Contains(t, accessAlgs, mldsaAlg)
}
