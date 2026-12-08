//go:build integration

package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/sessionstore"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// The browser session cookie is an opaque handle backed by an iam_sessions row.
// These tests drive the whole router with real cookies.

func (x *saHarness) sessionRows(pid string) int {
	x.t.Helper()
	var n int
	require.NoError(x.t, testpg.Pool(x.t).QueryRow(context.Background(),
		`SELECT count(*) FROM iam_sessions WHERE principal_id = $1`, pid).Scan(&n))
	return n
}

func (x *saHarness) signIn(email string) (*httptest.ResponseRecorder, string) {
	x.t.Helper()
	w := x.send(http.MethodPost, "/auth/login", `{"email":"`+email+`","password":"`+saPassword+`"}`, "", "")
	return w, setCookieValue(x.t, w)
}

// (a) sign-in sets a 43-character handle and exactly one row keyed by its SHA-256.
func TestSignInSetsOpaqueHandle(t *testing.T) {
	x := newSAHarness(t, 0)
	pid, email := x.newUser()
	w, handle := x.signIn(email)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Len(t, handle, 43)
	require.True(t, sessionstore.IsHandle(handle))
	require.Equal(t, 1, x.sessionRows(pid))

	var hash, principal string
	var host bool
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(),
		`SELECT handle_hash, principal_id, host_cookie FROM iam_sessions WHERE principal_id = $1`, pid).Scan(&hash, &principal, &host))
	require.Equal(t, sessionstore.Hash(handle), hash)
	require.NotEqual(t, handle, hash)
	require.Equal(t, pid, principal)
	require.False(t, host, "this process does not issue Secure cookies")

	// the raw handle appears in no column of the row
	var leaked bool
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(),
		`SELECT EXISTS (SELECT 1 FROM iam_sessions s WHERE s::text LIKE '%' || $1 || '%')`, handle).Scan(&leaked))
	require.False(t, leaked)

	require.Equal(t, http.StatusOK, x.status(handle))
}

// (b) a changed character, an unknown handle and an expired row do not authenticate.
func TestHandleAuthentication(t *testing.T) {
	x := newSAHarness(t, 0)
	pid, _ := x.newUser()
	handle := x.mintNow(pid)
	require.Equal(t, http.StatusOK, x.status(handle))

	flipped := []byte(handle)
	if flipped[10] == 'A' {
		flipped[10] = 'B'
	} else {
		flipped[10] = 'A'
	}
	require.Equal(t, http.StatusUnauthorized, x.status(string(flipped)))

	_, err := testpg.Pool(t).Exec(context.Background(),
		`UPDATE iam_sessions SET expires_at = now() - interval '1 second' WHERE handle_hash = $1`, sessionstore.Hash(handle))
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, x.status(handle), "an expired row must not authenticate")
}

// (c) /auth/logout, the OIDC session end and /ui/logout each delete the row; a
// copy of the cookie is refused afterwards.
func TestSignOutEndsSessionOnServer(t *testing.T) {
	x := newSAHarness(t, 0)
	for _, tc := range []struct{ name, method, path string }{
		{"auth logout", http.MethodPost, "/auth/logout"},
		{"oidc session end", http.MethodGet, "/auth/oidc/session/end"},
		{"ui logout", http.MethodPost, "/ui/logout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pid, _ := x.newUser()
			handle := x.mintNow(pid)
			copyOfCookie := handle
			require.Equal(t, http.StatusOK, x.status(handle))
			require.Equal(t, 1, x.sessionRows(pid))

			w := x.send(tc.method, tc.path, "", handle, "")
			require.Less(t, w.Code, 400, w.Body.String())
			require.Equal(t, 0, x.sessionRows(pid), "sign-out must delete the row")
			require.Equal(t, http.StatusUnauthorized, x.status(copyOfCookie), "a replay of the old cookie must be refused")
		})
	}
}

// Sign-out of one browser leaves the principal's other session alone.
func TestSignOutLeavesOtherSession(t *testing.T) {
	x := newSAHarness(t, 0)
	pid, _ := x.newUser()
	a, b := x.mintNow(pid), x.mintNow(pid)
	require.Equal(t, http.StatusNoContent, x.send(http.MethodPost, "/auth/logout", "", a, "").Code)
	require.Equal(t, http.StatusUnauthorized, x.status(a))
	require.Equal(t, http.StatusOK, x.status(b))
}

// (d) InvalidateSessions removes the principal's rows and refuses their cookies;
// another principal is unaffected. A password change does the same and rotates.
func TestInvalidateSessionsRemovesRows(t *testing.T) {
	x := newSAHarness(t, 0)
	pid, _ := x.newUser()
	other, _ := x.newUser()
	a, b := x.mintNow(pid), x.mintNow(pid)
	o := x.mintNow(other)
	require.Equal(t, 2, x.sessionRows(pid))

	_, err := x.repo.principalRepo.InvalidateSessions(context.Background(), ids.PrincipalID(pid))
	require.NoError(t, err)
	require.Equal(t, 0, x.sessionRows(pid))
	require.Equal(t, http.StatusUnauthorized, x.status(a))
	require.Equal(t, http.StatusUnauthorized, x.status(b))
	require.Equal(t, 1, x.sessionRows(other))
	require.Equal(t, http.StatusOK, x.status(o))
	// a session minted afterwards counts
	require.Equal(t, http.StatusOK, x.status(x.mintNow(pid)))
}

// The sessions_valid_after comparison applies to handle sessions too, even when a
// row survives (a row inserted behind the stamp).
func TestSessionsValidAfterAppliesToHandles(t *testing.T) {
	x := newSAHarness(t, 0)
	pid, _ := x.newUser()
	handle := x.mintNow(pid)
	_, err := testpg.Pool(t).Exec(context.Background(),
		`UPDATE iam_principals SET sessions_valid_after = now() + interval '1 minute' WHERE id = $1`, pid)
	require.NoError(t, err)
	require.Equal(t, 1, x.sessionRows(pid), "the row is still there")
	require.Equal(t, http.StatusUnauthorized, x.status(handle), "the stamp refuses it anyway")
}

// Change-password rotation: the handle used is gone, the response carries a new one.
func TestPasswordChangeRotatesHandle(t *testing.T) {
	x := newSAHarness(t, 0)
	pid, _ := x.newUser()
	old := x.mintNow(pid)
	w := x.send(http.MethodPost, "/auth/change-password",
		`{"currentPassword":"`+saPassword+`","newPassword":"`+saNewPassword+`"}`, old, "")
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	fresh := setCookieValue(t, w)
	require.Len(t, fresh, 43)
	require.NotEqual(t, old, fresh)
	require.Equal(t, 1, x.sessionRows(pid))
	require.Equal(t, http.StatusUnauthorized, x.status(old))
	require.Equal(t, http.StatusOK, x.status(fresh))
}

// (e) a session JWT minted the old way keeps working until it expires, and is
// still subject to sessions_valid_after.
func TestLegacySessionJWTStillAccepted(t *testing.T) {
	x := newSAHarness(t, 0)
	pid, _ := x.newUser()
	legacy := x.cookieAt(pid, time.Now().Add(-5*time.Second))
	require.Equal(t, http.StatusOK, x.status(legacy))
	require.Equal(t, 0, x.sessionRows(pid), "a legacy cookie has no row")

	_, err := x.repo.principalRepo.InvalidateSessions(context.Background(), ids.PrincipalID(pid))
	require.NoError(t, err)
	require.Equal(t, http.StatusUnauthorized, x.status(legacy))

	pid2, _ := x.newUser()
	expired := x.cookieAt(pid2, time.Now().Add(-48*time.Hour)) // exp = iat + 24h, in the past
	require.Equal(t, http.StatusUnauthorized, x.status(expired))
}

// (f) an API access token in the cookie is refused; a handle as a Bearer is refused.
func TestTokenClassesPerTransport(t *testing.T) {
	x := newSAHarness(t, 0)
	pid, _ := x.newUser()
	require.Equal(t, http.StatusUnauthorized, x.status(x.bearer(pid, xoPerms...)), "an API token in the cookie")

	handle := x.mintNow(pid)
	require.Equal(t, http.StatusOK, x.status(handle))
	w := x.send(http.MethodGet, "/auth/me", "", "", handle)
	require.Equal(t, http.StatusUnauthorized, w.Code, "a handle as a Bearer token")

	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.Header.Set("Authorization", "Bearer "+handle)
	_, present, err := platformmw.AuthenticateRequest(context.Background(), x.svcs.authProvider, r)
	require.Error(t, err)
	require.False(t, present)
}

// (g) a host-cookie session under the old name on a Secure process is refused.
func TestHandleHostCookieRule(t *testing.T) {
	x := newSAHarness(t, 0)
	pid, _ := x.newUser()
	hostCookieSecure(t, true)
	marked := x.mintNow(pid)
	var host bool
	require.NoError(t, testpg.Pool(t).QueryRow(context.Background(),
		`SELECT host_cookie FROM iam_sessions WHERE handle_hash = $1`, sessionstore.Hash(marked)).Scan(&host))
	require.True(t, host)

	code, _ := x.meAs(namedCookie{platformmw.SessionCookieName, marked})
	require.Equal(t, http.StatusUnauthorized, code, "secure + old name + host_cookie row")
	code, got := x.meAs(namedCookie{platformmw.HostSessionCookieName, marked})
	require.Equal(t, http.StatusOK, code)
	require.Equal(t, pid, got)

	hostCookieSecure(t, false)
	code, _ = x.meAs(namedCookie{platformmw.SessionCookieName, marked})
	require.Equal(t, http.StatusOK, code, "not secure: the old name is accepted")
}
