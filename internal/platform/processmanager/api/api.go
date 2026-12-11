// Package api exposes the HTTP REST API for Process Managers, Scenarios,
// per-client Scenario Bindings, and Process Instances.
package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/processmanager"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
)

// State bundles dependencies for the Process Manager HTTP routes.
type State struct {
	Repo        *processmanager.Repository
	Coordinator *processmanager.Coordinator
	Apps        *application.Repository
}

// RegisterRoutes mounts the Process Manager, Scenario, Binding, and Instance endpoints.
func RegisterRoutes(r chi.Router, s *State) {
	if s == nil || s.Repo == nil {
		return
	}
	r.Route("/api/process-managers", func(r chi.Router) {
		r.Get("/scenarios", s.listScenarios)
		r.Post("/scenarios", s.upsertScenario)
		r.Get("/scenarios/{code}/candidates", s.listScenarioCandidates)

		r.Get("/", s.listManagers)
		r.Post("/", s.registerManager)

		r.Get("/instances", s.listInstances)
		r.Get("/instances/{id}", s.getInstance)
		r.Post("/instances/{id}/cancel", s.cancelInstance)

		r.Post("/deliver", s.deliverEvent)
		r.Post("/timeout", s.fireTimeout)
	})
	r.Post("/api/applications/{appCode}/process-scenarios/sync", s.syncAppScenarios)
	r.Put("/api/clients/{clientId}/process-scenarios/{code}", s.setScenarioBinding)
	r.Delete("/api/clients/{clientId}/process-scenarios/{code}", s.clearScenarioBinding)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, status int, code, msg string) {
	writeJSON(w, status, map[string]string{"code": code, "message": msg})
}

func (s *State) listScenarios(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanReadProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	items, err := s.Repo.ListScenarios(r.Context(), r.URL.Query().Get("application"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if items == nil {
		items = []processmanager.Scenario{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type upsertScenarioReq struct {
	Code                 string   `json:"code"`
	ApplicationID        string   `json:"applicationId,omitempty"`
	ApplicationCode      string   `json:"applicationCode,omitempty"`
	Name                 string   `json:"name"`
	Description          *string  `json:"description,omitempty"`
	InputEventTypes      []string `json:"inputEventTypes"`
	AllowedDispatchCodes []string `json:"allowedDispatchCodes"`
	DefaultManagerCode   *string  `json:"defaultManagerCode,omitempty"`
}

func (s *State) upsertScenario(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanWriteProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	var req upsertScenarioReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	appID := req.ApplicationID
	appCode := req.ApplicationCode
	if appCode == "" {
		appCode = strings.SplitN(req.Code, ":", 2)[0]
	}
	if appID == "" && s.Apps != nil {
		if app, err := s.Apps.FindByCode(r.Context(), appCode); err == nil && app != nil {
			appID = string(app.ID)
		}
	}
	sc, err := processmanager.NewScenario(req.Code, appID, appCode, req.Name)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_SCENARIO", err.Error())
		return
	}
	sc.Description = req.Description
	sc.InputEventTypes = req.InputEventTypes
	sc.AllowedDispatchCodes = req.AllowedDispatchCodes
	sc.DefaultManagerCode = req.DefaultManagerCode
	sc.Source = processmanager.SourceAPI
	if err := s.Repo.UpsertScenario(r.Context(), sc); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, sc)
}

func (s *State) syncAppScenarios(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanSyncProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	appCode := chi.URLParam(r, "appCode")
	var body struct {
		Scenarios []upsertScenarioReq `json:"scenarios"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	var appID string
	if s.Apps != nil {
		if app, err := s.Apps.FindByCode(r.Context(), appCode); err == nil && app != nil {
			appID = string(app.ID)
		}
	}
	synced := make([]processmanager.Scenario, 0, len(body.Scenarios))
	for _, item := range body.Scenarios {
		sc, err := processmanager.NewScenario(item.Code, appID, appCode, item.Name)
		if err != nil {
			writeErr(w, http.StatusBadRequest, "INVALID_SCENARIO", err.Error())
			return
		}
		sc.Description = item.Description
		sc.InputEventTypes = item.InputEventTypes
		sc.AllowedDispatchCodes = item.AllowedDispatchCodes
		sc.DefaultManagerCode = item.DefaultManagerCode
		sc.Source = processmanager.SourceCode
		if err := s.Repo.UpsertScenario(r.Context(), sc); err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
			return
		}
		synced = append(synced, *sc)
	}
	writeJSON(w, http.StatusOK, map[string]any{"synced": len(synced), "items": synced})
}

func (s *State) listScenarioCandidates(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanReadProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	code := chi.URLParam(r, "code")
	clientID := strings.TrimSpace(r.URL.Query().Get("clientId"))
	if clientID == "" {
		writeErr(w, http.StatusBadRequest, "CLIENT_ID_REQUIRED", "clientId query parameter is required")
		return
	}
	if !ac.CanAccessClient(clientID) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "no access to client "+clientID)
		return
	}
	resp, err := s.Repo.ListScenarioCandidates(r.Context(), code, clientID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if resp == nil {
		writeErr(w, http.StatusNotFound, "SCENARIO_NOT_FOUND", "scenario not found")
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *State) setScenarioBinding(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanWriteProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	clientID := chi.URLParam(r, "clientId")
	code := chi.URLParam(r, "code")
	if !ac.CanAccessClient(clientID) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "no access to client "+clientID)
		return
	}
	var body struct {
		ManagerCode string `json:"managerCode"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.ManagerCode) == "" {
		writeErr(w, http.StatusBadRequest, "INVALID_REQUEST", "managerCode is required")
		return
	}
	binding, err := s.Repo.SetScenarioBinding(r.Context(), clientID, code, body.ManagerCode, ac.PrincipalID)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "BINDING_FAILED", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, binding)
}

func (s *State) clearScenarioBinding(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanWriteProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	clientID := chi.URLParam(r, "clientId")
	code := chi.URLParam(r, "code")
	if !ac.CanAccessClient(clientID) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "no access to client "+clientID)
		return
	}
	if err := s.Repo.ClearScenarioBinding(r.Context(), clientID, code); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *State) listManagers(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanReadProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	items, err := s.Repo.ListManagers(r.Context(), r.URL.Query().Get("application"), r.URL.Query().Get("scenario"))
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if items == nil {
		items = []processmanager.Manager{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

type registerManagerReq struct {
	ApplicationID   string                      `json:"applicationId,omitempty"`
	ApplicationCode string                      `json:"applicationCode,omitempty"`
	ApplicationType string                      `json:"applicationType,omitempty"`
	ExecutorKind    processmanager.ExecutorKind `json:"executorKind"`
	ScopedClientIDs []string                    `json:"scopedClientIds,omitempty"`
	EndpointPath    *string                     `json:"endpointPath,omitempty"`
	ConnectionCode  *string                     `json:"connectionCode,omitempty"`
	Graph           processmanager.Graph        `json:"graph"`
}

func (s *State) registerManager(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanWriteProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	var req registerManagerReq
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	req.Graph.Normalize()
	if err := req.Graph.Validate(); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_GRAPH", err.Error())
		return
	}
	appCode := req.ApplicationCode
	if appCode == "" {
		appCode = strings.SplitN(req.Graph.Code, ":", 2)[0]
	}
	appID := req.ApplicationID
	appType := req.ApplicationType
	if appID == "" && s.Apps != nil {
		if app, err := s.Apps.FindByCode(r.Context(), appCode); err == nil && app != nil {
			appID = string(app.ID)
			if appType == "" {
				appType = string(app.Type)
			}
		}
	}
	if appType == "" {
		appType = "APPLICATION"
	}
	if req.Graph.ScenarioCode != "" {
		sc, err := s.Repo.FindScenarioByCode(r.Context(), req.Graph.ScenarioCode)
		if err != nil {
			writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
			return
		}
		if sc != nil {
			if err := req.Graph.ValidateAgainstScenario(*sc, appCode); err != nil {
				writeErr(w, http.StatusBadRequest, "SCENARIO_CONTRACT_VIOLATION", err.Error())
				return
			}
		}
	}
	execKind := req.ExecutorKind
	if execKind == "" {
		execKind = processmanager.ExecutorDeclarative
	}
	mgr := &processmanager.Manager{
		Code:            req.Graph.Code,
		ApplicationID:   appID,
		ApplicationCode: appCode,
		ApplicationType: appType,
		Availability:    req.Graph.Availability,
		ScopedClientIDs: req.ScopedClientIDs,
		ExecutorKind:    execKind,
		EndpointPath:    req.EndpointPath,
		ConnectionCode:  req.ConnectionCode,
		Name:            req.Graph.Name,
	}
	tx, err := s.Repo.Pool().Begin(r.Context())
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	defer func() { _ = tx.Rollback(r.Context()) }()
	ver, err := s.Repo.RegisterManagerVersionTx(r.Context(), tx, mgr, req.Graph, nil)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "REGISTER_FAILED", err.Error())
		return
	}
	if err := processmanager.SyncProcessCatalogTx(r.Context(), tx, *mgr, *ver); err != nil {
		writeErr(w, http.StatusInternalServerError, "CATALOG_SYNC_FAILED", err.Error())
		return
	}
	if err := tx.Commit(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"manager": mgr, "version": ver})
}

func (s *State) listInstances(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanReadProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	q := r.URL.Query()
	clientID := q.Get("clientId")
	if clientID != "" && !ac.CanAccessClient(clientID) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "no access to client "+clientID)
		return
	}
	if !ac.IsAnchor() && clientID == "" {
		if len(ac.Clients) == 1 {
			clientID = ac.Clients[0]
		} else {
			writeErr(w, http.StatusBadRequest, "CLIENT_ID_REQUIRED", "clientId is required for non-anchor callers")
			return
		}
	}
	var st processmanager.InstanceStatus
	if rawSt := q.Get("status"); rawSt != "" {
		parsed, ok := processmanager.ParseInstanceStatus(rawSt)
		if !ok {
			writeErr(w, http.StatusBadRequest, "INVALID_STATUS", "unknown status "+rawSt)
			return
		}
		st = parsed
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	offset, _ := strconv.Atoi(q.Get("offset"))
	items, total, err := s.Repo.ListInstances(r.Context(), processmanager.InstanceFilter{
		ClientID:       clientID,
		ManagerCode:    q.Get("managerCode"),
		ScenarioCode:   q.Get("scenarioCode"),
		Status:         st,
		CorrelationKey: q.Get("correlationKey"),
		Limit:          limit,
		Offset:         offset,
	})
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	redacted := make([]processmanager.Instance, len(items))
	for i, inst := range items {
		redacted[i] = inst.Redacted()
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": redacted, "total": total})
}

func (s *State) getInstance(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanReadProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	id := chi.URLParam(r, "id")
	inst, err := s.Repo.FindInstanceByID(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if inst == nil {
		writeErr(w, http.StatusNotFound, "INSTANCE_NOT_FOUND", "process instance not found")
		return
	}
	if !ac.CanAccessClient(inst.ClientID) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "no access to client")
		return
	}
	includePayload := r.URL.Query().Get("includePayload") == "true"
	out := *inst
	if includePayload {
		if err := auth.CanWriteProcesses(ac); err != nil {
			writeErr(w, http.StatusForbidden, "PAYLOAD_FORBIDDEN", "elevated process permission required to reveal payloads")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
	} else {
		out = inst.Redacted()
	}
	transitions, err := s.Repo.ListTransitions(r.Context(), inst.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	corrs, err := s.Repo.ListCorrelationsForInstance(r.Context(), inst.ID)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	mermaid := ""
	if ver, err := s.Repo.GetVersion(r.Context(), inst.ManagerID, inst.ManagerVersion); err == nil && ver != nil {
		mermaid = ver.Mermaid
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"instance":     out,
		"correlations": corrs,
		"transitions":  transitions,
		"mermaid":      mermaid,
	})
}

func (s *State) cancelInstance(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanWriteProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	id := chi.URLParam(r, "id")
	inst, err := s.Repo.FindInstanceByID(r.Context(), id)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	if inst == nil {
		writeErr(w, http.StatusNotFound, "INSTANCE_NOT_FOUND", "process instance not found")
		return
	}
	if !ac.CanAccessClient(inst.ClientID) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "no access to client")
		return
	}
	var body struct {
		Reason string `json:"reason"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	if err := s.Coordinator.CancelInstance(r.Context(), id, ac.PrincipalID, body.Reason); err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *State) deliverEvent(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanWriteProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	var ev processmanager.IncomingEvent
	if err := json.NewDecoder(r.Body).Decode(&ev); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	if !ac.CanAccessClient(ev.ClientID) {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", "no access to client")
		return
	}
	if ev.ActorID == "" {
		ev.ActorID = ac.PrincipalID
	}
	res, err := s.Coordinator.HandleEvent(r.Context(), ev)
	if err != nil {
		writeErr(w, http.StatusBadRequest, "DELIVER_FAILED", err.Error())
		return
	}
	if res.DeferDelay > 0 && len(res.InstancesAffected) == 0 {
		w.Header().Set("Retry-After", strconv.Itoa(int(res.DeferDelay.Seconds())))
		writeJSON(w, http.StatusAccepted, map[string]any{
			"deferred":          true,
			"retryAfterSeconds": int(res.DeferDelay.Seconds()),
			"reason":            res.DeferReason,
		})
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *State) fireTimeout(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanWriteProcesses(ac); err != nil {
		writeErr(w, http.StatusForbidden, "FORBIDDEN", err.Error())
		return
	}
	var trig processmanager.TimeoutTrigger
	if err := json.NewDecoder(r.Body).Decode(&trig); err != nil {
		writeErr(w, http.StatusBadRequest, "INVALID_JSON", err.Error())
		return
	}
	fired, err := s.Coordinator.HandleTimeout(r.Context(), trig)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, "INTERNAL", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"fired": fired})
}
