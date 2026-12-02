package pages

import (
	"errors"
	"fmt"
	"hash/maphash"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/flowcatalyst/flowcatalyst-go/internal/schemacodegen"
)

// The developer portal's API docs: an application's OpenAPI document laid
// out as operations grouped by tag, each with its parameters, request body,
// responses (schema trees and examples) and request samples, plus the
// document's models. The SPA mounts Swagger UI; this is the server-side
// reading of the same document (docs/ui/README.md, "Developer portal").

// oaMethods are the operation keys of a path item, in Swagger UI's order.
var oaMethods = []string{"get", "put", "post", "delete", "options", "head", "patch", "trace"}

const (
	// oaUntagged is the group of an operation with no tags (Swagger UI's).
	oaUntagged = "default"

	// oaMaxDepth bounds a chain of references followed in one place.
	oaMaxDepth = 16
)

// oaDoc is a parsed OpenAPI document. It is read-only once built and shared
// between requests (oaCache).
type oaDoc struct {
	root                        oaVal
	Title, Version, Description string
	Contact, License            string
	Servers                     []oaServer
	Schemes                     []oaScheme
	// Security is the document's default requirement, as labels.
	Security []string
	Groups   []oaGroup
	Total    int
	Models   []oaModel

	// byAnchor: an operation's first row; models by name.
	byAnchor map[string]oaOp
	byModel  map[string]oaModel
}

type oaServer struct {
	URL, Description string
}

// oaScheme is a security scheme: its name, kind ("HTTP bearer", "API key
// in header X-Key") and description.
type oaScheme struct {
	Name, Kind, Description string
}

type oaGroup struct {
	Name, Description string
	Ops               []oaOp
}

// oaOp is one row of the operation list.
type oaOp struct {
	// N numbers the row within the list: its detail's element ids and
	// signals derive from it.
	N int
	// Anchor is the operation's stable id (from its operationId, else its
	// method and path): the ?op= deep link and the first row's element id.
	Anchor                             string
	Method, Path, Summary, OperationID string
	Tags                               []string
	Deprecated                         bool
	// First: this is the operation's first row (it carries the anchor).
	First bool
	hay   string
}

// RowID is the row's element id: the anchor on the operation's first row.
func (o oaOp) RowID() string {
	if o.First {
		return o.Anchor
	}
	return "dev-op-" + strconv.Itoa(o.N)
}

func (o oaOp) bodyID() string { return "dev-op-" + strconv.Itoa(o.N) + "-body" }

// oaModel is an entry of components.schemas.
type oaModel struct {
	N                   int
	Name, Anchor, Brief string
}

func (m oaModel) bodyID() string { return "dev-model-" + strconv.Itoa(m.N) + "-body" }

// ── parsing, cached ────────────────────────────────────────────────────

// oaCache keeps the last few parsed documents by content hash: the index,
// each lazily opened operation and each model read the same document, and
// the platform's is over a megabyte.
var oaCache = struct {
	sync.Mutex
	seed    maphash.Seed
	entries []oaCacheEntry
}{seed: maphash.MakeSeed()}

type oaCacheEntry struct {
	key  uint64
	size int
	doc  *oaDoc
}

const oaCacheSize = 8

func parseOpenAPICached(raw []byte) (*oaDoc, error) {
	key := maphash.Bytes(oaCache.seed, raw)
	oaCache.Lock()
	for _, e := range oaCache.entries {
		if e.key == key && e.size == len(raw) {
			oaCache.Unlock()
			return e.doc, nil
		}
	}
	oaCache.Unlock()
	doc, err := parseOpenAPI(raw)
	if err != nil {
		return nil, err
	}
	oaCache.Lock()
	oaCache.entries = append([]oaCacheEntry{{key: key, size: len(raw), doc: doc}}, oaCache.entries...)
	if len(oaCache.entries) > oaCacheSize {
		oaCache.entries = oaCache.entries[:oaCacheSize]
	}
	oaCache.Unlock()
	return doc, nil
}

func parseOpenAPI(raw []byte) (*oaDoc, error) {
	root, err := schemacodegen.Parse(string(raw))
	if err != nil {
		return nil, fmt.Errorf("parse OpenAPI document: %w", err)
	}
	if !oaIsObject(root) {
		return nil, errors.New("parse OpenAPI document: not a JSON object")
	}
	d := &oaDoc{root: root, byAnchor: map[string]oaOp{}, byModel: map[string]oaModel{}}
	info := oaGet(root, "info")
	d.Title, d.Version, d.Description = oaStr(info, "title"), oaStr(info, "version"), oaStr(info, "description")
	if c := oaGet(info, "contact"); oaIsObject(c) {
		d.Contact = strings.TrimSpace(strings.Join(oaNonEmpty(oaStr(c, "name"), oaStr(c, "email"), oaStr(c, "url")), " · "))
	}
	if l := oaGet(info, "license"); oaIsObject(l) {
		d.License = oaStr(l, "name")
	}
	for _, s := range oaItems(oaGet(root, "servers")) {
		if u := oaServerURL(s); u != "" {
			d.Servers = append(d.Servers, oaServer{URL: u, Description: oaStr(s, "description")})
		}
	}
	schemes := oaGet(oaGet(root, "components"), "securitySchemes")
	for _, name := range schemes.Keys() {
		s := oaShallowRef(root, oaGet(schemes, name))
		d.Schemes = append(d.Schemes, oaScheme{Name: name, Kind: oaSchemeKind(s), Description: oaStr(s, "description")})
	}
	d.Security = oaSecurityLabels(oaGet(root, "security"))

	d.groups()
	d.models()
	return d, nil
}

func oaNonEmpty(xs ...string) []string {
	var out []string
	for _, x := range xs {
		if x != "" {
			out = append(out, x)
		}
	}
	return out
}

// oaServerURL is a server's url with its variables at their defaults.
func oaServerURL(s oaVal) string {
	u := oaStr(s, "url")
	vars := oaGet(s, "variables")
	for _, name := range vars.Keys() {
		u = strings.ReplaceAll(u, "{"+name+"}", oaText(oaGet(oaGet(vars, name), "default")))
	}
	return u
}

// oaSchemeKind describes a security scheme.
func oaSchemeKind(s oaVal) string {
	switch oaStr(s, "type") {
	case "http":
		k := "HTTP " + strings.ToLower(oaStr(s, "scheme"))
		if f := oaStr(s, "bearerFormat"); f != "" {
			k += " (" + f + ")"
		}
		return k
	case "apiKey":
		return "API key in " + oaStr(s, "in") + " " + oaStr(s, "name")
	case "oauth2":
		return "OAuth 2.0 (" + strings.Join(oaGet(s, "flows").Keys(), ", ") + ")"
	case "openIdConnect":
		return "OpenID Connect (" + oaStr(s, "openIdConnectUrl") + ")"
	case "mutualTLS":
		return "Mutual TLS"
	}
	return oaStr(s, "type")
}

// oaSecurityLabels is a requirement list as labels: one per alternative,
// schemes that are all required joined with " + "; an empty list (no
// authentication) is "none".
func oaSecurityLabels(v oaVal) []string {
	if v.Kind() != schemacodegen.KindArray {
		return nil
	}
	reqs := oaItems(v)
	if len(reqs) == 0 {
		return []string{"none"}
	}
	var out []string
	for _, r := range reqs {
		var parts []string
		for _, name := range r.Keys() {
			p := name
			if scopes := oaStrings(oaGet(r, name)); len(scopes) > 0 {
				p += " (" + strings.Join(scopes, ", ") + ")"
			}
			parts = append(parts, p)
		}
		if len(parts) == 0 {
			out = append(out, "none")
		} else {
			out = append(out, strings.Join(parts, " + "))
		}
	}
	return out
}

// groups lists the operations by tag: the document's tags list first (in
// its order), then any other tag by name; operations by path.
func (d *oaDoc) groups() {
	byName := map[string]*oaGroup{}
	var order []string
	group := func(name string) *oaGroup {
		if g, ok := byName[name]; ok {
			return g
		}
		byName[name] = &oaGroup{Name: name}
		order = append(order, name)
		return byName[name]
	}
	for _, t := range oaItems(oaGet(d.root, "tags")) {
		if name := oaStr(t, "name"); name != "" {
			group(name).Description = oaStr(t, "description")
		}
	}
	declared := len(order)
	used := map[string]bool{}

	paths := oaGet(d.root, "paths")
	for _, path := range paths.Keys() {
		item := oaGet(paths, path)
		for _, method := range oaMethods {
			op := oaGet(item, method)
			if !oaIsObject(op) {
				continue
			}
			row := oaOp{
				Method: method, Path: path, Summary: oaStr(op, "summary"), OperationID: oaStr(op, "operationId"),
				Deprecated: oaTrue(op, "deprecated"), Tags: oaStrings(oaGet(op, "tags")),
			}
			row.Anchor = oaUniqueID(oaOpAnchor(row.OperationID, method, path), used)
			row.hay = strings.ToLower(strings.Join(slices.Concat([]string{method, path, row.Summary, row.OperationID}, row.Tags), "\x00"))
			tags := row.Tags
			if len(tags) == 0 {
				tags = []string{oaUntagged}
			}
			for _, tag := range tags {
				g := group(tag)
				g.Ops = append(g.Ops, row)
			}
			d.Total++
		}
	}
	slices.Sort(order[declared:])
	n := 0
	for _, name := range order {
		g := byName[name]
		if len(g.Ops) == 0 {
			continue
		}
		// By path, then Swagger UI's method order. The stored document is
		// JSONB, whose object keys come back sorted by length, so the
		// document's own path order is not available.
		slices.SortStableFunc(g.Ops, func(a, b oaOp) int {
			if c := strings.Compare(a.Path, b.Path); c != 0 {
				return c
			}
			return slices.Index(oaMethods, a.Method) - slices.Index(oaMethods, b.Method)
		})
		for i := range g.Ops {
			n++
			g.Ops[i].N = n
			if _, seen := d.byAnchor[g.Ops[i].Anchor]; !seen {
				g.Ops[i].First = true
				d.byAnchor[g.Ops[i].Anchor] = g.Ops[i]
			}
		}
		d.Groups = append(d.Groups, *g)
	}
}

func (d *oaDoc) models() {
	schemas := oaGet(oaGet(d.root, "components"), "schemas")
	used := map[string]bool{}
	// By name, for the same reason as the paths.
	names := schemas.Keys()
	slices.Sort(names)
	for i, name := range names {
		s := oaGet(schemas, name)
		m := oaModel{N: i + 1, Name: name, Anchor: oaUniqueID("model-"+oaIdSlug(name), used), Brief: oaFirstLine(cmpOrString(oaStr(s, "description"), oaStr(s, "title")))}
		d.Models = append(d.Models, m)
		d.byModel[name] = m
	}
}

func oaFirstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return oaClip(s, 140)
}

// oaClip shortens s to at most n runes, at a word boundary when there is
// one, marking the cut.
func oaClip(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	cut := string(r[:n])
	if i := strings.LastIndex(cut, " "); i > n/2 {
		cut = cut[:i]
	}
	return strings.TrimSpace(cut) + "…"
}

// oaOpAnchor is an operation's stable id: "op-" and its operationId, else its
// method and path, reduced to an element id ([A-Za-z0-9_-]).
func oaOpAnchor(operationID, method, path string) string {
	if operationID != "" {
		return "op-" + oaIdSlug(operationID)
	}
	return "op-" + method + "-" + oaIdSlug(path)
}

func oaIdSlug(s string) string {
	var b strings.Builder
	dash := false
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		out = "x"
	}
	return out
}

// oaUniqueID makes id unique among used ("-2", "-3", ...).
func oaUniqueID(id string, used map[string]bool) string {
	out := id
	for i := 2; used[out]; i++ {
		out = id + "-" + strconv.Itoa(i)
	}
	used[out] = true
	return out
}

// filtered is the operation list narrowed to a search: every word must be
// in the method, path, summary, operationId or a tag. Models match on the
// name. An empty search is everything.
func (d *oaDoc) filtered(q string) ([]oaGroup, []oaModel, int) {
	words := strings.Fields(strings.ToLower(q))
	if len(words) == 0 {
		return d.Groups, d.Models, d.Total
	}
	match := func(hay string) bool {
		for _, w := range words {
			if !strings.Contains(hay, w) {
				return false
			}
		}
		return true
	}
	var groups []oaGroup
	seen := map[string]bool{}
	for _, g := range d.Groups {
		var ops []oaOp
		for _, op := range g.Ops {
			if match(op.hay) {
				ops = append(ops, op)
				seen[op.Anchor] = true
			}
		}
		if len(ops) > 0 {
			groups = append(groups, oaGroup{Name: g.Name, Description: g.Description, Ops: ops})
		}
	}
	var models []oaModel
	for _, m := range d.Models {
		if match(strings.ToLower(m.Name)) {
			models = append(models, m)
		}
	}
	return groups, models, len(seen)
}

// operationAt finds an operation by method and path (the older address of
// an operation's detail).
func (d *oaDoc) operationAt(method, path string) (oaOp, bool) {
	for _, op := range d.byAnchor {
		if op.Method == method && op.Path == path {
			return op, true
		}
	}
	return oaOp{}, false
}

// ── one operation ──────────────────────────────────────────────────────

// oaViewCtx is what an operation's or a model's detail needs from the page:
// the base URL for the samples and the models' links.
type oaViewCtx struct {
	Base      string
	ModelHref func(name string) string
	Permalink string
}

type oaParam struct {
	Name, In, Description string
	Required, Deprecated  bool
	Node                  oaNode
	Example               string
}

// oaMedia is one media type of a body: its example (highlighted JSON or
// text), its schema tree and the schema as the document has it.
type oaMedia struct {
	MediaType string
	// Sig is the media type's tab signal; ID prefixes its element ids.
	Sig, ID string
	// ExampleHTML is escaped text plus hl-* spans (schemacodegen).
	ExampleHTML string
	// ExampleFrom says where the example came from.
	ExampleFrom string
	Tree        *oaNode
	RawHTML     string
}

type oaBody struct {
	Description string
	Required    bool
	Media       []oaMedia
}

type oaResponse struct {
	Status, Description string
	Headers             []oaParam
	Media               []oaMedia
}

// oaOpView is the detail of one operation.
type oaOpView struct {
	Op                                   oaOp
	Permalink                            string
	Summary, OperationID, Description    string
	Deprecated                           bool
	Security                             []string
	Params                               []oaParam
	Body                                 *oaBody
	Responses                            []oaResponse
	Samples                              []oaSample
	SamplesSig                           string
	ExternalDocs, ExternalDocsDesc       string
	CallbacksNote                        string
	PathParamsN, QueryParamsN, HeadersN  int
	params                               []oaVal
	method, path                         string
	sampleBody                           *oaSampleBody
	accept                               string
	explicitNoAuth, documentDeclaresAuth bool
	authScheme                           oaVal
}

// operation reads one operation: path-level parameters first, then the
// operation's own (which override by name and location), every $ref
// followed; the request samples are built from the same reading.
func (d *oaDoc) operation(op oaOp, ctx oaViewCtx) oaOpView {
	item := oaGet(oaGet(d.root, "paths"), op.Path)
	o := oaGet(item, op.Method)
	v := oaOpView{
		Op: op, Permalink: ctx.Permalink, Summary: oaStr(o, "summary"), OperationID: oaStr(o, "operationId"),
		Description: oaStr(o, "description"), Deprecated: oaTrue(o, "deprecated"),
		method: op.Method, path: op.Path,
	}
	if ed := oaGet(o, "externalDocs"); oaIsObject(ed) {
		v.ExternalDocs, v.ExternalDocsDesc = oaSafeHTTPURL(oaStr(ed, "url")), oaStr(ed, "description")
	}
	if cb := oaGet(o, "callbacks"); len(cb.Keys()) > 0 {
		v.CallbacksNote = "Callbacks: " + strings.Join(cb.Keys(), ", ") + " (see the downloaded document)."
	}

	// Security: the operation's own requirement, else the document's.
	if sec, ok := o.Lookup("security"); ok {
		v.Security = oaSecurityLabels(sec)
		v.explicitNoAuth = len(oaItems(sec)) == 0
		v.authScheme = d.firstScheme(sec)
	} else {
		v.Security = d.Security
		v.authScheme = d.firstScheme(oaGet(d.root, "security"))
	}
	v.documentDeclaresAuth = len(d.Schemes) > 0

	var params []oaVal
	for _, list := range []oaVal{oaGet(item, "parameters"), oaGet(o, "parameters")} {
		for _, e := range oaItems(list) {
			p := oaShallowRef(d.root, e)
			if !oaIsObject(p) {
				continue
			}
			i := slices.IndexFunc(params, func(q oaVal) bool { return oaStr(q, "name") == oaStr(p, "name") && oaStr(q, "in") == oaStr(p, "in") })
			if i >= 0 {
				params[i] = p
			} else {
				params = append(params, p)
			}
		}
	}
	v.params = params
	for _, p := range params {
		v.Params = append(v.Params, d.param(p, ctx, "readOnly"))
		switch oaStr(p, "in") {
		case "path":
			v.PathParamsN++
		case "query":
			v.QueryParamsN++
		case "header":
			v.HeadersN++
		}
	}

	sig := "dop" + strconv.Itoa(op.N)
	if body := oaShallowRef(d.root, oaGet(o, "requestBody")); oaIsObject(body) {
		v.Body = &oaBody{Description: oaStr(body, "description"), Required: oaTrue(body, "required")}
		v.Body.Media = d.media(oaGet(body, "content"), ctx, "readOnly", sig+"q", op.bodyID()+"-q")
		v.sampleBody = d.sampleBody(oaGet(body, "content"))
	}

	responses := oaGet(o, "responses")
	for i, status := range responses.Keys() {
		resp := oaShallowRef(d.root, oaGet(responses, status))
		if !oaIsObject(resp) {
			continue
		}
		r := oaResponse{Status: status, Description: oaStr(resp, "description")}
		headers := oaGet(resp, "headers")
		for _, name := range headers.Keys() {
			h := oaShallowRef(d.root, oaGet(headers, name))
			p := d.param(h, ctx, "writeOnly")
			p.Name = name
			r.Headers = append(r.Headers, p)
		}
		n := strconv.Itoa(i)
		r.Media = d.media(oaGet(resp, "content"), ctx, "writeOnly", sig+"r"+n, op.bodyID()+"-r"+n)
		v.Responses = append(v.Responses, r)
		if v.accept == "" && strings.HasPrefix(status, "2") {
			if keys := oaGet(resp, "content").Keys(); len(keys) > 0 {
				v.accept = keys[0]
			}
		}
	}

	v.SamplesSig = sig + "s"
	v.Samples = oaBuildSamples(v.request(d, ctx.Base), op.bodyID()+"-s")
	return v
}

// firstScheme is the scheme of a requirement list's first alternative.
func (d *oaDoc) firstScheme(sec oaVal) oaVal {
	reqs := oaItems(sec)
	if len(reqs) == 0 {
		return oaVal{}
	}
	keys := reqs[0].Keys()
	if len(keys) == 0 {
		return oaVal{}
	}
	return oaShallowRef(d.root, oaGet(oaGet(oaGet(d.root, "components"), "securitySchemes"), keys[0]))
}

func (d *oaDoc) param(p oaVal, ctx oaViewCtx, skip string) oaParam {
	out := oaParam{Name: oaStr(p, "name"), In: oaStr(p, "in"), Description: oaStr(p, "description"), Required: oaTrue(p, "required"), Deprecated: oaTrue(p, "deprecated")}
	schema := oaGet(p, "schema")
	if !oaIsObject(schema) {
		// A parameter described by content: the first media type's schema.
		if c := oaGet(p, "content"); len(c.Keys()) > 0 {
			schema = oaGet(oaGet(c, c.Keys()[0]), "schema")
		}
	}
	t := newOATree(d.root, ctx.ModelHref, skip)
	if oaIsObject(schema) {
		out.Node = t.node(schema, 0)
	} else {
		out.Node = oaNode{Type: []oaTypePart{{Text: "any"}}}
	}
	if out.Description == out.Node.Description {
		out.Node.Description = ""
	}
	// Only an example the document gives is shown (the samples use a
	// generated one when it gives none).
	if v, ok := p.Lookup("example"); ok {
		out.Example = oaText(v)
	} else if v, ok := oaFirstExample(d.root, oaGet(p, "examples")); ok {
		out.Example = oaText(v)
	}
	return out
}

// media reads a content map: each media type's example, tree and raw
// schema.
func (d *oaDoc) media(content oaVal, ctx oaViewCtx, skip, sig, id string) []oaMedia {
	var out []oaMedia
	ex := newOAExampler(d.root, skip)
	for i, mt := range content.Keys() {
		m := oaShallowRef(d.root, oaGet(content, mt))
		n := strconv.Itoa(i)
		c := oaMedia{MediaType: mt, Sig: sig + "m" + n, ID: id + "-m" + n}
		schema := oaGet(m, "schema")
		value, from, ok := d.example(m, schema, ex)
		if ok {
			c.ExampleFrom = from
			if value.Kind() == schemacodegen.KindString && !oaIsJSONMedia(mt) {
				c.ExampleHTML = oaHtmlText(value.String())
			} else {
				c.ExampleHTML = schemacodegen.HighlightJSON(schemacodegen.Stringify(value, "  "))
			}
		}
		if oaIsObject(schema) {
			tree := newOATree(d.root, ctx.ModelHref, skip).node(schema, 0)
			c.Tree = &tree
			c.RawHTML = schemacodegen.HighlightJSON(schemacodegen.Stringify(oaShallowRef(d.root, schema), "  "))
		}
		out = append(out, c)
	}
	return out
}

// example is a media type's example: its own, the first of its examples,
// else one generated from the schema.
func (d *oaDoc) example(m, schema oaVal, ex *oaExampler) (oaVal, string, bool) {
	if v, ok := m.Lookup("example"); ok {
		return v, "From the document.", true
	}
	if v, ok := oaFirstExample(d.root, oaGet(m, "examples")); ok {
		return v, "From the document (" + oaGet(m, "examples").Keys()[0] + ").", true
	}
	if v, ok := ex.example(schema); ok {
		return v, "Generated from the schema.", true
	}
	return oaVal{}, "", false
}

func oaIsJSONMedia(mt string) bool {
	mt = strings.ToLower(strings.TrimSpace(strings.SplitN(mt, ";", 2)[0]))
	return mt == "application/json" || strings.HasSuffix(mt, "+json") || mt == "*/*"
}

// oaHtmlText escapes text for a code block that takes highlighter output.
func oaHtmlText(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;").Replace(s)
}

// oaSafeHTTPURL is u when it is an absolute http(s) URL, else "".
func oaSafeHTTPURL(u string) string {
	p, err := url.Parse(u)
	if err != nil || (p.Scheme != "http" && p.Scheme != "https") || p.Host == "" {
		return ""
	}
	return u
}

// ── one model ──────────────────────────────────────────────────────────

// oaModelView is the detail of one model.
type oaModelView struct {
	Model       oaModel
	Description string
	Tree        oaNode
	Sig, ID     string
	ExampleHTML string
	RawHTML     string
}

func (d *oaDoc) model(m oaModel, ctx oaViewCtx) oaModelView {
	s := oaGet(oaGet(oaGet(d.root, "components"), "schemas"), m.Name)
	v := oaModelView{Model: m, Description: cmpOrString(oaStr(s, "description"), oaStr(s, "title")), Sig: "dmod" + strconv.Itoa(m.N), ID: m.bodyID()}
	v.Tree = newOATree(d.root, ctx.ModelHref, "").node(s, 0)
	v.Tree.Description = ""
	if ex, ok := newOAExampler(d.root, "").example(s); ok {
		v.ExampleHTML = schemacodegen.HighlightJSON(schemacodegen.Stringify(ex, "  "))
	}
	v.RawHTML = schemacodegen.HighlightJSON(schemacodegen.Stringify(s, "  "))
	return v
}

// downloadName is the SPA's file name for the spec: the info title as a
// slug (the application id when there is none), the version, then
// "-openapi.json".
func downloadName(title, fallback, version string) string {
	if title == "" {
		title = fallback
	}
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(title) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
	}
	name := strings.Trim(b.String(), "-")
	if name == "" {
		name = "openapi"
	}
	if version != "" {
		name += "-" + version
	}
	return name + "-openapi.json"
}
