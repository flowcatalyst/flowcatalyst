package processmanager_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pm "github.com/flowcatalyst/flowcatalyst-go/internal/platform/processmanager"
)

func sampleOrderGraph() pm.Graph {
	return pm.Graph{
		SchemaVersion: 1,
		Code:          "acme-int:fulfil:acme-qa-fulfilment",
		Name:          "Acme QA-Hold Fulfilment",
		ScenarioCode:  "fulfil:orders:fulfilment-lifecycle",
		Availability:  pm.AvailabilityClientScoped,
		ClientCodes:   []string{"acme"},
		InitialState:  "awaiting_pick",
		Stages: []pm.StageSpec{
			{Key: "picking", Label: "Picking"},
			{Key: "qa", Label: "QA"},
			{Key: "shipping", Label: "Shipping"},
		},
		States: map[string]pm.StateSpec{
			"awaiting_pick": {
				Stage:   "picking",
				Timeout: &pm.StateTimeoutRef{After: "4h", To: "escalated", Label: "pick SLA 4h"},
			},
			"qa_hold":           {Stage: "qa", Timeout: &pm.StateTimeoutRef{After: "24h", To: "escalated"}},
			"awaiting_delivery": {Stage: "shipping"},
			"escalated":         {Stage: "picking"},
			"completed":         {Terminal: true, Outcome: pm.InstanceCompleted, Stage: "shipping"},
			"cancelled":         {Terminal: true, Outcome: pm.InstanceCancelled},
		},
		Triggers: []pm.TriggerSpec{
			{
				EventType:          "fulfil:orders:order:released",
				From:               []string{pm.FromStart},
				WhenMissing:        pm.WhenMissingStart,
				Correlate:          []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:               pm.TriggerModeFunction,
				AllowedNextStates:  []string{"awaiting_pick"},
				EmitsDispatchCodes: []string{"warehouse:pick-order"},
			},
			{
				EventType:          "warehouse:picking:order:picked",
				From:               []string{"awaiting_pick", "escalated"},
				WhenMissing:        pm.WhenMissingDefer,
				DeferMaxWait:       "10m",
				Correlate:          []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:               pm.TriggerModeFunction,
				AllowedNextStates:  []string{"qa_hold", "awaiting_delivery"},
				EmitsDispatchCodes: []string{"acme-int:request-qa", "shipping:create-label"},
			},
			{
				EventType:   "acme-int:qa:inspection:passed",
				From:        []string{"qa_hold"},
				WhenMissing: pm.WhenMissingDefer,
				Correlate: []pm.CorrelationExtractor{
					{Key: "qa_ticket_id", Path: "$.ticketId"},
					{Key: "order_id", Path: "$.orderId"},
				},
				Mode: pm.TriggerModeDeclarative,
				Transition: &pm.DeclarativeTransition{
					To:       "awaiting_delivery",
					BindKeys: []pm.CorrelationExtractor{{Key: "shipment_ref", Path: "$.shipmentRef"}},
					Dispatch: []pm.DeclarativeJob{{
						Code:         "shipping:create-label",
						MessageGroup: "${keys.order_id}",
						Payload:      map[string]any{"orderId": "${keys.order_id}", "approvedBy": "${event.approvedBy}"},
					}},
				},
			},
			{
				EventType:   "shipping:parcel:delivery:completed",
				From:        []string{"awaiting_delivery"},
				WhenMissing: pm.WhenMissingIgnore,
				Correlate: []pm.CorrelationExtractor{
					{Key: "shipment_ref", Path: "$.shipmentRef"},
					{Key: "order_id", Path: "$.orderId"},
				},
				Mode: pm.TriggerModeDeclarative,
				Transition: &pm.DeclarativeTransition{
					To: "completed",
					Dispatch: []pm.DeclarativeJob{{
						Code:    "fulfil:notify-customer",
						Payload: map[string]any{"orderId": "${keys.order_id}", "status": "DELIVERED"},
					}},
				},
			},
			{
				EventType:          "fulfil:orders:order:cancelled",
				From:               []string{pm.FromAnyActive},
				WhenMissing:        pm.WhenMissingIgnore,
				Correlate:          []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:               pm.TriggerModeFunction,
				AllowedNextStates:  []string{"cancelled"},
				EmitsDispatchCodes: []string{"warehouse:cancel-pick"},
			},
		},
		DispatchTargets: []pm.DispatchTargetSpec{
			{Code: "warehouse:pick-order", Connection: "warehouse-app"},
			{Code: "warehouse:cancel-pick", Connection: "warehouse-app"},
			{Code: "acme-int:request-qa", Function: "acme-int.qa-adapter", Path: "/qa/request", Connection: "acme-qa"},
			{Code: "shipping:create-label", Connection: "shipping-app"},
			{Code: "fulfil:notify-customer", Connection: "fulfil-app"},
		},
	}
}

func TestGraphValidateAndScenarioContract(t *testing.T) {
	g := sampleOrderGraph()
	require.NoError(t, g.Validate())

	sc := pm.Scenario{
		Code:                 "fulfil:orders:fulfilment-lifecycle",
		AllowedDispatchCodes: []string{"warehouse:pick-order", "warehouse:cancel-pick", "shipping:create-label", "fulfil:notify-customer"},
	}
	// acme-int:request-qa is allowed because ownerAppCode is "acme-int".
	require.NoError(t, g.ValidateAgainstScenario(sc, "acme-int"))
	// A different app without permission for acme-int:request-qa is rejected.
	err := g.ValidateAgainstScenario(sc, "other-int")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "acme-int:request-qa")

	// Unreachable state fails validation.
	g.States["orphan"] = pm.StateSpec{}
	err = g.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "unreachable states")
}

func TestMermaidDeterministicAndV12Safe(t *testing.T) {
	g := sampleOrderGraph()
	m1 := pm.GenerateMermaid(g)
	m2 := pm.GenerateMermaid(g)
	assert.Equal(t, m1, m2, "Mermaid generation must be 100% deterministic")
	assert.True(t, strings.HasPrefix(m1, "stateDiagram-v2\n"))
	assert.Contains(t, m1, "[*] --> awaiting_pick")
	assert.Contains(t, m1, "completed --> [*]")
	assert.Contains(t, m1, "cancelled --> [*]")

	// Ensure no transition label contains a raw "->" (Mermaid v12 lexer hazard).
	for line := range strings.SplitSeq(m1, "\n") {
		if _, lbl, ok := strings.Cut(line, " : "); ok {
			assert.NotContains(t, lbl, "->", "Mermaid label must never contain raw '->'")
		}
	}

	flow := pm.GenerateChoreographyMermaid(g, "acme-int")
	assert.True(t, strings.HasPrefix(flow, "flowchart LR\n"))
	assert.Contains(t, flow, "warehouse-app")
	assert.Contains(t, flow, "shipping-app")
}

func TestGuardsAndTemplates(t *testing.T) {
	scope := map[string]any{
		"event": map[string]any{"totalCents": float64(250000), "tier": "VIP"},
		"keys":  map[string]any{"order_id": "ORD-42"},
		"data":  map[string]any{"retries": float64(1)},
	}
	assert.True(t, pm.EvalGuards([]pm.GuardSpec{
		{Path: "$.event.totalCents", Op: "gte", Value: float64(100000)},
		{Path: "$.event.tier", Op: "in", Value: []any{"VIP", "ENTERPRISE"}},
		{Path: "$.keys.order_id", Op: "exists", Value: true},
	}, scope))
	assert.False(t, pm.EvalGuards([]pm.GuardSpec{
		{Path: "$.event.totalCents", Op: "lt", Value: float64(100000)},
	}, scope))

	rendered := pm.RenderTemplate(map[string]any{
		"orderId": "${keys.order_id}",
		"amount":  "${event.totalCents}",
		"summary": "Order ${keys.order_id} (${event.tier})",
	}, scope)
	b, err := json.Marshal(rendered)
	require.NoError(t, err)
	assert.JSONEq(t, `{"orderId":"ORD-42","amount":250000,"summary":"Order ORD-42 (VIP)"}`, string(b))
}

func TestValidateDecisionEnforcesGraph(t *testing.T) {
	g := sampleOrderGraph()
	tr := g.Triggers[1] // warehouse:picking:order:picked
	require.NoError(t, pm.ValidateDecision(g, tr, "awaiting_pick", pm.DecisionResponse{
		Outcome:   pm.OutcomeTransition,
		NextState: "qa_hold",
		BindKeys:  map[string]string{"qa_ticket_id": "QA-1"},
		DispatchJobs: []pm.DecisionJobOutput{
			{Code: "acme-int:request-qa", Payload: json.RawMessage(`{}`)},
		},
	}))
	// Undeclared target state rejected.
	err := pm.ValidateDecision(g, tr, "awaiting_pick", pm.DecisionResponse{
		Outcome:   pm.OutcomeTransition,
		NextState: "completed",
	})
	require.Error(t, err)
	// Undeclared dispatch code rejected.
	err = pm.ValidateDecision(g, tr, "awaiting_pick", pm.DecisionResponse{
		Outcome:   pm.OutcomeTransition,
		NextState: "qa_hold",
		DispatchJobs: []pm.DecisionJobOutput{
			{Code: "rogue:job", Payload: json.RawMessage(`{}`)},
		},
	})
	require.Error(t, err)
}
