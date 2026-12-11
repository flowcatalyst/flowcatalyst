//go:build integration

package processmanager_test

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	pm "github.com/flowcatalyst/flowcatalyst-go/internal/platform/processmanager"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

func TestMain(m *testing.M) { testpg.RunMain(m) }

type recordingSink struct {
	mu       sync.Mutex
	jobs     []pm.EmittedJob
	events   []pm.EmittedEvent
	timeouts []pm.ScheduledTimeout
}

func (s *recordingSink) Emit(_ context.Context, _ pgx.Tx, jobs []pm.EmittedJob, events []pm.EmittedEvent, timeout *pm.ScheduledTimeout) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.jobs = append(s.jobs, jobs...)
	s.events = append(s.events, events...)
	if timeout != nil {
		s.timeouts = append(s.timeouts, *timeout)
	}
	return nil
}

type fakeFuncExecutor struct {
	fn func(ctx context.Context, mgr pm.Manager, ver pm.Version, req pm.DecisionRequest) (pm.DecisionResponse, error)
}

func (f fakeFuncExecutor) Execute(ctx context.Context, mgr pm.Manager, ver pm.Version, req pm.DecisionRequest) (pm.DecisionResponse, error) {
	return f.fn(ctx, mgr, ver, req)
}

func standardFulfilmentGraph() pm.Graph {
	return pm.Graph{
		SchemaVersion: 1,
		Code:          "fulfil:orders:standard-fulfilment",
		Name:          "Standard Fulfilment",
		ScenarioCode:  "fulfil:orders:fulfilment-lifecycle",
		Availability:  pm.AvailabilityGlobal,
		InitialState:  "awaiting_pick",
		States: map[string]pm.StateSpec{
			"awaiting_pick":     {Timeout: &pm.StateTimeoutRef{After: "4h", To: "escalated"}},
			"awaiting_delivery": {},
			"escalated":         {},
			"completed":         {Terminal: true, Outcome: pm.InstanceCompleted},
		},
		Triggers: []pm.TriggerSpec{
			{
				EventType:   "fulfil:orders:order:released",
				From:        []string{pm.FromStart},
				WhenMissing: pm.WhenMissingStart,
				Correlate:   []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:        pm.TriggerModeDeclarative,
				Transition: &pm.DeclarativeTransition{
					To: "awaiting_pick",
					Dispatch: []pm.DeclarativeJob{{
						Code:         "warehouse:pick-order",
						MessageGroup: "${keys.order_id}",
						Payload:      map[string]any{"orderId": "${keys.order_id}", "flow": "standard"},
					}},
				},
			},
			{
				EventType:   "warehouse:picking:order:picked",
				From:        []string{"awaiting_pick"},
				WhenMissing: pm.WhenMissingDefer,
				Correlate:   []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:        pm.TriggerModeDeclarative,
				Transition: &pm.DeclarativeTransition{
					To: "awaiting_delivery",
					Dispatch: []pm.DeclarativeJob{{
						Code:    "shipping:create-label",
						Payload: map[string]any{"orderId": "${keys.order_id}"},
					}},
				},
			},
			{
				EventType:   "shipping:parcel:delivery:completed",
				From:        []string{"awaiting_delivery"},
				WhenMissing: pm.WhenMissingIgnore,
				Correlate:   []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:        pm.TriggerModeDeclarative,
				Transition: &pm.DeclarativeTransition{
					To: "completed",
					Dispatch: []pm.DeclarativeJob{{
						Code:    "fulfil:notify-customer",
						Payload: map[string]any{"orderId": "${keys.order_id}"},
					}},
				},
			},
		},
		DispatchTargets: []pm.DispatchTargetSpec{
			{Code: "warehouse:pick-order", Connection: "warehouse-app"},
			{Code: "shipping:create-label", Connection: "shipping-app"},
			{Code: "fulfil:notify-customer", Connection: "fulfil-app"},
		},
	}
}

func TestCoordinatorEndToEnd_ScenariosOverridesDrainingAndDynamicKeys(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := pm.NewRepository(pool)
	sink := &recordingSink{}

	const (
		cltAcme  = "clt_0H8ACME000001"
		cltOther = "clt_0H8OTHR000002"
		appFul   = "app_0H8FULF000001"
		appAcme  = "app_0H8AINT000002"
	)

	// 1. Register Scenario with default manager.
	defCode := "fulfil:orders:standard-fulfilment"
	sc, err := pm.NewScenario("fulfil:orders:fulfilment-lifecycle", appFul, "fulfil", "Fulfilment lifecycle")
	require.NoError(t, err)
	sc.DefaultManagerCode = &defCode
	sc.InputEventTypes = []string{
		"fulfil:orders:order:released",
		"warehouse:picking:order:picked",
		"shipping:parcel:delivery:completed",
	}
	sc.AllowedDispatchCodes = []string{"warehouse:pick-order", "warehouse:cancel-pick", "shipping:create-label", "fulfil:notify-customer"}
	require.NoError(t, repo.UpsertScenario(ctx, sc))

	// 2. Register Default Declarative Manager (GLOBAL).
	stdMgr := &pm.Manager{
		Code:            defCode,
		ApplicationID:   appFul,
		ApplicationCode: "fulfil",
		ApplicationType: "APPLICATION",
		ExecutorKind:    pm.ExecutorDeclarative,
	}
	_, err = repo.RegisterManagerVersion(ctx, stdMgr, standardFulfilmentGraph(), nil)
	require.NoError(t, err)

	// 3. Register Acme Custom JVM Function Manager (CLIENT_SCOPED to cltAcme).
	fnVer := 3
	fnAddr := "acme-int.qa-fulfilment"
	epPath := "/pm/acme-qa-fulfilment"
	acmeMgr := &pm.Manager{
		Code:            "acme-int:fulfil:acme-qa-fulfilment",
		ApplicationID:   appAcme,
		ApplicationCode: "acme-int",
		ApplicationType: "INTEGRATION",
		Availability:    pm.AvailabilityClientScoped,
		ScopedClientIDs: []string{cltAcme},
		ExecutorKind:    pm.ExecutorFunction,
		FunctionAddress: &fnAddr,
		EndpointPath:    &epPath,
	}
	_, err = repo.RegisterManagerVersion(ctx, acmeMgr, sampleOrderGraph(), &fnVer)
	require.NoError(t, err)

	// 4. Verify tenant isolation on Scenario candidates:
	// cltOther sees ONLY Standard; cltAcme sees Standard + Acme Custom.
	otherCands, err := repo.ListScenarioCandidates(ctx, sc.Code, cltOther)
	require.NoError(t, err)
	require.Len(t, otherCands.Candidates, 1)
	assert.Equal(t, defCode, otherCands.Candidates[0].ManagerCode)
	assert.True(t, otherCands.IsDefault)

	// cltOther cannot bind Acme's client-scoped flow.
	_, err = repo.SetScenarioBinding(ctx, cltOther, sc.Code, acmeMgr.Code, "admin")
	require.Error(t, err)

	// cltAcme sees both and binds Acme Custom.
	acmeCands, err := repo.ListScenarioCandidates(ctx, sc.Code, cltAcme)
	require.NoError(t, err)
	require.Len(t, acmeCands.Candidates, 2)

	_, err = repo.SetScenarioBinding(ctx, cltAcme, sc.Code, acmeMgr.Code, "admin@acme")
	require.NoError(t, err)

	// 5. Wire Coordinator with fake JVM Function executor.
	coord := &pm.Coordinator{
		Repo: repo,
		Sink: sink,
		Executor: fakeFuncExecutor{fn: func(_ context.Context, _ pm.Manager, _ pm.Version, req pm.DecisionRequest) (pm.DecisionResponse, error) {
			switch req.Trigger.EventType {
			case "fulfil:orders:order:released":
				var p struct {
					OrderID    string `json:"orderId"`
					TotalCents int64  `json:"totalCents"`
				}
				_ = json.Unmarshal(req.Trigger.Data, &p)
				dataBytes, _ := json.Marshal(map[string]any{"totalCents": p.TotalCents})
				return pm.DecisionResponse{
					Outcome:   pm.OutcomeTransition,
					NextState: "awaiting_pick",
					Data:      dataBytes,
					DispatchJobs: []pm.DecisionJobOutput{{
						Code:         "warehouse:pick-order",
						MessageGroup: p.OrderID,
						Payload:      json.RawMessage(`{"orderId":"` + p.OrderID + `","flow":"acme-custom"}`),
					}},
				}, nil
			case "warehouse:picking:order:picked":
				orderID := req.Instance.Keys["order_id"]
				ticket := "QA-" + orderID
				return pm.DecisionResponse{
					Outcome:   pm.OutcomeTransition,
					NextState: "qa_hold",
					BindKeys:  map[string]string{"qa_ticket_id": ticket},
					DispatchJobs: []pm.DecisionJobOutput{{
						Code:         "acme-int:request-qa",
						MessageGroup: orderID,
						Payload:      json.RawMessage(`{"ticketId":"` + ticket + `"}`),
					}},
				}, nil
			default:
				return pm.DecisionResponse{Outcome: pm.OutcomeNoOp}, nil
			}
		}},
	}

	// 6. Out-of-order picked event arrives before order:released -> DEFER_IF_MISSING!
	deferRes, err := coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID:   "evn_0H8OOO0000001",
		EventType: "warehouse:picking:order:picked",
		ClientID:  cltAcme,
		Data:      json.RawMessage(`{"orderId":"ORD-1"}`),
	})
	require.NoError(t, err)
	assert.Empty(t, deferRes.InstancesAffected)
	assert.Greater(t, deferRes.DeferDelay, time.Duration(0))

	// 7. order:released arrives for cltAcme -> starts ONLY acme-qa-fulfilment (NOT standard!).
	startRes, err := coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID:   "evn_0H8REL0000001",
		EventType: "fulfil:orders:order:released",
		ClientID:  cltAcme,
		Data:      json.RawMessage(`{"orderId":"ORD-1","totalCents":250000}`),
	})
	require.NoError(t, err)
	require.Len(t, startRes.InstancesAffected, 1, "only the bound manager may start an instance")
	instID := startRes.InstancesAffected[0]
	inst, err := repo.FindInstanceByID(ctx, instID)
	require.NoError(t, err)
	assert.Equal(t, acmeMgr.Code, inst.ManagerCode)
	assert.Equal(t, "awaiting_pick", inst.CurrentState)
	require.Len(t, sink.jobs, 1)
	assert.Equal(t, "warehouse:pick-order", sink.jobs[0].Code)

	// 8. Duplicate delivery of evn_0H8REL0000001 -> deduplicated!
	dupRes, err := coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID:   "evn_0H8REL0000001",
		EventType: "fulfil:orders:order:released",
		ClientID:  cltAcme,
		Data:      json.RawMessage(`{"orderId":"ORD-1","totalCents":250000}`),
	})
	require.NoError(t, err)
	assert.Equal(t, 1, dupRes.DuplicateCount)
	assert.Len(t, sink.jobs, 1, "duplicate event must not emit a second DispatchJob")

	// 9. order:picked arrives -> moves to qa_hold, binds qa_ticket_id=QA-ORD-1, emits acme-int:request-qa.
	_, err = coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID:   "evn_0H8PCK0000001",
		EventType: "warehouse:picking:order:picked",
		ClientID:  cltAcme,
		Data:      json.RawMessage(`{"orderId":"ORD-1"}`),
	})
	require.NoError(t, err)
	inst, err = repo.FindInstanceByID(ctx, instID)
	require.NoError(t, err)
	assert.Equal(t, "qa_hold", inst.CurrentState)
	assert.Equal(t, "acme-int:request-qa", sink.jobs[len(sink.jobs)-1].Code)

	// 10. qa:inspection:passed arrives with ONLY ticketId (no orderId!) -> resolves via dynamic correlation!
	_, err = coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID:   "evn_0H8QAP0000001",
		EventType: "acme-int:qa:inspection:passed",
		ClientID:  cltAcme,
		Data:      json.RawMessage(`{"ticketId":"QA-ORD-1","shipmentRef":"SHP-99","approvedBy":"jane"}`),
	})
	require.NoError(t, err)
	inst, err = repo.FindInstanceByID(ctx, instID)
	require.NoError(t, err)
	assert.Equal(t, "awaiting_delivery", inst.CurrentState)
	lastJob := sink.jobs[len(sink.jobs)-1]
	assert.Equal(t, "shipping:create-label", lastJob.Code)
	assert.JSONEq(t, `{"orderId":"ORD-1","approvedBy":"jane"}`, string(lastJob.Payload))

	// 11. Admin switches cltAcme BACK to standard-fulfilment while ORD-1 is still in flight!
	require.NoError(t, repo.ClearScenarioBinding(ctx, cltAcme, sc.Code))

	// Candidate list now reports 1 draining instance on acme-qa-fulfilment!
	candsAfterSwitch, err := repo.ListScenarioCandidates(ctx, sc.Code, cltAcme)
	require.NoError(t, err)
	assert.True(t, candsAfterSwitch.IsDefault)
	require.Len(t, candsAfterSwitch.Draining, 1)
	assert.Equal(t, acmeMgr.Code, candsAfterSwitch.Draining[0].ManagerCode)
	assert.Equal(t, int64(1), candsAfterSwitch.Draining[0].ActiveInstances)

	// New order ORD-2 starts on standard-fulfilment!
	ord2Res, err := coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID:   "evn_0H8REL0000002",
		EventType: "fulfil:orders:order:released",
		ClientID:  cltAcme,
		Data:      json.RawMessage(`{"orderId":"ORD-2"}`),
	})
	require.NoError(t, err)
	require.Len(t, ord2Res.InstancesAffected, 1)
	inst2, err := repo.FindInstanceByID(ctx, ord2Res.InstancesAffected[0])
	require.NoError(t, err)
	assert.Equal(t, stdMgr.Code, inst2.ManagerCode)

	// Old order ORD-1 receives delivery:completed with ONLY shipmentRef -> drains cleanly to COMPLETED!
	_, err = coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID:   "evn_0H8DLV0000001",
		EventType: "shipping:parcel:delivery:completed",
		ClientID:  cltAcme,
		Data:      json.RawMessage(`{"shipmentRef":"SHP-99"}`),
	})
	require.NoError(t, err)
	inst, err = repo.FindInstanceByID(ctx, instID)
	require.NoError(t, err)
	assert.Equal(t, pm.InstanceCompleted, inst.Status)
	assert.Equal(t, "completed", inst.CurrentState)

	// Active correlations for completed ORD-1 are cleaned up!
	corrs, err := repo.ListCorrelationsForInstance(ctx, instID)
	require.NoError(t, err)
	assert.Empty(t, corrs)

	// Transition history captured every step cleanly.
	transitions, err := repo.ListTransitions(ctx, instID)
	require.NoError(t, err)
	assert.Len(t, transitions, 4)
}

func TestCoordinator_JoinBarrierAndTimeout(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	repo := pm.NewRepository(pool)
	sink := &recordingSink{}

	g := pm.Graph{
		SchemaVersion: 1,
		Code:          "orders:fulfil:barrier-demo",
		Name:          "Barrier Demo",
		Availability:  pm.AvailabilityGlobal,
		InitialState:  "awaiting_both",
		States: map[string]pm.StateSpec{
			"awaiting_both": {Timeout: &pm.StateTimeoutRef{After: "2h", To: "escalated"}},
			"ready_to_ship": {},
			"escalated":     {Terminal: true, Outcome: pm.InstanceFailed},
			"shipped":       {Terminal: true, Outcome: pm.InstanceCompleted},
		},
		Triggers: []pm.TriggerSpec{
			{
				EventType:   "orders:sales:order:placed",
				From:        []string{pm.FromStart},
				WhenMissing: pm.WhenMissingStart,
				Correlate:   []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:        pm.TriggerModeDeclarative,
				Transition:  &pm.DeclarativeTransition{To: "awaiting_both"},
			},
			{
				EventType:   "warehouse:picking:order:picked",
				From:        []string{"awaiting_both"},
				WhenMissing: pm.WhenMissingIgnore,
				Correlate:   []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:        pm.TriggerModeDeclarative,
				Transition:  &pm.DeclarativeTransition{To: "awaiting_both", SetFlags: []string{"picked"}},
			},
			{
				EventType:   "billing:payments:order:paid",
				From:        []string{"awaiting_both"},
				WhenMissing: pm.WhenMissingIgnore,
				Correlate:   []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:        pm.TriggerModeDeclarative,
				Transition:  &pm.DeclarativeTransition{To: "awaiting_both", SetFlags: []string{"paid"}},
			},
			{
				EventType:   "shipping:parcel:order:shipped",
				From:        []string{"ready_to_ship"},
				WhenMissing: pm.WhenMissingIgnore,
				Correlate:   []pm.CorrelationExtractor{{Key: "order_id", Path: "$.orderId"}},
				Mode:        pm.TriggerModeDeclarative,
				Transition:  &pm.DeclarativeTransition{To: "shipped"},
			},
		},
		Barriers: []pm.BarrierSpec{{
			State:      "awaiting_both",
			RequireAll: []string{"picked", "paid"},
			To:         "ready_to_ship",
			Dispatch: []pm.DeclarativeJob{{
				Code:    "shipping:dispatch-order",
				Payload: map[string]any{"orderId": "${keys.order_id}"},
			}},
		}},
		DispatchTargets: []pm.DispatchTargetSpec{
			{Code: "shipping:dispatch-order", Connection: "shipping-app"},
		},
	}

	mgr := &pm.Manager{
		Code: g.Code, ApplicationID: "app_0H8BARR000001", ApplicationCode: "orders",
		ApplicationType: "APPLICATION", ExecutorKind: pm.ExecutorDeclarative,
	}
	_, err := repo.RegisterManagerVersion(ctx, mgr, g, nil)
	require.NoError(t, err)

	coord := &pm.Coordinator{Repo: repo, Sink: sink}
	const clt = "clt_0H8BARR000001"

	r1, err := coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID: "evn_0H8B000000001", EventType: "orders:sales:order:placed",
		ClientID: clt, ManagerCode: g.Code, Data: json.RawMessage(`{"orderId":"B-1"}`),
	})
	require.NoError(t, err)
	instID := r1.InstancesAffected[0]

	// First branch arrives (paid) -> still in awaiting_both.
	_, err = coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID: "evn_0H8B000000002", EventType: "billing:payments:order:paid",
		ClientID: clt, ManagerCode: g.Code, Data: json.RawMessage(`{"orderId":"B-1"}`),
	})
	require.NoError(t, err)
	inst, err := repo.FindInstanceByID(ctx, instID)
	require.NoError(t, err)
	assert.Equal(t, "awaiting_both", inst.CurrentState)
	assert.Equal(t, []string{"paid"}, inst.Flags)

	// Second branch arrives (picked) -> barrier fires automatically -> ready_to_ship + dispatch!
	_, err = coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID: "evn_0H8B000000003", EventType: "warehouse:picking:order:picked",
		ClientID: clt, ManagerCode: g.Code, Data: json.RawMessage(`{"orderId":"B-1"}`),
	})
	require.NoError(t, err)
	inst, err = repo.FindInstanceByID(ctx, instID)
	require.NoError(t, err)
	assert.Equal(t, "ready_to_ship", inst.CurrentState)
	require.Len(t, sink.jobs, 1)
	assert.Equal(t, "shipping:dispatch-order", sink.jobs[0].Code)

	// Stale timeout for awaiting_both is safely ignored!
	fired, err := coord.HandleTimeout(ctx, pm.TimeoutTrigger{
		InstanceID: instID, ExpectedState: "awaiting_both", ExpectedVersion: 2,
	})
	require.NoError(t, err)
	assert.False(t, fired)

	// Fresh order B-2 times out in awaiting_both -> moves to escalated (FAILED).
	r2, err := coord.HandleEvent(ctx, pm.IncomingEvent{
		EventID: "evn_0H8B000000004", EventType: "orders:sales:order:placed",
		ClientID: clt, ManagerCode: g.Code, Data: json.RawMessage(`{"orderId":"B-2"}`),
	})
	require.NoError(t, err)
	inst2, err := repo.FindInstanceByID(ctx, r2.InstancesAffected[0])
	require.NoError(t, err)
	fired, err = coord.HandleTimeout(ctx, pm.TimeoutTrigger{
		InstanceID: inst2.ID, ExpectedState: inst2.CurrentState, ExpectedVersion: inst2.StateVersion,
	})
	require.NoError(t, err)
	assert.True(t, fired)
	inst2, err = repo.FindInstanceByID(ctx, inst2.ID)
	require.NoError(t, err)
	assert.Equal(t, pm.InstanceFailed, inst2.Status)
	assert.Equal(t, "escalated", inst2.CurrentState)
}
