//go:build integration

package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pm "github.com/flowcatalyst/flowcatalyst-go/internal/platform/processmanager"
	pmapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/processmanager/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

func anchorCtx(req *http.Request) *http.Request {
	ac := &auth.AuthContext{
		PrincipalID: "prn_0H8ADMIN00001",
		Scope:       auth.ScopeAnchor,
		Permissions: []string{
			"platform:messaging:process:view",
			"platform:messaging:process:create",
			"platform:messaging:process:update",
			"platform:messaging:process:sync",
		},
	}
	return req.WithContext(auth.WithContext(req.Context(), ac))
}

func TestProcessManagerAPI_ScenarioRegisterBindDeliverAndInspect(t *testing.T) {
	pool := testpg.Pool(t)
	repo := pm.NewRepository(pool)
	coord := &pm.Coordinator{Repo: repo}
	r := chi.NewRouter()
	pmapi.RegisterRoutes(r, &pmapi.State{Repo: repo, Coordinator: coord})

	do := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.NewEncoder(&buf).Encode(body))
		}
		req := anchorCtx(httptest.NewRequest(method, path, &buf))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, req)
		return rec
	}

	// 1. Sync a Scenario for app "orders".
	rec := do(http.MethodPost, "/api/applications/orders/process-scenarios/sync", map[string]any{
		"scenarios": []map[string]any{{
			"code":                 "orders:sales:order-to-cash",
			"name":                 "Order to cash",
			"inputEventTypes":      []string{"orders:sales:order:placed", "billing:payments:order:paid"},
			"allowedDispatchCodes": []string{"billing:charge-card"},
			"defaultManagerCode":   "orders:sales:default-o2c",
		}},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	// 2. Register a declarative Process Manager for that scenario.
	rec = do(http.MethodPost, "/api/process-managers", map[string]any{
		"executorKind": "DECLARATIVE",
		"graph": map[string]any{
			"schemaVersion": 1,
			"code":          "orders:sales:default-o2c",
			"name":          "Default Order to Cash",
			"scenarioCode":  "orders:sales:order-to-cash",
			"initialState":  "awaiting_payment",
			"states": map[string]any{
				"awaiting_payment": map[string]any{},
				"completed":        map[string]any{"terminal": true, "outcome": "COMPLETED"},
			},
			"triggers": []map[string]any{
				{
					"eventType":   "orders:sales:order:placed",
					"from":        []string{"*"},
					"whenMissing": "START_IF_MISSING",
					"correlate":   []map[string]any{{"key": "order_id", "path": "$.orderId"}},
					"mode":        "DECLARATIVE",
					"transition": map[string]any{
						"to":      "awaiting_payment",
						"setData": map[string]any{"secretNote": "do-not-leak"},
						"dispatch": []map[string]any{{
							"code":    "billing:charge-card",
							"payload": map[string]any{"orderId": "${keys.order_id}"},
						}},
					},
				},
				{
					"eventType":   "billing:payments:order:paid",
					"from":        []string{"awaiting_payment"},
					"whenMissing": "IGNORE_IF_MISSING",
					"correlate":   []map[string]any{{"key": "order_id", "path": "$.orderId"}},
					"mode":        "DECLARATIVE",
					"transition":  map[string]any{"to": "completed"},
				},
			},
			"dispatchTargets": []map[string]any{{"code": "billing:charge-card", "connection": "billing-app"}},
		},
	})
	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	// Verify msg_processes catalog received the generated Mermaid diagram!
	var mermaidBody string
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT body FROM msg_processes WHERE code = 'orders:sales:default-o2c'`).Scan(&mermaidBody))
	assert.Contains(t, mermaidBody, "stateDiagram-v2")

	// 3. Query Scenario candidates for client clt_0H8API0000001.
	const clt = "clt_0H8API0000001"
	rec = do(http.MethodGet, "/api/process-managers/scenarios/orders:sales:order-to-cash/candidates?clientId="+clt, nil)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var candResp pm.ScenarioCandidatesResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &candResp))
	require.Len(t, candResp.Candidates, 1)
	assert.Equal(t, "orders:sales:default-o2c", candResp.ActiveCode)
	assert.True(t, candResp.IsDefault)

	// 4. Deliver starting event via API.
	rec = do(http.MethodPost, "/api/process-managers/deliver", map[string]any{
		"eventId":   "evn_0H8API0000001",
		"eventType": "orders:sales:order:placed",
		"clientId":  clt,
		"data":      map[string]any{"orderId": "ORD-API-1"},
	})
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
	var delivRes pm.HandleResult
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &delivRes))
	require.Len(t, delivRes.InstancesAffected, 1)
	instID := delivRes.InstancesAffected[0]

	// 5. Inspect instance: default response redacts Data; includePayload=true reveals with Cache-Control: no-store.
	rec = do(http.MethodGet, "/api/process-managers/instances/"+instID, nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.NotContains(t, rec.Body.String(), "do-not-leak")

	rec = do(http.MethodGet, "/api/process-managers/instances/"+instID+"?includePayload=true", nil)
	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, "no-store", rec.Header().Get("Cache-Control"))
	assert.Contains(t, rec.Body.String(), "do-not-leak")
}
