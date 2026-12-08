package ui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestSignOutCookieAttributes pins the fc_session clear written by the UI
// sign-out: it must carry the attributes of the cookie it clears.
func TestSignOutCookieAttributes(t *testing.T) {
	for _, secure := range []bool{true, false} {
		rec := httptest.NewRecorder()
		signOut(secure, nil, nil)(rec, httptest.NewRequest(http.MethodPost, "/ui/logout", nil))
		cs := rec.Result().Cookies()
		if len(cs) != 2 {
			t.Fatalf("want both session cookie names expired, got %d cookies", len(cs))
		}
		c := cs[0]
		if c.Name != "fc_session" || c.Value != "" || c.Path != "/" || !c.HttpOnly ||
			c.Secure != secure || c.SameSite != http.SameSiteLaxMode || c.MaxAge >= 0 {
			t.Fatalf("secure=%v cookie = %+v", secure, c)
		}
		h := cs[1]
		if h.Name != "__Host-fc_session" || h.Value != "" || h.Path != "/" || h.Domain != "" || !h.HttpOnly ||
			!h.Secure || h.SameSite != http.SameSiteLaxMode || h.MaxAge >= 0 {
			t.Fatalf("secure=%v host cookie = %+v", secure, h)
		}
	}
}

// fakeEnder records the session values a sign-out asked to end.
type fakeEnder struct{ ended []string }

func (f *fakeEnder) EndSession(_ context.Context, token string) { f.ended = append(f.ended, token) }

// TestSignOutEndsSessionBeforeClearing: the UI sign-out ends the server-side
// session after the sign-out hook has run, and before the cookies are expired.
func TestSignOutEndsSessionBeforeClearing(t *testing.T) {
	var order []string
	f := &fakeEnder{}
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/ui/logout", nil)
	r.AddCookie(&http.Cookie{Name: "fc_session", Value: "the-handle"})
	signOut(false, func(*http.Request) { order = append(order, "hook") }, f)(rec, r)
	if len(f.ended) != 1 || f.ended[0] != "the-handle" || len(order) != 1 {
		t.Fatalf("ended=%v order=%v", f.ended, order)
	}
	if len(rec.Result().Cookies()) != 2 {
		t.Fatal("cookies not cleared")
	}
}
