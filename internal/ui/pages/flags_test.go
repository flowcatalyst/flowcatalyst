package pages

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	flagops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
)

type stubFlagStore struct {
	flags     []featureflag.Flag
	overrides []featureflag.ClientOverride
	rev       string
}

func (s *stubFlagStore) ListAll(context.Context) ([]featureflag.Flag, error) { return s.flags, nil }
func (s *stubFlagStore) ListByApplication(_ context.Context, appID ids.ApplicationID) ([]featureflag.Flag, error) {
	var out []featureflag.Flag
	for _, f := range s.flags {
		if f.ApplicationID == appID {
			out = append(out, f)
		}
	}
	return out, nil
}

func (s *stubFlagStore) FindByAppAndKey(_ context.Context, appID ids.ApplicationID, key string) (*featureflag.Flag, error) {
	for i := range s.flags {
		if s.flags[i].ApplicationID == appID && s.flags[i].Key == key {
			cp := s.flags[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func (s *stubFlagStore) ListOverridesByFlag(_ context.Context, flagID ids.FeatureFlagID) ([]featureflag.ClientOverride, error) {
	var out []featureflag.ClientOverride
	for _, o := range s.overrides {
		if o.FlagID == flagID {
			out = append(out, o)
		}
	}
	return out, nil
}

func (s *stubFlagStore) ListOverridesByApplication(_ context.Context, appID ids.ApplicationID) ([]featureflag.ClientOverride, error) {
	var out []featureflag.ClientOverride
	for _, o := range s.overrides {
		if o.ApplicationID == appID {
			out = append(out, o)
		}
	}
	return out, nil
}

func (s *stubFlagStore) ListOverridesByClient(_ context.Context, clientID ids.ClientID) ([]featureflag.ClientOverride, error) {
	var out []featureflag.ClientOverride
	for _, o := range s.overrides {
		if o.ClientID == clientID {
			out = append(out, o)
		}
	}
	return out, nil
}

func (s *stubFlagStore) CurrentRevision(context.Context, ids.ApplicationID) (string, error) {
	return s.rev, nil
}

type stubFlagApps struct{ apps []application.Application }

func (s *stubFlagApps) FindByCode(_ context.Context, code string) (*application.Application, error) {
	for i := range s.apps {
		if s.apps[i].Code == code {
			cp := s.apps[i]
			return &cp, nil
		}
	}
	return nil, nil
}

func (s *stubFlagApps) FindWithFilters(context.Context, *string, *string) ([]application.Application, error) {
	return s.apps, nil
}

type stubFlagClients struct{ clients []client.Client }

func (s *stubFlagClients) FindAll(context.Context) ([]client.Client, error) { return s.clients, nil }

func (s *stubFlagClients) FindByID(_ context.Context, id string) (*client.Client, error) {
	for i := range s.clients {
		if string(s.clients[i].ID) == id {
			cp := s.clients[i]
			return &cp, nil
		}
	}
	return nil, nil
}

type stubFlagOps struct {
	lastUpdate   *flagops.UpdateFlagCommand
	lastOverride *flagops.SetClientOverrideCommand
	lastDeleteOv *flagops.DeleteClientOverrideCommand
	lastOrphan   *flagops.DeleteOrphanFlagCommand
}

func (o *stubFlagOps) Update(_ context.Context, cmd flagops.UpdateFlagCommand) error {
	o.lastUpdate = &cmd
	return nil
}

func (o *stubFlagOps) SetClientOverride(_ context.Context, cmd flagops.SetClientOverrideCommand) error {
	o.lastOverride = &cmd
	return nil
}

func (o *stubFlagOps) DeleteClientOverride(_ context.Context, cmd flagops.DeleteClientOverrideCommand) error {
	o.lastDeleteOv = &cmd
	return nil
}

func (o *stubFlagOps) DeleteOrphan(_ context.Context, cmd flagops.DeleteOrphanFlagCommand) error {
	o.lastOrphan = &cmd
	return nil
}

type stubFlagConfigs struct {
	configs []application.ClientConfig
}

func (s *stubFlagConfigs) FindByClient(_ context.Context, clientID string) ([]application.ClientConfig, error) {
	var out []application.ClientConfig
	for _, c := range s.configs {
		if string(c.ClientID) == clientID {
			out = append(out, c)
		}
	}
	return out, nil
}

func TestFeatureFlagsUIPagesAndSimulator(t *testing.T) {
	appID := ids.NewApplicationID()
	cltID := ids.NewClientID()
	suspendedCltID := ids.NewClientID()
	disabledCltID := ids.NewClientID()
	fl, err := featureflag.NewFlag(appID, "locating.enabled", featureflag.ValueBool, nil, false)
	require.NoError(t, err)
	fl.Description = "Enable locating"
	fl.ReviewAfter = "2026-01-01"
	fl.Governance = featureflag.GovernanceClientManaged

	ov := featureflag.NewClientOverride(fl, cltID)
	ov.Value = true
	ov.Locked = true

	ovSuspended := featureflag.NewClientOverride(fl, suspendedCltID)
	ovSuspended.Value = true

	ovDisabled := featureflag.NewClientOverride(fl, disabledCltID)
	ovDisabled.Value = true

	store := &stubFlagStore{
		flags:     []featureflag.Flag{*fl},
		overrides: []featureflag.ClientOverride{*ov, *ovSuspended, *ovDisabled},
		rev:       "3",
	}
	ops := &stubFlagOps{}
	page := &FeatureFlagsPage{
		Store: store,
		Ops:   ops,
		Apps:  &stubFlagApps{apps: []application.Application{{ID: appID, Code: "orders", Name: "Orders", Active: true}}},
		Clients: &stubFlagClients{clients: []client.Client{
			{ID: cltID, Identifier: "acme", Name: "Acme Logistics", Status: client.StatusActive},
			{ID: suspendedCltID, Identifier: "suspended-co", Name: "Suspended Co", Status: client.StatusSuspended},
			{ID: disabledCltID, Identifier: "disabled-co", Name: "Disabled Co", Status: client.StatusActive},
		}},
		Configs: &stubFlagConfigs{configs: []application.ClientConfig{
			{ApplicationID: appID, ClientID: cltID, Enabled: true},
			{ApplicationID: appID, ClientID: suspendedCltID, Enabled: true},
			{ApplicationID: appID, ClientID: disabledCltID, Enabled: false},
		}},
		Now:   func() time.Time { return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC) },
		Shell: &shell.Shell{Flashes: FlashMessages},
	}

	r := chi.NewRouter()
	page.Mount(r)

	admin := &auth.AuthContext{
		PrincipalID:     "prn_ui_admin",
		Scope:           auth.ScopeAnchor,
		AllApplications: true,
		Permissions:     []string{"platform:admin:flags:view", "platform:admin:flags:manage"},
	}

	// List page renders flag, past-review badge, and Kill action.
	req := httptest.NewRequest(http.MethodGet, "/flags?state=past-review", nil)
	req = req.WithContext(auth.WithContext(req.Context(), admin))
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "locating.enabled")
	assert.Contains(t, rec.Body.String(), "Past review 2026-01-01")

	// Detail page renders Master Kill Switch, Global Default, Per-Client Overrides, Rules, Simulator.
	req2 := httptest.NewRequest(http.MethodGet, "/flags/orders/locating.enabled", nil)
	req2 = req2.WithContext(auth.WithContext(req2.Context(), admin))
	rec2 := httptest.NewRecorder()
	r.ServeHTTP(rec2, req2)
	assert.Equal(t, http.StatusOK, rec2.Code)
	body := rec2.Body.String()
	assert.Contains(t, body, "Master Kill Switch")
	assert.Contains(t, body, "Global Default")
	assert.Contains(t, body, "Per-Client Overrides")
	assert.Contains(t, body, "Acme Logistics")
	assert.Contains(t, body, "Evaluate Simulator")

	// Quick kill toggle invokes Ops.Update in-process.
	form := url.Values{"killed": {"true"}, "return": {"list"}}
	req3 := httptest.NewRequest(http.MethodPost, "/flags/orders/locating.enabled/kill", strings.NewReader(form.Encode()))
	req3.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req3 = req3.WithContext(auth.WithContext(req3.Context(), admin))
	rec3 := httptest.NewRecorder()
	r.ServeHTTP(rec3, req3)
	assert.Equal(t, http.StatusSeeOther, rec3.Code)
	require.NotNil(t, ops.lastUpdate)
	require.NotNil(t, ops.lastUpdate.Killed)
	assert.True(t, *ops.lastUpdate.Killed)

	// Evaluate simulator matches active+enabled client override by client identifier ("acme") -> true / CLIENT_OVERRIDE.
	simForm := url.Values{"client": {"acme"}}
	req4 := httptest.NewRequest(http.MethodPost, "/flags/orders/locating.enabled/simulate", strings.NewReader(simForm.Encode()))
	req4.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req4 = req4.WithContext(auth.WithContext(req4.Context(), admin))
	rec4 := httptest.NewRecorder()
	r.ServeHTTP(rec4, req4)
	assert.Equal(t, http.StatusOK, rec4.Code)
	assert.Contains(t, rec4.Body.String(), "CLIENT_OVERRIDE")

	// Simulator excludes suspended clients and disabled app_client_configs (matching BuildSnapshot).
	for _, excluded := range []string{"suspended-co", "disabled-co"} {
		sf := url.Values{"client": {excluded}}
		reqEx := httptest.NewRequest(http.MethodPost, "/flags/orders/locating.enabled/simulate", strings.NewReader(sf.Encode()))
		reqEx.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		reqEx = reqEx.WithContext(auth.WithContext(reqEx.Context(), admin))
		recEx := httptest.NewRecorder()
		r.ServeHTTP(recEx, reqEx)
		assert.Equal(t, http.StatusOK, recEx.Code, "excluded=%s", excluded)
		assert.Contains(t, recEx.Body.String(), "CODE_DEFAULT", "excluded=%s", excluded)
		assert.NotContains(t, recEx.Body.String(), "CLIENT_OVERRIDE", "excluded=%s", excluded)
	}

	// Client override mutation handlers reject malformed or unknown clientId.
	badForm := url.Values{"clientId": {"not-a-valid-client-id"}, "value": {"true"}}
	reqBad := httptest.NewRequest(http.MethodPost, "/flags/orders/locating.enabled/clients", strings.NewReader(badForm.Encode()))
	reqBad.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqBad = reqBad.WithContext(auth.WithContext(reqBad.Context(), admin))
	recBad := httptest.NewRecorder()
	r.ServeHTTP(recBad, reqBad)
	assert.Equal(t, http.StatusUnprocessableEntity, recBad.Code)
	assert.Nil(t, ops.lastOverride)

	unknownID := string(ids.NewClientID())
	reqUnknownLock := httptest.NewRequest(http.MethodPost, "/flags/orders/locating.enabled/clients/"+unknownID+"/lock", strings.NewReader("locked=true"))
	reqUnknownLock.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqUnknownLock = reqUnknownLock.WithContext(auth.WithContext(reqUnknownLock.Context(), admin))
	recUnknownLock := httptest.NewRecorder()
	r.ServeHTTP(recUnknownLock, reqUnknownLock)
	assert.Equal(t, http.StatusUnprocessableEntity, recUnknownLock.Code)
	assert.Nil(t, ops.lastOverride)

	reqUnknownDel := httptest.NewRequest(http.MethodPost, "/flags/orders/locating.enabled/clients/bad-id/delete", nil)
	reqUnknownDel.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	reqUnknownDel = reqUnknownDel.WithContext(auth.WithContext(reqUnknownDel.Context(), admin))
	recUnknownDel := httptest.NewRecorder()
	r.ServeHTTP(recUnknownDel, reqUnknownDel)
	assert.Equal(t, http.StatusUnprocessableEntity, recUnknownDel.Code)
	assert.Nil(t, ops.lastDeleteOv)

	// Unauthorized client-scope user gets 403.
	noPerm := &auth.AuthContext{PrincipalID: "prn_nope", Scope: auth.ScopeClient}
	req5 := httptest.NewRequest(http.MethodGet, "/flags", nil)
	req5 = req5.WithContext(auth.WithContext(req5.Context(), noPerm))
	rec5 := httptest.NewRecorder()
	r.ServeHTTP(rec5, req5)
	assert.Equal(t, http.StatusForbidden, rec5.Code)
}
