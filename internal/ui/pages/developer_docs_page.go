package pages

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/openapispecs"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/framework/go/ui/kit"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// The API docs tab's handlers: the panel (with the search, the ?op= and
// ?model= deep links), the search's live answer, one operation's detail and
// one model's detail. The document is parsed once and cached
// (parseOpenAPICached); an operation or a model is laid out only when it is
// opened.

// The docs tab's view state, in the page's query.
const (
	devDocsQ     = "q"
	devDocsOp    = "op"
	devDocsModel = "model"

	devDocsOpsID     = "dev-docs-ops"
	devDocsFilterID  = "dev-docs-filter"
	devDocsModelsID  = "dev-models"
	devDocsSearchMax = 200
)

type devDocsView struct {
	App          devApp
	Doc          *oaDoc
	Version      string
	Synced       time.Time
	DownloadHref string
	// Base is the base URL the samples use.
	Base string

	// The search and what it leaves.
	Q       string
	Groups  []oaGroup
	Models  []oaModel
	Matched int

	// OpenAll opens every tag group (a small document, or a search).
	OpenAll bool
	// The deep-linked operation and model, rendered open with their detail.
	OpenOp    *oaOpView
	OpenModel *oaModelView
}

// devOpenAllUnder is the operation count up to which every tag group starts
// open; a larger document starts with the groups closed.
const devOpenAllUnder = 80

func (v devDocsView) state() url.Values {
	s := url.Values{}
	if v.Q != "" {
		s.Set(devDocsQ, v.Q)
	}
	if v.OpenOp != nil {
		s.Set(devDocsOp, v.OpenOp.Op.Anchor)
	}
	if v.OpenModel != nil {
		s.Set(devDocsModel, v.OpenModel.Model.Name)
	}
	return s
}

func (v devDocsView) searchURL() string { return devAppURL(v.App.ID) + "/operations" }

// opHref is a row's detail address: the inline expansion fetches it, and
// without scripts it is a page of its own.
func (v devDocsView) opHref(op oaOp) string {
	return devAppURL(v.App.ID) + "/operation?" + url.Values{"op": {op.Anchor}, "n": {strconv.Itoa(op.N)}}.Encode()
}

func (v devDocsView) modelHref(m oaModel) string {
	return devAppURL(v.App.ID) + "/model?" + url.Values{"name": {m.Name}}.Encode()
}

// groupOpen: the group starts open (small document, a search, or it holds
// the deep-linked operation).
func (v devDocsView) groupOpen(g oaGroup) bool {
	if v.OpenAll || v.Q != "" {
		return true
	}
	if v.OpenOp == nil {
		return false
	}
	for _, op := range g.Ops {
		if op.N == v.OpenOp.Op.N {
			return true
		}
	}
	return false
}

func (v devDocsView) modelsOpen() bool {
	return v.OpenModel != nil || (v.Q != "" && len(v.Models) > 0 && len(v.Models) <= devDocsSearchMax)
}

// devDocsLinks builds the detail links of one application's docs.
type devDocsLinks struct {
	appID string
	doc   *oaDoc
}

// permalink is an operation's deep link: the page with the operation open
// and scrolled to.
func (l devDocsLinks) permalink(op oaOp) string {
	return devDetailURL(l.appID, devTabDocs, url.Values{devDocsOp: {op.Anchor}}) + "#" + op.Anchor
}

// modelLink is a model's link from a tree: the page with the model open
// (and the operation the tree belongs to, so the reader keeps it).
func (l devDocsLinks) modelLink(fromOp string) func(string) string {
	return func(name string) string {
		m, ok := l.doc.byModel[name]
		if !ok {
			return ""
		}
		s := url.Values{devDocsModel: {name}}
		if fromOp != "" {
			s.Set(devDocsOp, fromOp)
		}
		return devDetailURL(l.appID, devTabDocs, s) + "#" + m.Anchor
	}
}

// devBaseURL is the samples' base URL: the document's first server (a
// relative one against the address the browser used), else that address.
func devBaseURL(doc *oaDoc, r *http.Request) string {
	origin := requestOrigin(r)
	if len(doc.Servers) == 0 {
		return origin
	}
	u := strings.TrimRight(doc.Servers[0].URL, "/")
	if oaSafeHTTPURL(u) != "" {
		return u
	}
	if strings.HasPrefix(u, "/") {
		return origin + u
	}
	return origin
}

// loadDoc reads and parses the application's current document; nil, nil
// when there is none.
func (h *Developer) loadDoc(ctx context.Context, app devApp) (*openapispecs.OpenApiSpec, *oaDoc, error) {
	spec, err := h.Specs.FindCurrentByApplication(ctx, app.ID)
	if err != nil {
		return nil, nil, usecase.Internal("REPO", "find current spec failed", err)
	}
	if spec == nil {
		return nil, nil, nil
	}
	doc, err := parseOpenAPICached(spec.Spec)
	if err != nil {
		return spec, nil, err
	}
	return spec, doc, nil
}

func (h *Developer) docsView(r *http.Request, app devApp, spec *openapispecs.OpenApiSpec, doc *oaDoc, q url.Values) devDocsView {
	v := devDocsView{
		App: app, Doc: doc, Version: spec.Version, Synced: spec.SyncedAt,
		DownloadHref: devAppURL(app.ID) + "/openapi.json", Base: devBaseURL(doc, r),
		Q: strings.TrimSpace(q.Get(devDocsQ)), OpenAll: doc.Total <= devOpenAllUnder,
	}
	if r := []rune(v.Q); len(r) > devDocsSearchMax {
		v.Q = string(r[:devDocsSearchMax])
	}
	v.Groups, v.Models, v.Matched = doc.filtered(v.Q)
	links := devDocsLinks{appID: app.ID, doc: doc}
	if op, ok := doc.byAnchor[q.Get(devDocsOp)]; ok {
		ov := doc.operation(op, oaViewCtx{Base: v.Base, ModelHref: links.modelLink(op.Anchor), Permalink: links.permalink(op)})
		v.OpenOp = &ov
	}
	if m, ok := doc.byModel[q.Get(devDocsModel)]; ok {
		mv := doc.model(m, oaViewCtx{ModelHref: links.modelLink("")})
		v.OpenModel = &mv
	}
	return v
}

func (h *Developer) docsPanel(r *http.Request, app devApp, q url.Values) (templ.Component, url.Values, error) {
	ctx := r.Context()
	spec, doc, err := h.loadDoc(ctx, app)
	if spec == nil && err == nil {
		return devDocsMissing(), nil, nil
	}
	if doc == nil {
		if _, ok := errors.AsType[*usecase.Error](err); ok {
			return nil, nil, err
		}
		slog.ErrorContext(ctx, "ui: developer portal: OpenAPI document unreadable", "application", app.ID, "err", err)
		return devDocsUnreadable(), nil, nil
	}
	v := h.docsView(r, app, spec, doc, q)
	return devDocsPanel(v), v.state(), nil
}

// operations answers the search: the list (groups and models) and the
// address. Without scripts the search form lands on the page itself.
func (h *Developer) operations(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app, err := h.loadApp(ctx, auth.FromContext(ctx), chi.URLParam(r, "id"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	q := r.URL.Query()
	search := url.Values{}
	if s := strings.TrimSpace(q.Get(devDocsQ)); s != "" {
		search.Set(devDocsQ, s)
	}
	if !ds.IsDatastar(r) {
		http.Redirect(w, r, devDetailURL(app.ID, devTabDocs, search), http.StatusSeeOther)
		return
	}
	spec, doc, err := h.loadDoc(ctx, app)
	if err != nil {
		h.Shell.Fail(w, r, usecase.Internal("OPENAPI", "OpenAPI document unreadable", err))
		return
	}
	if spec == nil {
		h.Shell.Fail(w, r, httperror.NotFound("OpenApiSpec", app.ID))
		return
	}
	v := h.docsView(r, app, spec, doc, search)
	sse := ds.NewSSE(w, r)
	if err := errors.Join(sse.Patch(devDocsOps(v)), sse.ReplaceURL(devDetailURL(app.ID, devTabDocs, v.state()))); err != nil {
		slog.DebugContext(ctx, "ui: developer docs search not delivered", "err", err)
	}
}

// operation answers one operation's detail: patched into its row when asked
// through Datastar, otherwise a page. The operation is named by its anchor
// (op=), or by method and path (m=, p=); a Datastar request also names the
// row (n=), whose body it patches.
func (h *Developer) operation(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app, err := h.loadApp(ctx, auth.FromContext(ctx), chi.URLParam(r, "id"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	spec, doc, err := h.loadDoc(ctx, app)
	if err != nil {
		h.Shell.Fail(w, r, usecase.Internal("OPENAPI", "OpenAPI document unreadable", err))
		return
	}
	if spec == nil {
		h.Shell.Fail(w, r, httperror.NotFound("OpenApiSpec", app.ID))
		return
	}
	q := r.URL.Query()
	op, ok := doc.byAnchor[q.Get("op")]
	if !ok && !q.Has("op") {
		op, ok = doc.operationAt(q.Get("m"), q.Get("p"))
	}
	if !ok {
		h.Shell.Fail(w, r, httperror.NotFound("Operation", cmpOrString(q.Get("op"), q.Get("m")+" "+q.Get("p"))))
		return
	}
	links := devDocsLinks{appID: app.ID, doc: doc}
	if ds.IsDatastar(r) {
		row, ok := doc.row(q.Get("n"))
		if !ok || row.Anchor != op.Anchor {
			h.Shell.Fail(w, r, usecase.Validation("INVALID_ROW", "n must be the operation's row number"))
			return
		}
		view := doc.operation(row, oaViewCtx{Base: devBaseURL(doc, r), ModelHref: links.modelLink(row.Anchor), Permalink: links.permalink(row)})
		if err := ds.NewSSE(w, r).Patch(devOpBody(row, &view)); err != nil {
			slog.DebugContext(ctx, "ui: operation patch not delivered", "err", err)
		}
		return
	}
	op.N = 0
	view := doc.operation(op, oaViewCtx{Base: devBaseURL(doc, r), ModelHref: links.modelLink(op.Anchor), Permalink: links.permalink(op)})
	h.Shell.Render(w, r, shell.Page{Title: op.Method + " " + op.Path, Path: devPath}, devOpPage(app, view))
}

// row finds an operation's row by its number.
func (d *oaDoc) row(n string) (oaOp, bool) {
	i, err := strconv.Atoi(n)
	if err != nil || i < 1 {
		return oaOp{}, false
	}
	for _, g := range d.Groups {
		for _, op := range g.Ops {
			if op.N == i {
				return op, true
			}
		}
	}
	return oaOp{}, false
}

// model answers one model's detail: patched into its row through Datastar,
// otherwise a page.
func (h *Developer) model(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	app, err := h.loadApp(ctx, auth.FromContext(ctx), chi.URLParam(r, "id"))
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	spec, doc, err := h.loadDoc(ctx, app)
	if err != nil {
		h.Shell.Fail(w, r, usecase.Internal("OPENAPI", "OpenAPI document unreadable", err))
		return
	}
	if spec == nil {
		h.Shell.Fail(w, r, httperror.NotFound("OpenApiSpec", app.ID))
		return
	}
	m, ok := doc.byModel[r.URL.Query().Get("name")]
	if !ok {
		h.Shell.Fail(w, r, httperror.NotFound("Model", r.URL.Query().Get("name")))
		return
	}
	view := doc.model(m, oaViewCtx{ModelHref: devDocsLinks{appID: app.ID, doc: doc}.modelLink("")})
	if ds.IsDatastar(r) {
		if err := ds.NewSSE(w, r).Patch(devModelBody(view)); err != nil {
			slog.DebugContext(ctx, "ui: model patch not delivered", "err", err)
		}
		return
	}
	h.Shell.Render(w, r, shell.Page{Title: m.Name, Path: devPath}, devModelPage(app, view))
}

// ── view helpers ───────────────────────────────────────────────────────

func devJoin(xs []string, sep string) string { return strings.Join(xs, sep) }

// devLooksMarkdown: a description with Markdown syntax is rendered as
// Markdown; plain text (most property descriptions) is shown as it is,
// which is much cheaper on a large document.
func devLooksMarkdown(s string) bool {
	return strings.ContainsAny(s, "*`[_#\n|") || strings.Contains(s, "](")
}

var (
	devTabExample = kit.TabItem{Value: "example", Label: "Example"}
	devTabSchema  = kit.TabItem{Value: "schema", Label: "Schema"}
	devTabRaw     = kit.TabItem{Value: "raw", Label: "Raw"}
)

// devMediaTabs: Example (selected when there is one), Schema, Raw.
func devMediaTabs(m oaMedia) kit.TabsProps {
	p := kit.TabsProps{Signal: m.Sig, ListClass: "flex-wrap", Panels: map[string]templ.Component{}}
	if m.ExampleHTML != "" {
		p.Tabs = append(p.Tabs, devTabExample)
		p.Panels[devTabExample.Value] = devCode(m.ID+"-ex", "example", m.ExampleHTML, m.ExampleFrom)
	}
	if m.Tree != nil {
		p.Tabs = append(p.Tabs, devTabSchema, devTabRaw)
		p.Panels[devTabSchema.Value] = devSchemaTree(*m.Tree)
		p.Panels[devTabRaw.Value] = devCode(m.ID+"-raw", "schema", m.RawHTML, "The schema as the document has it.")
	}
	return p
}

// devModelTabs: Schema (selected), Example, Raw.
func devModelTabs(m oaModelView) kit.TabsProps {
	p := kit.TabsProps{Signal: m.Sig, ListClass: "flex-wrap", Panels: map[string]templ.Component{}}
	p.Tabs = append(p.Tabs, devTabSchema)
	p.Panels[devTabSchema.Value] = devSchemaTree(m.Tree)
	if m.ExampleHTML != "" {
		p.Tabs = append(p.Tabs, devTabExample)
		p.Panels[devTabExample.Value] = devCode(m.ID+"-ex", "example", m.ExampleHTML, "Generated from the schema.")
	}
	p.Tabs = append(p.Tabs, devTabRaw)
	p.Panels[devTabRaw.Value] = devCode(m.ID+"-raw", "schema", m.RawHTML, "")
	return p
}

// devSampleTabs: one tab per language, cURL selected.
func devSampleTabs(op oaOpView) kit.TabsProps {
	p := kit.TabsProps{Signal: op.SamplesSig, ListClass: "flex-wrap", Panels: map[string]templ.Component{}}
	for _, s := range op.Samples {
		p.Tabs = append(p.Tabs, kit.TabItem{Value: s.Lang, Label: s.Label})
		p.Panels[s.Lang] = devCode(s.ID, s.Label+" sample", s.HTML, "")
	}
	return p
}
