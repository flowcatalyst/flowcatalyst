package pages

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag"
	flagops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/featureflag/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/framework/go/ui/kit"
	"github.com/flowcatalyst/go-sdk/usecase"
)

const (
	flagsPath         = "/ui/flags"
	flagsFormID       = "flags-list"
	flagsLiveGet      = "@get('/ui/flags', {contentType: 'form'})"
	flagDetailBodyID  = "flag-detail-body"
	flagSimResultID   = "flag-sim-result"
	flagRulesFormID   = "flag-rules-form"
	flagClientFormID  = "flag-client-form"
	flagDefaultFormID = "flag-default-form"
)

// Optional optimized store interfaces implemented by *featureflag.Repository.
// FeatureFlagsPage uses them when available and falls back to FeatureFlagStore
// methods for lightweight test stubs.
type flagOverrideCounter interface {
	CountOverridesAll(ctx context.Context) (map[ids.FeatureFlagID]int, error)
}

type flagAppsBatchLister interface {
	ListByApplications(ctx context.Context, appIDs []ids.ApplicationID) ([]featureflag.Flag, error)
}

type flagEnabledOverridesLister interface {
	ListEnabledOverridesByFlag(ctx context.Context, flagID ids.FeatureFlagID) ([]featureflag.ClientOverride, error)
}

// FeatureFlagsPage serves /ui/flags and /ui/flags/{appCode}/{key} directly
// in-process against the featureflag repository and operations (no HTTP
// self-calls). It also implements ClientFlagsReader and AppFlagsReader so the
// Clients and Applications drawers embed live feature-flag views.
type FeatureFlagsPage struct {
	Store   FeatureFlagStore
	Ops     FeatureFlagCommands
	Apps    FeatureFlagApps
	Clients ClientStore
	Configs ClientConfigReader
	Now     func() time.Time
	Shell   *shell.Shell
}

func (h *FeatureFlagsPage) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

// Mount registers all /ui/flags routes (POSTs behind parseForm).
func (h *FeatureFlagsPage) Mount(r chi.Router) {
	r.Get("/flags", h.list)
	r.Get("/flags/{appCode}/{key}", h.detail)
	post := r.With(parseForm)
	post.Post("/flags/{appCode}/{key}/kill", h.toggleKill)
	post.Post("/flags/{appCode}/{key}/default", h.saveDefault)
	post.Post("/flags/{appCode}/{key}/rules", h.saveRules)
	post.Post("/flags/{appCode}/{key}/salt", h.rotateSalt)
	post.Post("/flags/{appCode}/{key}/clients", h.saveClientOverride)
	post.Post("/flags/{appCode}/{key}/clients/{clientId}/lock", h.toggleClientLock)
	post.Post("/flags/{appCode}/{key}/clients/{clientId}/delete", h.deleteClientOverride)
	post.Post("/flags/{appCode}/{key}/delete", h.deleteOrphan)
	post.Post("/flags/{appCode}/{key}/simulate", h.simulate)
}

func flagDetailURL(appCode, key string) string {
	return flagsPath + "/" + url.PathEscape(appCode) + "/" + url.PathEscape(key)
}

// ── List page (/ui/flags) ──────────────────────────────────────────────────

type flagsFilter struct {
	Q         string
	App       string
	Lifecycle string
	State     string // "", "killed", "orphaned", "past-review"
}

func parseFlagsFilter(q url.Values) flagsFilter {
	return flagsFilter{
		Q:         strings.TrimSpace(q.Get("q")),
		App:       strings.TrimSpace(q.Get("app")),
		Lifecycle: strings.TrimSpace(q.Get("lifecycle")),
		State:     strings.TrimSpace(q.Get("state")),
	}
}

func (f flagsFilter) filtered() bool {
	return f.Q != "" || f.App != "" || f.Lifecycle != "" || f.State != ""
}

func (f flagsFilter) URL() string {
	v := url.Values{}
	if f.Q != "" {
		v.Set("q", f.Q)
	}
	if f.App != "" {
		v.Set("app", f.App)
	}
	if f.Lifecycle != "" {
		v.Set("lifecycle", f.Lifecycle)
	}
	if f.State != "" {
		v.Set("state", f.State)
	}
	if len(v) == 0 {
		return flagsPath
	}
	return flagsPath + "?" + v.Encode()
}

type flagRow struct {
	AppCode        string
	AppName        string
	Key            string
	Description    string
	ValueType      string
	CodeDefault    string
	EffectiveDef   string
	HasDefOverride bool
	Lifecycle      string
	Governance     string
	InCode         bool
	Killed         bool
	PastReview     bool
	ReviewAfter    string
	RuleCount      int
	OverrideCount  int
	DetailHref     string
	KillHref       string
}

type flagsListView struct {
	Filter     flagsFilter
	AppOptions []kit.Option
	Rows       []flagRow
	CanManage  bool
}

func (h *FeatureFlagsPage) list(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanViewFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	view, err := h.buildListView(ctx, ac, parseFlagsFilter(r.URL.Query()))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	if ds.IsDatastar(r) {
		sse := ds.NewSSE(w, r)
		if err := errors.Join(sse.Patch(flagsTableC(view)), sse.ReplaceURL(view.Filter.URL())); err != nil {
			slog.DebugContext(ctx, "ui: flags table patch not delivered", "err", err)
		}
		return
	}
	h.Shell.RenderStatus(w, r, http.StatusOK, shell.Page{Title: "Feature Flags", Path: flagsPath}, flagsListPage(view))
}

func (h *FeatureFlagsPage) buildListView(ctx context.Context, ac *auth.AuthContext, flt flagsFilter) (flagsListView, error) {
	apps, err := h.Apps.FindWithFilters(ctx, nil, nil)
	if err != nil {
		return flagsListView{}, usecase.Internal("REPO", "list applications failed", err)
	}
	appByID := make(map[ids.ApplicationID]application.Application, len(apps))
	appOpts := make([]kit.Option, 0, len(apps))
	for _, a := range apps {
		if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(a.ID)) {
			continue
		}
		appByID[a.ID] = a
		appOpts = append(appOpts, kit.Option{Value: a.Code, Label: a.Name + " (" + a.Code + ")"})
	}
	slices.SortFunc(appOpts, func(a, b kit.Option) int { return cmp.Compare(a.Value, b.Value) })

	flags, err := h.Store.ListAll(ctx)
	if err != nil {
		return flagsListView{}, usecase.Internal("REPO", "list feature flags failed", err)
	}

	var ovCounts map[ids.FeatureFlagID]int
	if counter, ok := h.Store.(flagOverrideCounter); ok {
		ovCounts, err = counter.CountOverridesAll(ctx)
		if err != nil {
			return flagsListView{}, usecase.Internal("REPO", "count overrides failed", err)
		}
	} else {
		ovCounts = make(map[ids.FeatureFlagID]int)
		seenApps := make(map[ids.ApplicationID]bool)
		for _, f := range flags {
			if _, ok := appByID[f.ApplicationID]; !ok || seenApps[f.ApplicationID] {
				continue
			}
			seenApps[f.ApplicationID] = true
			ovs, err := h.Store.ListOverridesByApplication(ctx, f.ApplicationID)
			if err != nil {
				return flagsListView{}, usecase.Internal("REPO", "list overrides failed", err)
			}
			for _, o := range ovs {
				ovCounts[o.FlagID]++
			}
		}
	}

	now := h.now()
	needle := strings.ToLower(flt.Q)
	rows := make([]flagRow, 0, len(flags))
	for i := range flags {
		f := &flags[i]
		app, ok := appByID[f.ApplicationID]
		if !ok {
			continue
		}
		if flt.App != "" && app.Code != flt.App {
			continue
		}
		if flt.Lifecycle != "" && string(f.Lifecycle) != flt.Lifecycle {
			continue
		}
		pastReview := f.IsPastReview(now)
		switch flt.State {
		case "killed":
			if !f.Killed {
				continue
			}
		case "orphaned":
			if f.InCode {
				continue
			}
		case "past-review":
			if !pastReview {
				continue
			}
		}
		if needle != "" {
			hay := strings.ToLower(app.Code + " " + app.Name + " " + f.Key + " " + f.Description)
			if !strings.Contains(hay, needle) {
				continue
			}
		}
		effDef := formatFlagVal(f.CodeDefault)
		if f.DefaultOverride != nil {
			effDef = formatFlagVal(f.DefaultOverride)
		}
		rows = append(rows, flagRow{
			AppCode:        app.Code,
			AppName:        app.Name,
			Key:            f.Key,
			Description:    f.Description,
			ValueType:      string(f.ValueType),
			CodeDefault:    formatFlagVal(f.CodeDefault),
			EffectiveDef:   effDef,
			HasDefOverride: f.DefaultOverride != nil,
			Lifecycle:      string(f.Lifecycle),
			Governance:     string(f.Governance),
			InCode:         f.InCode,
			Killed:         f.Killed,
			PastReview:     pastReview,
			ReviewAfter:    f.ReviewAfter,
			RuleCount:      len(f.Rules),
			OverrideCount:  ovCounts[f.ID],
			DetailHref:     flagDetailURL(app.Code, f.Key),
			KillHref:       flagDetailURL(app.Code, f.Key) + "/kill",
		})
	}
	slices.SortFunc(rows, func(a, b flagRow) int {
		if c := cmp.Compare(a.AppCode, b.AppCode); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return flagsListView{
		Filter:     flt,
		AppOptions: appOpts,
		Rows:       rows,
		CanManage:  auth.CanManageFeatureFlags(ac) == nil,
	}, nil
}

// ── Detail page (/ui/flags/{appCode}/{key}) ────────────────────────────────

type flagOverrideRow struct {
	ClientID         string
	ClientIdentifier string
	ClientName       string
	ClientHref       string
	ValueText        string
	HasValue         bool
	SubRuleCount     int
	Locked           bool
	Updated          string
	LockHref         string
	DeleteHref       string
}

type flagSimInput struct {
	Client        string
	Principal     string
	PrincipalKind string
	Tier          string
	Roles         string
	Attrs         string
}

type flagSimResult struct {
	Ran    bool
	Value  string
	Reason string
	RuleID string
}

type flagDetailView struct {
	AppID           string
	AppCode         string
	AppName         string
	Key             string
	Description     string
	ValueType       string
	AllowedValues   []string
	CodeDefault     string
	DefaultOverride string
	HasDefOverride  bool
	Lifecycle       string
	Governance      string
	ExposeToClient  bool
	ReviewAfter     string
	PastReview      bool
	InCode          bool
	Killed          bool
	OffValue        string
	Salt            string
	Version         int64
	Revision        string
	RulesJSON       string
	RuleCount       int
	Overrides       []flagOverrideRow
	ClientOptions   []kit.Option
	ActionBase      string
	CanManage       bool
	FormError       string
	SimInput        flagSimInput
	SimResult       flagSimResult
}

func (h *FeatureFlagsPage) detail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanViewFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	view, err := h.buildDetailView(ctx, ac, app, fl, "", flagSimInput{}, flagSimResult{})
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	h.Shell.RenderStatus(w, r, http.StatusOK, shell.Page{Title: fl.Key + " · Feature Flags", Path: flagsPath}, flagDetailPage(view))
}

func (h *FeatureFlagsPage) buildDetailView(ctx context.Context, ac *auth.AuthContext, app *application.Application, fl *featureflag.Flag, formErr string, simIn flagSimInput, simRes flagSimResult) (flagDetailView, error) {
	ovs, err := h.Store.ListOverridesByFlag(ctx, fl.ID)
	if err != nil {
		return flagDetailView{}, usecase.Internal("REPO", "list overrides failed", err)
	}
	rev, err := h.Store.CurrentRevision(ctx, app.ID)
	if err != nil {
		return flagDetailView{}, usecase.Internal("REPO", "read revision failed", err)
	}

	clientByID := make(map[ids.ClientID]client.Client)
	clientOpts := make([]kit.Option, 0)
	if h.Clients != nil {
		allClients, err := h.Clients.FindAll(ctx)
		if err != nil {
			return flagDetailView{}, usecase.Internal("REPO", "list clients failed", err)
		}
		for _, c := range allClients {
			clientByID[c.ID] = c
			clientOpts = append(clientOpts, kit.Option{
				Value: string(c.ID),
				Label: c.Name + " (" + c.Identifier + ")",
			})
		}
		slices.SortFunc(clientOpts, func(a, b kit.Option) int { return cmp.Compare(a.Label, b.Label) })
	}

	base := flagDetailURL(app.Code, fl.Key)
	ovRows := make([]flagOverrideRow, 0, len(ovs))
	for _, o := range ovs {
		c := clientByID[o.ClientID]
		ident := c.Identifier
		name := c.Name
		if name == "" {
			name = string(o.ClientID)
		}
		valText := "Inherited (fall-through)"
		if o.Value != nil {
			valText = formatFlagVal(o.Value)
		}
		ovRows = append(ovRows, flagOverrideRow{
			ClientID:         string(o.ClientID),
			ClientIdentifier: ident,
			ClientName:       name,
			ClientHref:       cliURL(string(o.ClientID)),
			ValueText:        valText,
			HasValue:         o.Value != nil,
			SubRuleCount:     len(o.SubRules),
			Locked:           o.Locked,
			Updated:          o.UpdatedAt.UTC().Format("2006-01-02 15:04 UTC"),
			LockHref:         base + "/clients/" + url.PathEscape(string(o.ClientID)) + "/lock",
			DeleteHref:       base + "/clients/" + url.PathEscape(string(o.ClientID)) + "/delete",
		})
	}
	slices.SortFunc(ovRows, func(a, b flagOverrideRow) int { return cmp.Compare(a.ClientName, b.ClientName) })

	rulesPretty, _ := json.MarshalIndent(fl.Rules, "", "  ")
	if len(fl.Rules) == 0 {
		rulesPretty = []byte("[]")
	}
	defOvText := ""
	if fl.DefaultOverride != nil {
		defOvText = formatFlagVal(fl.DefaultOverride)
	}
	return flagDetailView{
		AppID:           string(app.ID),
		AppCode:         app.Code,
		AppName:         app.Name,
		Key:             fl.Key,
		Description:     fl.Description,
		ValueType:       string(fl.ValueType),
		AllowedValues:   fl.AllowedValues,
		CodeDefault:     formatFlagVal(fl.CodeDefault),
		DefaultOverride: defOvText,
		HasDefOverride:  fl.DefaultOverride != nil,
		Lifecycle:       string(fl.Lifecycle),
		Governance:      string(fl.Governance),
		ExposeToClient:  fl.ExposeToClient,
		ReviewAfter:     fl.ReviewAfter,
		PastReview:      fl.IsPastReview(h.now()),
		InCode:          fl.InCode,
		Killed:          fl.Killed,
		OffValue:        formatFlagVal(fl.OffValue()),
		Salt:            fl.Salt,
		Version:         fl.Version,
		Revision:        rev,
		RulesJSON:       string(rulesPretty),
		RuleCount:       len(fl.Rules),
		Overrides:       ovRows,
		ClientOptions:   clientOpts,
		ActionBase:      base,
		CanManage:       auth.CanManageFeatureFlags(ac) == nil,
		FormError:       formErr,
		SimInput:        simIn,
		SimResult:       simRes,
	}, nil
}

// ── Direct in-process mutation handlers ────────────────────────────────────

func (h *FeatureFlagsPage) toggleKill(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	wantKilled := r.FormValue("killed") == "true"
	if err := h.Ops.Update(ctx, flagops.UpdateFlagCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             fl.Key,
		Killed:          &wantKilled,
	}); err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	flashKey := flashFlagRestored
	if wantKilled {
		flashKey = flashFlagKilled
	}
	if r.FormValue("return") == "list" {
		if ds.IsDatastar(r) {
			view, err := h.buildListView(ctx, ac, parseFlagsFilter(r.URL.Query()))
			if err != nil {
				h.Shell.Fail(w, r, err)
				return
			}
			sse := ds.NewSSE(w, r)
			_ = errors.Join(sse.Patch(flagsTableC(view)), toastSSE(sse, flashKey))
			return
		}
		h.Shell.SetFlash(w, flashKey)
		http.Redirect(w, r, flagsPath, http.StatusSeeOther)
		return
	}
	h.respondDetailSuccess(w, r, ac, app, fl.Key, flashKey)
}

func (h *FeatureFlagsPage) saveDefault(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	cmd := flagops.UpdateFlagCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             fl.Key,
	}
	raw := strings.TrimSpace(r.FormValue("defaultOverride"))
	if r.FormValue("clear") == "true" || raw == "" {
		cmd.ClearDefault = true
	} else {
		val, err := parseFlagFormValue(fl.ValueType, raw)
		if err != nil {
			h.respondDetailError(w, r, ac, app, fl, usecase.Validation("INVALID_FLAG_VALUE", err.Error()))
			return
		}
		cmd.SetDefault = true
		cmd.DefaultOverride = val
	}
	if err := h.Ops.Update(ctx, cmd); err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	h.respondDetailSuccess(w, r, ac, app, fl.Key, flashFlagUpdated)
}

func (h *FeatureFlagsPage) saveRules(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	raw := strings.TrimSpace(r.FormValue("rulesJson"))
	if raw == "" {
		raw = "[]"
	}
	var rules []featureflag.Rule
	if err := json.Unmarshal([]byte(raw), &rules); err != nil {
		h.respondDetailError(w, r, ac, app, fl, usecase.Validation("INVALID_JSON", "Rules JSON is malformed: "+err.Error()))
		return
	}
	if err := h.Ops.Update(ctx, flagops.UpdateFlagCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             fl.Key,
		SetRules:        true,
		Rules:           rules,
	}); err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	h.respondDetailSuccess(w, r, ac, app, fl.Key, flashFlagUpdated)
}

func (h *FeatureFlagsPage) rotateSalt(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	if err := h.Ops.Update(ctx, flagops.UpdateFlagCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             fl.Key,
		RotateSalt:      true,
	}); err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	h.respondDetailSuccess(w, r, ac, app, fl.Key, flashFlagUpdated)
}

func (h *FeatureFlagsPage) saveClientOverride(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	clientID, err := h.validateClientID(ctx, strings.TrimSpace(r.FormValue("clientId")))
	if err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	locked := r.FormValue("locked") == "true" || r.FormValue("locked") == "on"
	cmd := flagops.SetClientOverrideCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             fl.Key,
		ClientID:        clientID,
		Locked:          &locked,
	}
	rawVal := strings.TrimSpace(r.FormValue("value"))
	if rawVal == "" {
		cmd.ClearValue = true
	} else {
		val, err := parseFlagFormValue(fl.ValueType, rawVal)
		if err != nil {
			h.respondDetailError(w, r, ac, app, fl, usecase.Validation("INVALID_FLAG_VALUE", err.Error()))
			return
		}
		cmd.SetValue = true
		cmd.Value = val
	}
	rawSub := strings.TrimSpace(r.FormValue("subRulesJson"))
	if rawSub != "" {
		var subRules []featureflag.Rule
		if err := json.Unmarshal([]byte(rawSub), &subRules); err != nil {
			h.respondDetailError(w, r, ac, app, fl, usecase.Validation("INVALID_JSON", "Sub-rules JSON is malformed: "+err.Error()))
			return
		}
		cmd.SetSubRules = true
		cmd.SubRules = subRules
	}
	if err := h.Ops.SetClientOverride(ctx, cmd); err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	h.respondDetailSuccess(w, r, ac, app, fl.Key, flashFlagOverrideSet)
}

func (h *FeatureFlagsPage) toggleClientLock(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	clientID, err := h.validateClientID(ctx, strings.TrimSpace(chi.URLParam(r, "clientId")))
	if err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	locked := r.FormValue("locked") == "true"
	if err := h.Ops.SetClientOverride(ctx, flagops.SetClientOverrideCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             fl.Key,
		ClientID:        clientID,
		Locked:          &locked,
	}); err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	h.respondDetailSuccess(w, r, ac, app, fl.Key, flashFlagOverrideSet)
}

func (h *FeatureFlagsPage) deleteClientOverride(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	clientID, err := h.validateClientID(ctx, strings.TrimSpace(chi.URLParam(r, "clientId")))
	if err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	if err := h.Ops.DeleteClientOverride(ctx, flagops.DeleteClientOverrideCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             fl.Key,
		ClientID:        clientID,
	}); err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	h.respondDetailSuccess(w, r, ac, app, fl.Key, flashFlagOverrideDeleted)
}

func (h *FeatureFlagsPage) deleteOrphan(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanManageFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	if err := h.Ops.DeleteOrphan(ctx, flagops.DeleteOrphanFlagCommand{
		ApplicationID:   app.ID,
		ApplicationCode: app.Code,
		Key:             fl.Key,
	}); err != nil {
		h.respondDetailError(w, r, ac, app, fl, err)
		return
	}
	if ds.IsDatastar(r) {
		h.Shell.SetFlash(w, flashFlagDeleted)
		_ = ds.NewSSE(w, r).Redirect(flagsPath)
		return
	}
	h.Shell.SetFlash(w, flashFlagDeleted)
	http.Redirect(w, r, flagsPath, http.StatusSeeOther)
}

func (h *FeatureFlagsPage) simulate(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	ac := auth.FromContext(ctx)
	if err := auth.CanViewFeatureFlags(ac); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	app, fl, err := h.loadFlag(ctx, ac, chi.URLParam(r, "appCode"), chi.URLParam(r, "key"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	ovs, err := h.loadEnabledOverridesForSim(ctx, app.ID, fl.ID)
	if err != nil {
		h.Shell.Fail(w, r, usecase.Internal("REPO", "list overrides failed", err))
		return
	}

	simIn := flagSimInput{
		Client:        strings.TrimSpace(r.FormValue("client")),
		Principal:     strings.TrimSpace(r.FormValue("principal")),
		PrincipalKind: strings.TrimSpace(r.FormValue("principalKind")),
		Tier:          strings.TrimSpace(r.FormValue("tier")),
		Roles:         strings.TrimSpace(r.FormValue("roles")),
		Attrs:         strings.TrimSpace(r.FormValue("attrs")),
	}
	evalCtx := featureflag.EvalContext{
		Client:        simIn.Client,
		Principal:     simIn.Principal,
		PrincipalKind: simIn.PrincipalKind,
		Tier:          simIn.Tier,
		Roles:         splitCSV(simIn.Roles),
		Attrs:         parseKeyValueLines(simIn.Attrs),
	}
	res := featureflag.Evaluate(fl, ovs, evalCtx)
	simRes := flagSimResult{
		Ran:    true,
		Value:  formatFlagVal(res.Value),
		Reason: string(res.Reason),
		RuleID: res.RuleID,
	}
	if ds.IsDatastar(r) {
		_ = ds.NewSSE(w, r).Patch(flagSimResultC(simRes))
		return
	}
	view, err := h.buildDetailView(ctx, ac, app, fl, "", simIn, simRes)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	h.Shell.RenderStatus(w, r, http.StatusOK, shell.Page{Title: fl.Key + " · Feature Flags", Path: flagsPath}, flagDetailPage(view))
}

// ── Cross-app Client & Application drawer readers ──────────────────────────

// cliFlagRow is one row in the Feature Flags section of /ui/clients/{id}.
type cliFlagRow struct {
	AppCode        string
	Key            string
	EffectiveValue string
	Reason         string
	HasOverride    bool
	Locked         bool
	Killed         bool
	DetailHref     string
}

// appFlagRow is one row in the Feature Flags section of /ui/applications/{id|code}.
type appFlagRow struct {
	Key        string
	ValueType  string
	Lifecycle  string
	InCode     bool
	Killed     bool
	DetailHref string
}

// ListForClient implements ClientFlagsReader.
func (h *FeatureFlagsPage) ListForClient(ctx context.Context, ac *auth.AuthContext, clt *client.Client) ([]cliFlagRow, error) {
	if h.Store == nil || h.Apps == nil {
		return nil, nil
	}
	apps, err := h.Apps.FindWithFilters(ctx, nil, nil)
	if err != nil {
		return nil, err
	}
	appCodeByID := make(map[ids.ApplicationID]string, len(apps))
	for _, a := range apps {
		appCodeByID[a.ID] = a.Code
	}
	enabledApps := map[ids.ApplicationID]bool{}
	if h.Configs != nil {
		cfgs, err := h.Configs.FindByClient(ctx, string(clt.ID))
		if err != nil {
			return nil, err
		}
		for _, cfg := range cfgs {
			if cfg.Enabled {
				enabledApps[cfg.ApplicationID] = true
			}
		}
	}
	ovs, err := h.Store.ListOverridesByClient(ctx, clt.ID)
	if err != nil {
		return nil, err
	}
	ovByFlag := make(map[ids.FeatureFlagID]featureflag.ClientOverride, len(ovs))
	relevantApps := make(map[ids.ApplicationID]bool, len(enabledApps)+len(ovs))
	for appID := range enabledApps {
		relevantApps[appID] = true
	}
	for _, o := range ovs {
		ovByFlag[o.FlagID] = o
		relevantApps[o.ApplicationID] = true
	}

	var flags []featureflag.Flag
	if batchLister, ok := h.Store.(flagAppsBatchLister); ok {
		appIDs := make([]ids.ApplicationID, 0, len(relevantApps))
		for appID := range relevantApps {
			if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(appID)) {
				continue
			}
			appIDs = append(appIDs, appID)
		}
		flags, err = batchLister.ListByApplications(ctx, appIDs)
	} else {
		flags, err = h.Store.ListAll(ctx)
	}
	if err != nil {
		return nil, err
	}
	evalCtx := featureflag.EvalContext{Client: string(clt.ID)}
	out := make([]cliFlagRow, 0)
	for i := range flags {
		f := &flags[i]
		if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(f.ApplicationID)) {
			continue
		}
		ov, hasOv := ovByFlag[f.ID]
		if !enabledApps[f.ApplicationID] && !hasOv {
			continue
		}
		var flagOvs []featureflag.ClientOverride
		if hasOv {
			ov.ClientIdentifier = clt.Identifier
			flagOvs = []featureflag.ClientOverride{ov}
		}
		res := featureflag.Evaluate(f, flagOvs, evalCtx)
		appCode := appCodeByID[f.ApplicationID]
		out = append(out, cliFlagRow{
			AppCode:        appCode,
			Key:            f.Key,
			EffectiveValue: formatFlagVal(res.Value),
			Reason:         string(res.Reason),
			HasOverride:    hasOv,
			Locked:         hasOv && ov.Locked,
			Killed:         f.Killed,
			DetailHref:     flagDetailURL(appCode, f.Key),
		})
	}
	slices.SortFunc(out, func(a, b cliFlagRow) int {
		if c := cmp.Compare(a.AppCode, b.AppCode); c != 0 {
			return c
		}
		return cmp.Compare(a.Key, b.Key)
	})
	return out, nil
}

// ListForApplication implements AppFlagsReader.
func (h *FeatureFlagsPage) ListForApplication(ctx context.Context, ac *auth.AuthContext, app *application.Application) ([]appFlagRow, error) {
	if h.Store == nil {
		return nil, nil
	}
	if ac.IsApplicationScoped() && !ac.CanAccessApplication(string(app.ID)) {
		return nil, nil
	}
	flags, err := h.Store.ListByApplication(ctx, app.ID)
	if err != nil {
		return nil, err
	}
	out := make([]appFlagRow, 0, len(flags))
	for i := range flags {
		f := &flags[i]
		out = append(out, appFlagRow{
			Key:        f.Key,
			ValueType:  string(f.ValueType),
			Lifecycle:  string(f.Lifecycle),
			InCode:     f.InCode,
			Killed:     f.Killed,
			DetailHref: flagDetailURL(app.Code, f.Key),
		})
	}
	return out, nil
}

// ── Helpers ────────────────────────────────────────────────────────────────

func (h *FeatureFlagsPage) validateClientID(ctx context.Context, raw string) (ids.ClientID, error) {
	if raw == "" {
		return "", usecase.Validation("CLIENT_REQUIRED", "Select a client")
	}
	cid, err := ids.ParseClientID(raw)
	if err != nil {
		return "", usecase.Validation("INVALID_CLIENT_ID", "Invalid client ID")
	}
	if h.Clients != nil {
		clt, err := h.Clients.FindByID(ctx, string(cid))
		if err != nil {
			return "", usecase.Internal("REPO", "find client failed", err)
		}
		if clt == nil {
			return "", usecase.NotFound("CLIENT_NOT_FOUND", "Client not found")
		}
	}
	return cid, nil
}

func (h *FeatureFlagsPage) loadEnabledOverridesForSim(ctx context.Context, appID ids.ApplicationID, flagID ids.FeatureFlagID) ([]featureflag.ClientOverride, error) {
	if lister, ok := h.Store.(flagEnabledOverridesLister); ok {
		return lister.ListEnabledOverridesByFlag(ctx, flagID)
	}
	rawOvs, err := h.Store.ListOverridesByFlag(ctx, flagID)
	if err != nil {
		return nil, err
	}
	if len(rawOvs) == 0 {
		return rawOvs, nil
	}

	var activeClients map[ids.ClientID]client.Client
	if h.Clients != nil {
		allClients, err := h.Clients.FindAll(ctx)
		if err != nil {
			return nil, err
		}
		activeClients = make(map[ids.ClientID]client.Client, len(allClients))
		for _, c := range allClients {
			if c.Status == client.StatusActive {
				activeClients[c.ID] = c
			}
		}
	}

	filtered := make([]featureflag.ClientOverride, 0, len(rawOvs))
	for _, o := range rawOvs {
		if activeClients != nil {
			c, ok := activeClients[o.ClientID]
			if !ok {
				continue // exclude unknown or non-ACTIVE clients (matching BuildSnapshot)
			}
			o.ClientIdentifier = c.Identifier
			o.ClientName = c.Name
		}
		if h.Configs != nil {
			cfgs, err := h.Configs.FindByClient(ctx, string(o.ClientID))
			if err != nil {
				return nil, err
			}
			enabled := false
			for _, cfg := range cfgs {
				if cfg.ApplicationID == appID && cfg.Enabled {
					enabled = true
					break
				}
			}
			if !enabled {
				continue // exclude clients disabled for this application (matching BuildSnapshot)
			}
		}
		filtered = append(filtered, o)
	}
	return filtered, nil
}

func (h *FeatureFlagsPage) loadFlag(ctx context.Context, ac *auth.AuthContext, appCode, key string) (*application.Application, *featureflag.Flag, error) {
	app, err := h.Apps.FindByCode(ctx, appCode)
	if err != nil {
		return nil, nil, usecase.Internal("REPO", "find application failed", err)
	}
	if ac.IsApplicationScoped() && (app == nil || !ac.CanAccessApplication(string(app.ID))) {
		return nil, nil, httperror.Forbidden("Not authorised for application '" + appCode + "'")
	}
	if app == nil {
		return nil, nil, httperror.NotFound("Application", appCode)
	}
	fl, err := h.Store.FindByAppAndKey(ctx, app.ID, key)
	if err != nil {
		return nil, nil, usecase.Internal("REPO", "find feature flag failed", err)
	}
	if fl == nil {
		return nil, nil, httperror.NotFound("FeatureFlag", key)
	}
	return app, fl, nil
}

func (h *FeatureFlagsPage) respondDetailSuccess(w http.ResponseWriter, r *http.Request, ac *auth.AuthContext, app *application.Application, key, flashKey string) {
	ctx := r.Context()
	if ds.IsDatastar(r) {
		fl, err := h.Store.FindByAppAndKey(ctx, app.ID, key)
		if err != nil || fl == nil {
			h.Shell.Fail(w, r, httperror.NotFound("FeatureFlag", key))
			return
		}
		view, err := h.buildDetailView(ctx, ac, app, fl, "", flagSimInput{}, flagSimResult{})
		if err != nil {
			h.Shell.Fail(w, r, err)
			return
		}
		sse := ds.NewSSE(w, r)
		_ = errors.Join(sse.Patch(flagDetailBodyC(view)), toastSSE(sse, flashKey))
		return
	}
	h.Shell.SetFlash(w, flashKey)
	http.Redirect(w, r, flagDetailURL(app.Code, key), http.StatusSeeOther) //nolint:gosec // G710: path-escaped relative /ui/flags/{appCode}/{key} URL from DB-loaded entities
}

func (h *FeatureFlagsPage) respondDetailError(w http.ResponseWriter, r *http.Request, ac *auth.AuthContext, app *application.Application, fl *featureflag.Flag, opErr error) {
	msg := opErr.Error()
	if ue := usecase.AsError(opErr); ue != nil {
		msg = ue.Message
	}
	view, err := h.buildDetailView(r.Context(), ac, app, fl, msg, flagSimInput{}, flagSimResult{})
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	if ds.IsDatastar(r) {
		_ = ds.NewSSE(w, r).Patch(flagDetailBodyC(view))
		return
	}
	h.Shell.RenderStatus(w, r, http.StatusUnprocessableEntity, shell.Page{Title: fl.Key + " · Feature Flags", Path: flagsPath}, flagDetailPage(view))
}

func toastSSE(sse *ds.SSE, flashKey string) error {
	msg, ok := FlashMessages[flashKey]
	if !ok {
		return nil
	}
	return shell.Flash(sse, msg)
}

func parseFlagFormValue(vt featureflag.ValueType, raw string) (any, error) {
	if vt == featureflag.ValueBool {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "true":
			return true, nil
		case "false":
			return false, nil
		default:
			return nil, fmt.Errorf("boolean value must be true or false")
		}
	}
	return raw, nil
}

func formatFlagVal(v any) string {
	if v == nil {
		return "null"
	}
	return fmt.Sprintf("%v", v)
}

func splitCSV(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func parseKeyValueLines(raw string) map[string]string {
	if raw == "" {
		return nil
	}
	out := make(map[string]string)
	for line := range strings.SplitSeq(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k != "" {
			out[k] = v
		}
	}
	return out
}
