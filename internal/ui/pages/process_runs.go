package pages

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	pm "github.com/flowcatalyst/flowcatalyst-go/internal/platform/processmanager"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
)

// ProcessRuns mounts the Platform Console Process Manager Runs and Scenarios UI
// under /ui/processes/runs and /ui/processes/scenarios.
type ProcessRuns struct {
	Repo        *pm.Repository
	Coordinator *pm.Coordinator
	Shell       *shell.Shell
}

const (
	procRunsPath      = "/ui/processes/runs"
	procScenariosPath = "/ui/processes/scenarios"
)

func (p *ProcessRuns) Mount(r chi.Router) {
	if p == nil || p.Repo == nil {
		return
	}
	r.Get(procRunsPath, p.listRuns)
	r.Get(procRunsPath+"/{id}", p.showRun)
	r.Post(procRunsPath+"/{id}/cancel", p.cancelRun)
	r.Get(procScenariosPath, p.listScenarios)
}

type procRunsView struct {
	Items          []pm.Instance
	Total          int64
	ManagerCode    string
	ScenarioCode   string
	ClientID       string
	Status         string
	CorrelationKey string
	CanWrite       bool
}

type procRunDetailView struct {
	Instance     pm.Instance
	Correlations []pm.Correlation
	Transitions  []pm.Transition
	Mermaid      string
	CanWrite     bool
}

type procScenariosView struct {
	Scenarios []pm.Scenario
	Managers  []pm.Manager
}

func (p *ProcessRuns) listRuns(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanReadProcesses(ac); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	q := r.URL.Query()
	clientID := strings.TrimSpace(q.Get("clientId"))
	if !ac.IsAnchor() && clientID == "" && len(ac.Clients) == 1 {
		clientID = ac.Clients[0]
	}
	if clientID != "" && !ac.CanAccessClient(clientID) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	var st pm.InstanceStatus
	if raw := strings.TrimSpace(q.Get("status")); raw != "" {
		if parsed, ok := pm.ParseInstanceStatus(raw); ok {
			st = parsed
		}
	}
	items, total, err := p.Repo.ListInstances(r.Context(), pm.InstanceFilter{
		ClientID:       clientID,
		ManagerCode:    strings.TrimSpace(q.Get("managerCode")),
		ScenarioCode:   strings.TrimSpace(q.Get("scenarioCode")),
		Status:         st,
		CorrelationKey: strings.TrimSpace(q.Get("correlationKey")),
		Limit:          100,
	})
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	v := procRunsView{
		Items:          items,
		Total:          total,
		ManagerCode:    strings.TrimSpace(q.Get("managerCode")),
		ScenarioCode:   strings.TrimSpace(q.Get("scenarioCode")),
		ClientID:       clientID,
		Status:         string(st),
		CorrelationKey: strings.TrimSpace(q.Get("correlationKey")),
		CanWrite:       auth.CanWriteProcesses(ac) == nil,
	}
	p.Shell.RenderStatus(w, r, http.StatusOK, shell.Page{Title: "Process Runs", Path: procsPath}, procRunsPage(v))
}

func (p *ProcessRuns) showRun(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanReadProcesses(ac); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	inst, err := p.Repo.FindInstanceByID(r.Context(), id)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if inst == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if !ac.CanAccessClient(inst.ClientID) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	corrs, _ := p.Repo.ListCorrelationsForInstance(r.Context(), inst.ID)
	transitions, _ := p.Repo.ListTransitions(r.Context(), inst.ID)
	mermaid := ""
	if ver, err := p.Repo.GetVersion(r.Context(), inst.ManagerID, inst.ManagerVersion); err == nil && ver != nil {
		mermaid = ver.Mermaid
	}
	v := procRunDetailView{
		Instance:     inst.Redacted(),
		Correlations: corrs,
		Transitions:  transitions,
		Mermaid:      mermaid,
		CanWrite:     auth.CanWriteProcesses(ac) == nil,
	}
	p.Shell.RenderStatus(w, r, http.StatusOK, shell.Page{Title: fmt.Sprintf("Process Run %s", inst.ID), Path: procsPath}, procRunDetailPage(v))
}

func (p *ProcessRuns) cancelRun(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanWriteProcesses(ac); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	id := chi.URLParam(r, "id")
	inst, err := p.Repo.FindInstanceByID(r.Context(), id)
	if err != nil || inst == nil {
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	if !ac.CanAccessClient(inst.ClientID) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	if p.Coordinator != nil {
		_ = p.Coordinator.CancelInstance(context.WithoutCancel(r.Context()), id, ac.PrincipalID, "Cancelled from Platform Console")
	}
	http.Redirect(w, r, procRunsPath+"/"+inst.ID, http.StatusSeeOther) //nolint:gosec // G710: path under procRunsPath with validated instance ID
}

func (p *ProcessRuns) listScenarios(w http.ResponseWriter, r *http.Request) {
	ac := auth.FromContext(r.Context())
	if err := auth.CanReadProcesses(ac); err != nil {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	scenarios, err := p.Repo.ListScenarios(r.Context(), "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	managers, err := p.Repo.ListManagers(r.Context(), "", "")
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	v := procScenariosView{Scenarios: scenarios, Managers: managers}
	p.Shell.RenderStatus(w, r, http.StatusOK, shell.Page{Title: "Process Scenarios", Path: procsPath}, procScenariosPage(v))
}
