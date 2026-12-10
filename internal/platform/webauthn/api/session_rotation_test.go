package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	platformmw "github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/middleware"
)

type fakeSessionEnder struct {
	ended []string
}

func (f *fakeSessionEnder) EndSession(_ context.Context, token string) {
	f.ended = append(f.ended, token)
}

func TestEndPriorSessions(t *testing.T) {
	t.Run("ends both host and legacy session cookies", func(t *testing.T) {
		ender := &fakeSessionEnder{}
		endPriorSessions(context.Background(), platformmw.HostSessionCookieName+"=old-host; other=ignored; "+platformmw.SessionCookieName+"=old-plain", ender)
		assert.Equal(t, []string{"old-host", "old-plain"}, ender.ended)
	})

	t.Run("no-op when cookie header empty or ender nil", func(t *testing.T) {
		ender := &fakeSessionEnder{}
		endPriorSessions(context.Background(), "", ender)
		assert.Empty(t, ender.ended)

		// Must not panic when ender is nil.
		endPriorSessions(context.Background(), platformmw.SessionCookieName+"=tok", nil)
	})

	t.Run("huma binds hidden Cookie header on authenticateCompleteInput", func(t *testing.T) {
		r := chi.NewRouter()
		api := humachi.New(r, huma.DefaultConfig("test", "1"))
		ender := &fakeSessionEnder{}
		huma.Register(api, huma.Operation{
			OperationID: "testAuthComplete",
			Method:      http.MethodPost,
			Path:        "/auth/webauthn/authenticate/complete",
		}, func(ctx context.Context, in *authenticateCompleteInput) (*struct{}, error) {
			endPriorSessions(ctx, in.Cookie, ender)
			return &struct{}{}, nil
		})

		req := httptest.NewRequest(http.MethodPost, "/auth/webauthn/authenticate/complete", strings.NewReader(`{"stateId":"s1","credential":{}}`))
		req.Header.Set("Content-Type", "application/json")
		req.AddCookie(&http.Cookie{Name: platformmw.HostSessionCookieName, Value: "prior-host"})
		req.AddCookie(&http.Cookie{Name: platformmw.SessionCookieName, Value: "prior-plain"})
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)

		require.Equal(t, http.StatusNoContent, rec.Code, rec.Body.String())
		assert.Equal(t, []string{"prior-host", "prior-plain"}, ender.ended)

		// Without any cookie it still succeeds cleanly.
		ender.ended = nil
		reqNoCookie := httptest.NewRequest(http.MethodPost, "/auth/webauthn/authenticate/complete", strings.NewReader(`{"stateId":"s1","credential":{}}`))
		reqNoCookie.Header.Set("Content-Type", "application/json")
		recNoCookie := httptest.NewRecorder()
		r.ServeHTTP(recNoCookie, reqNoCookie)

		require.Equal(t, http.StatusNoContent, recNoCookie.Code, recNoCookie.Body.String())
		assert.Empty(t, ender.ended)
	})
}
