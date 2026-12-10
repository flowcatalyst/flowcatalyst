package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/apiroute"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httpcompat"
)

type stubAppLookup struct {
	apps map[string]*application.Application
}

func (s *stubAppLookup) FindByCode(_ context.Context, code string) (*application.Application, error) {
	return s.apps[code], nil
}

func (s *stubAppLookup) FindWithFilters(context.Context, *string, *string) ([]application.Application, error) {
	out := make([]application.Application, 0, len(s.apps))
	for _, a := range s.apps {
		out = append(out, *a)
	}
	return out, nil
}

func TestWatchStreamCapRejects429AndReleasesOnDisconnect(t *testing.T) {
	httpcompat.Init()

	appA := &application.Application{ID: ids.NewApplicationID(), Code: "orders", Name: "Orders", Active: true}
	appB := &application.Application{ID: ids.NewApplicationID(), Code: "billing", Name: "Billing", Active: true}

	state := &State{
		Apps:                  &stubAppLookup{apps: map[string]*application.Application{"orders": appA, "billing": appB}},
		MaxWatchStreams:       2,
		MaxWatchStreamsPerApp: 1,
	}

	r := chi.NewRouter()
	r.Use(func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			ac := &auth.AuthContext{
				PrincipalID:     "prn_watch_test",
				PrincipalType:   auth.PrincipalTypeService,
				Scope:           auth.ScopeAnchor,
				AllApplications: true,
				Permissions:     []string{"platform:application-service:flags:read"},
			}
			next.ServeHTTP(w, req.WithContext(auth.WithContext(req.Context(), ac)))
		})
	})
	humaAPI := humachi.New(r, apiroute.PlatformAPIConfig("Test", "dev"))
	Register(humaAPI, state)

	// Occupy the single per-app slot for appA.
	releaseA, ok := state.acquireWatchSlot(appA.ID)
	require.True(t, ok)

	// Excess stream for appA must be rejected with 429 before upgrading to SSE.
	req := httptest.NewRequest(http.MethodGet, "/api/applications/orders/flags/watch", nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	var errEnv struct {
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &errEnv))
	assert.Equal(t, "TOO_MANY_STREAMS", errEnv.Error)

	// Occupy the 2nd global slot with appB; now global cap (2) is full.
	releaseB, ok := state.acquireWatchSlot(appB.ID)
	require.True(t, ok)

	reqB := httptest.NewRequest(http.MethodGet, "/api/applications/billing/flags/watch", nil)
	recB := httptest.NewRecorder()
	r.ServeHTTP(recB, reqB)
	assert.Equal(t, http.StatusTooManyRequests, recB.Code)

	// Releasing appA's slot frees both per-app and global capacity (idempotent release).
	releaseA()
	releaseA()

	releaseA2, ok := state.acquireWatchSlot(appA.ID)
	require.True(t, ok)
	releaseA2()
	releaseB()
}
