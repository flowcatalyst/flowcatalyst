package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/passwordreset"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/principal"
	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
)

func TestPasswordSetupEligible(t *testing.T) {
	activeUser := func(mutate func(*principal.Principal)) *principal.Principal {
		p := &principal.Principal{
			Type:   principal.TypeUser,
			Active: true,
			UserIdentity: &principal.UserIdentity{
				Email: "new.hire@example.com",
			},
		}
		if mutate != nil {
			mutate(p)
		}
		return p
	}

	tests := []struct {
		name string
		p    *principal.Principal
		want bool
	}{
		{name: "nil principal", p: nil, want: false},
		{name: "eligible: internal user, never set a password", p: activeUser(nil), want: true},
		{
			name: "not eligible: password already set",
			p: activeUser(func(p *principal.Principal) {
				p.UserIdentity.PasswordHash = new("$argon2id$...")
			}),
			want: false,
		},
		{
			name: "not eligible: inactive principal",
			p:    activeUser(func(p *principal.Principal) { p.Active = false }),
			want: false,
		},
		{
			name: "not eligible: SERVICE principal, not a USER",
			p:    activeUser(func(p *principal.Principal) { p.Type = principal.TypeService }),
			want: false,
		},
		{
			name: "not eligible: no UserIdentity",
			p:    activeUser(func(p *principal.Principal) { p.UserIdentity = nil }),
			want: false,
		},
		{
			name: "not eligible: linked external identity",
			p: activeUser(func(p *principal.Principal) {
				p.ExternalIdentity = &principal.ExternalIdentity{ProviderID: "idp1", ExternalID: "ext1"}
			}),
			want: false,
		},
		{
			name: "not eligible: provisioned via OIDC",
			p:    activeUser(func(p *principal.Principal) { p.UserIdentity.Provider = new("OIDC") }),
			want: false,
		},
		{
			name: "eligible: provider set but not OIDC",
			p:    activeUser(func(p *principal.Principal) { p.UserIdentity.Provider = new("legacy-import") }),
			want: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := passwordSetupEligible(tc.p); got != tc.want {
				t.Errorf("passwordSetupEligible() = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestSafeRelativeReturnURL(t *testing.T) {
	tests := []struct {
		in   string
		want string
	}{
		{"", ""},
		{"/dashboard", "/dashboard"},
		{"/a/b?c=d#frag", "/a/b?c=d#frag"},
		{"//evil.example.com", ""},
		{`/\evil.example.com`, ""},
		{"https://evil.example.com", ""},
		{"evil.example.com", ""},
		{"javascript:alert(1)", ""},
	}
	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			if got := safeRelativeReturnURL(tc.in); got != tc.want {
				t.Errorf("safeRelativeReturnURL(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestShouldAttemptSessionMint(t *testing.T) {
	tests := []struct {
		name          string
		purpose       passwordreset.Purpose
		status        string
		sessionsWired bool
		want          bool
	}{
		{"invite + ok + wired -> mint", passwordreset.PurposeInvite, "ok", true, true},
		{"reset + ok + wired -> no (reset purpose excluded)", passwordreset.PurposeReset, "ok", true, false},
		{"invite + enrollment_required + wired -> no", passwordreset.PurposeInvite, "enrollment_required", true, false},
		{"invite + ok + not wired -> no", passwordreset.PurposeInvite, "ok", false, false},
		{"reset + enrollment_required + not wired -> no", passwordreset.PurposeReset, "enrollment_required", false, false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := shouldAttemptSessionMint(tc.purpose, tc.status, tc.sessionsWired); got != tc.want {
				t.Errorf("shouldAttemptSessionMint(%q, %q, %v) = %v, want %v",
					tc.purpose, tc.status, tc.sessionsWired, got, tc.want)
			}
		})
	}
}

type fakeSessionMinterEnder struct {
	ended []string
	order []string
}

func (f *fakeSessionMinterEnder) MintSessionToken(context.Context, string, time.Duration) (string, error) {
	f.order = append(f.order, "mint")
	return "new-session-token", nil
}

func (f *fakeSessionMinterEnder) EndSession(_ context.Context, token string) {
	f.ended = append(f.ended, token)
	f.order = append(f.order, "end:"+token)
}

type fakeSessionMinterOnly struct{}

func (fakeSessionMinterOnly) MintSessionToken(context.Context, string, time.Duration) (string, error) {
	return "new-session-token", nil
}

func TestEstablishSessionEndsPriorSessionsBeforeMinting(t *testing.T) {
	t.Run("with prior session cookies", func(t *testing.T) {
		sessions := &fakeSessionMinterEnder{}
		req := httptest.NewRequest(http.MethodPost, "/auth/password-reset/confirm", nil)
		req.AddCookie(&http.Cookie{Name: platformmw.HostSessionCookieName, Value: "old-host"})
		req.AddCookie(&http.Cookie{Name: platformmw.SessionCookieName, Value: "old-plain"})
		rec := httptest.NewRecorder()
		resp := &confirmResponse{Status: "ok"}

		establishSession(rec, req, sessions, false, "prn_1", resp)
		assert.True(t, resp.SessionEstablished)
		assert.Equal(t, []string{"old-host", "old-plain"}, sessions.ended)
		assert.Equal(t, []string{"end:old-host", "end:old-plain", "mint"}, sessions.order)
		require.Len(t, rec.Result().Cookies(), 1)
		assert.Equal(t, "new-session-token", rec.Result().Cookies()[0].Value)
	})

	t.Run("without prior session cookie", func(t *testing.T) {
		sessions := &fakeSessionMinterEnder{}
		req := httptest.NewRequest(http.MethodPost, "/auth/password-reset/confirm", nil)
		rec := httptest.NewRecorder()
		resp := &confirmResponse{Status: "ok"}

		establishSession(rec, req, sessions, false, "prn_1", resp)
		assert.True(t, resp.SessionEstablished)
		assert.Empty(t, sessions.ended)
		assert.Equal(t, []string{"mint"}, sessions.order)
	})

	t.Run("minter without SessionEnder still works", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/auth/password-reset/confirm", nil)
		req.AddCookie(&http.Cookie{Name: platformmw.SessionCookieName, Value: "old"})
		rec := httptest.NewRecorder()
		resp := &confirmResponse{Status: "ok"}

		establishSession(rec, req, fakeSessionMinterOnly{}, false, "prn_1", resp)
		assert.True(t, resp.SessionEstablished)
		require.Len(t, rec.Result().Cookies(), 1)
		assert.Equal(t, "new-session-token", rec.Result().Cookies()[0].Value)
	})
}
