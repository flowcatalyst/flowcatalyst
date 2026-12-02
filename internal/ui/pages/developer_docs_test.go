package pages

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/openapispecs"
)

const devRichSpec = `{"openapi":"3.1.0",
 "info":{"title":"Rich","version":"2","contact":{"name":"Team","email":"team@example.com"},"license":{"name":"MIT"}},
 "servers":[{"url":"https://{env}.api.test/v1","variables":{"env":{"default":"eu"}},"description":"Production"},{"url":"/sandbox"}],
 "components":{
  "securitySchemes":{"bearer":{"type":"http","scheme":"bearer","bearerFormat":"JWT"},"key":{"type":"apiKey","in":"header","name":"X-Api-Key"}},
  "schemas":{
   "Base":{"type":"object","required":["id"],"properties":{"id":{"type":"string","readOnly":true,"description":"The id"},"createdAt":{"type":"string","format":"date-time"}}},
   "Pet":{"description":"A pet","allOf":[{"$ref":"#/components/schemas/Base"},{"type":"object","required":["name","kind"],"properties":{
      "name":{"type":"string","minLength":1,"maxLength":64,"pattern":"^[a-z]+$","example":"rex"},
      "kind":{"type":"string","enum":["DOG","CAT"]},
      "age":{"type":["integer","null"],"minimum":0,"maximum":40},
      "tags":{"type":"array","items":{"type":"string"},"maxItems":5,"uniqueItems":true},
      "owner":{"anyOf":[{"$ref":"#/components/schemas/Owner"},{"type":"null"}],"description":"Who owns it"},
      "toy":{"oneOf":[{"$ref":"#/components/schemas/Ball"},{"$ref":"#/components/schemas/Stick"}],"discriminator":{"propertyName":"type"}},
      "attrs":{"type":"object","additionalProperties":{"type":"integer"}},
      "secret":{"type":"string","writeOnly":true},
      "legacy":{"type":"string","deprecated":true,"default":"x"}}}]},
   "Owner":{"type":"object","properties":{"email":{"type":"string","format":"email"},"pets":{"type":"array","items":{"$ref":"#/components/schemas/Pet"}}}},
   "Ball":{"type":"object","properties":{"type":{"const":"ball"}}},
   "Stick":{"type":"object","properties":{"type":{"const":"stick"},"length":{"type":"number","exclusiveMinimum":0}}}}},
 "security":[{"bearer":[]}],
 "paths":{
  "/pets/{petId}":{
   "put":{"operationId":"updatePet","tags":["pets"],
    "parameters":[{"name":"petId","in":"path","required":true,"schema":{"type":"string"},"example":"pet 1"},{"name":"dryRun","in":"query","required":true,"schema":{"type":"boolean"}},{"name":"verbose","in":"query","schema":{"type":"boolean"}}],
    "requestBody":{"required":true,"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Pet"},"examples":{"rex":{"summary":"Rex","value":{"name":"it's \"rex\" \\ <b>","kind":"DOG"}}}}}},
    "responses":{"200":{"description":"Updated","headers":{"ETag":{"description":"Version","schema":{"type":"string"}}},"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Pet"}}}}}},
   "delete":{"operationId":"deletePet","security":[],"tags":["pets"],"parameters":[{"name":"petId","in":"path","required":true,"schema":{"type":"string"}}],"responses":{"204":{"description":"Gone"}}}},
  "/pets":{"post":{"operationId":"createPet","tags":["pets"],"security":[{"key":[]}],"requestBody":{"content":{"application/json":{"schema":{"$ref":"#/components/schemas/Pet"}}}},"responses":{"201":{"description":"Created"}}}},
  "/upload":{"post":{"operationId":"upload","tags":["files"],"requestBody":{"content":{"image/png":{"schema":{"type":"string","format":"binary"}}}},"responses":{"204":{"description":"ok"}}}}
 }}`

func richDoc(t *testing.T) *oaDoc {
	t.Helper()
	doc, err := parseOpenAPI([]byte(devRichSpec))
	if err != nil {
		t.Fatal(err)
	}
	return doc
}

func childNamed(t *testing.T, n oaNode, name string) oaNode {
	t.Helper()
	for _, c := range n.Children {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no member %q in %+v", name, n)
	return oaNode{}
}

func childNames(n oaNode) []string {
	var out []string
	for _, c := range n.Children {
		out = append(out, c.Name)
	}
	return out
}

func TestOpenAPIInfo(t *testing.T) {
	doc := richDoc(t)
	if doc.Contact != "Team · team@example.com" || doc.License != "MIT" {
		t.Errorf("contact %q license %q", doc.Contact, doc.License)
	}
	if len(doc.Servers) != 2 || doc.Servers[0].URL != "https://eu.api.test/v1" || doc.Servers[0].Description != "Production" {
		t.Errorf("servers = %+v", doc.Servers)
	}
	if len(doc.Schemes) != 2 || doc.Schemes[0].Kind != "HTTP bearer (JWT)" || doc.Schemes[1].Kind != "API key in header X-Api-Key" {
		t.Errorf("schemes = %+v", doc.Schemes)
	}
	if !slices.Equal(doc.Security, []string{"bearer"}) {
		t.Errorf("security = %v", doc.Security)
	}
	// Undeclared tags sort by name; operations by path, then method.
	if doc.Groups[1].Name != "pets" || doc.Groups[1].Ops[0].Anchor != "op-createPet" || doc.Groups[1].Ops[1].Anchor != "op-updatePet" || doc.Groups[1].Ops[2].Anchor != "op-deletePet" {
		t.Errorf("groups = %+v", doc.Groups)
	}
	var models []string
	for _, m := range doc.Models {
		models = append(models, m.Name)
	}
	if !slices.Equal(models, []string{"Ball", "Base", "Owner", "Pet", "Stick"}) {
		t.Errorf("models = %v", models)
	}

	// The base URL: the first server; a relative one against the request.
	r := httptest.NewRequest(http.MethodGet, "https://console.test/ui", nil)
	if got := devBaseURL(doc, r); got != "https://eu.api.test/v1" {
		t.Errorf("base = %q", got)
	}
	doc.Servers = doc.Servers[1:]
	if got := devBaseURL(doc, r); got != "https://console.test/sandbox" {
		t.Errorf("relative base = %q", got)
	}
	doc.Servers = nil
	r.Header.Set("X-Forwarded-Proto", "https")
	if got := devBaseURL(doc, httptest.NewRequest(http.MethodGet, "/ui", nil)); got != "http://example.com" {
		t.Errorf("no server = %q", got)
	}
}

func TestOpenAPISchemaTree(t *testing.T) {
	doc := richDoc(t)
	href := func(name string) string { return "#m-" + name }
	op := doc.operation(doc.byAnchor["op-updatePet"], oaViewCtx{Base: "https://api.test", ModelHref: href})

	req := op.Body.Media[0].Tree
	// allOf merged in document order; the read-only id is left out of the request.
	if got := childNames(*req); !slices.Equal(got, []string{"createdAt", "name", "kind", "age", "tags", "owner", "toy", "attrs", "secret", "legacy"}) {
		t.Fatalf("request members = %v", got)
	}
	if devTypeText(req.Type) != "Pet" || req.Type[0].Href != "#m-Pet" || req.Description != "A pet" {
		t.Errorf("root = %+v", req)
	}
	name := childNamed(t, *req, "name")
	if !name.Required || !slices.Contains(name.Facts, oaFact{"Length", "1–64"}) || !slices.Contains(name.Facts, oaFact{"Pattern", "^[a-z]+$"}) || !slices.Contains(name.Facts, oaFact{"Example", `"rex"`}) {
		t.Errorf("name = %+v", name)
	}
	if kind := childNamed(t, *req, "kind"); !kind.Required || !slices.Equal(kind.Enum, []string{"DOG", "CAT"}) {
		t.Errorf("kind = %+v", kind)
	}
	if age := childNamed(t, *req, "age"); !age.Nullable || devTypeText(age.Type) != "integer" || !slices.Contains(age.Facts, oaFact{"Minimum", "≥ 0"}) || !slices.Contains(age.Facts, oaFact{"Maximum", "≤ 40"}) {
		t.Errorf("age = %+v", age)
	}
	if tags := childNamed(t, *req, "tags"); devTypeText(tags.Type) != "array<string>" || !slices.Contains(tags.Facts, oaFact{"Items", "≤ 5"}) || !slices.Contains(tags.Facts, oaFact{"Items", "unique"}) {
		t.Errorf("tags = %+v", tags)
	}
	owner := childNamed(t, *req, "owner")
	if !owner.Nullable || owner.Description != "Who owns it" || devTypeText(owner.Type) != "Owner" || owner.Type[0].Href != "#m-Owner" {
		t.Errorf("owner = %+v", owner)
	}
	// Pet -> owner -> Owner -> pets -> Pet: cut where it recurses.
	pets := childNamed(t, owner, "pets")
	if devTypeText(pets.Type) != "array<Pet>" || !strings.Contains(pets.Note, "recursive") || len(pets.Children) != 0 {
		t.Errorf("pets = %+v", pets)
	}
	toy := childNamed(t, *req, "toy")
	if toy.Combinator != "One of" || len(toy.Children) != 2 || toy.Children[0].Label != "Option 1" || devTypeText(toy.Children[1].Type) != "Stick" ||
		!slices.Contains(toy.Facts, oaFact{"Discriminator", "type"}) {
		t.Errorf("toy = %+v", toy)
	}
	if length := childNamed(t, toy.Children[1], "length"); !slices.Contains(length.Facts, oaFact{"Minimum", "> 0"}) {
		t.Errorf("length = %+v", length)
	}
	if attrs := childNamed(t, *req, "attrs"); devTypeText(attrs.Type) != "map<string, integer>" {
		t.Errorf("attrs = %+v", attrs)
	}
	if legacy := childNamed(t, *req, "legacy"); !legacy.Deprecated || !slices.Contains(legacy.Facts, oaFact{"Default", `"x"`}) {
		t.Errorf("legacy = %+v", legacy)
	}

	// The response shows the read-only id and leaves out the write-only secret.
	resp := op.Responses[0].Media[0].Tree
	if got := childNames(*resp); !slices.Contains(got, "id") || slices.Contains(got, "secret") {
		t.Errorf("response members = %v", got)
	}
	if id := childNamed(t, *resp, "id"); !id.Required || !id.ReadOnly || id.Description != "The id" {
		t.Errorf("id = %+v", id)
	}
	if h := op.Responses[0].Headers; len(h) != 1 || h[0].Name != "ETag" || h[0].Description != "Version" {
		t.Errorf("headers = %+v", h)
	}

	// The request example is the document's; the response's is generated
	// (no read-only property is left out of a response).
	if m := op.Body.Media[0]; m.ExampleFrom != "From the document (rex)." || !strings.Contains(m.ExampleHTML, "rex") {
		t.Errorf("request example = %+v", m)
	}
	if m := op.Responses[0].Media[0]; m.ExampleFrom != "Generated from the schema." || !strings.Contains(m.ExampleHTML, `"id"`) || strings.Contains(m.ExampleHTML, `"secret"`) {
		t.Errorf("response example = %s", m.ExampleHTML)
	}
	if op.Security[0] != "bearer" {
		t.Errorf("security = %v", op.Security)
	}

	// A generated request example leaves the read-only id out.
	create := doc.operation(doc.byAnchor["op-createPet"], oaViewCtx{Base: "https://api.test"})
	if ex := create.Body.Media[0].ExampleHTML; strings.Contains(ex, `"id"`) || !strings.Contains(ex, `"createdAt"`) || !strings.Contains(ex, `"secret"`) {
		t.Errorf("generated request example = %s", ex)
	}
	// The model's own tree keeps every member.
	if m := doc.model(doc.byModel["Pet"], oaViewCtx{}); !slices.Contains(childNames(m.Tree), "id") || m.ExampleHTML == "" || m.RawHTML == "" {
		t.Errorf("model = %+v", m)
	}
}

func TestOpenAPIDepthAndBudget(t *testing.T) {
	// A deep chain of models is cut at the depth limit, with a link.
	var b strings.Builder
	b.WriteString(`{"openapi":"3.1.0","paths":{},"components":{"schemas":{`)
	for i := range 30 {
		if i > 0 {
			b.WriteString(",")
		}
		b.WriteString(`"M` + strconv.Itoa(i) + `":{"type":"object","properties":{"next":{"$ref":"#/components/schemas/M` + strconv.Itoa(i+1) + `"}}}`)
	}
	b.WriteString(`,"M30":{"type":"string"}}}}`)
	doc, err := parseOpenAPI([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	tree := newOATree(doc.root, func(n string) string { return "#" + n }, "").node(oaGet(oaGet(oaGet(doc.root, "components"), "schemas"), "M0"), 0)
	depth, n := 0, tree
	for len(n.Children) > 0 {
		n = n.Children[0]
		depth++
	}
	if depth > oaTreeMaxDepth+1 || !strings.Contains(n.Note, "Not expanded") || n.Type[0].Href == "" {
		t.Errorf("depth %d, last = %+v", depth, n)
	}
}

func TestDeveloperDocsSearchAndDeepLinks(t *testing.T) {
	h := newDevHarness()

	// The live search patches the list and the address, never the search box.
	d := h.do(t, devPortalUser(), req{target: devOrdersURL + "/operations?q=health", datastar: true})
	mustContain(t, d, `data: elements <div id="dev-docs-ops"`, "/health", "1 of 3 operations and 0 models match", `app_orders?q=health\u0026tab=api-docs`)
	mustNotContain(t, d, "List orders", `id="dev-docs-filter"`)
	// Several words, any case: each must match.
	mustContain(t, h.do(t, devPortalUser(), req{target: devOrdersURL + "?q=ORDERS+list"}), "1 of 3 operations", "List orders", `value="ORDERS list"`)
	mustContain(t, h.do(t, devPortalUser(), req{target: devOrdersURL + "?q=orderlist"}), "0 of 3 operations and 1 models match", `id="model-OrderList"`)
	// Without scripts the search lands on the page.
	rec := h.rec(t, devPortalUser(), req{target: devOrdersURL + "/operations?q=health"})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != devOrdersURL+"?q=health&tab=api-docs" {
		t.Errorf("native search: %d %q", rec.Code, rec.Header().Get("Location"))
	}

	// ?op= opens the operation with its detail in the page.
	page := h.do(t, devPortalUser(), req{target: devOrdersURL + "?op=op-post-orders"})
	mustContain(t, page, `<details id="op-post-orders" class="border-t border-border" open>`, `<div id="dev-op-2-body"`, "Request samples", "Request body")
	mustNotContain(t, page, `op=op-post-orders"`+` data-on:toggle__once`)
	// ?model= opens the models and that model.
	page = h.do(t, devPortalUser(), req{target: devOrdersURL + "?model=Order"})
	mustContain(t, page, `<details id="dev-models" class="fc-card-flush" open>`, `<details id="model-Order" class="border-t border-border" open>`, `<div id="dev-model-1-body"`, ">Schema<", "parent")
	// Unknown ones are ignored.
	mustNotContain(t, h.do(t, devPortalUser(), req{target: devOrdersURL + "?op=nope&model=nope"}), "Request samples", `id="dev-models" class="fc-card-flush" open`)

	// A model's detail: patched, or a page.
	mustContain(t, h.do(t, devPortalUser(), req{target: devOrdersURL + "/model?name=Order", datastar: true}), `data: elements <div id="dev-model-1-body"`, ">Example<", ">Raw<")
	mustContain(t, h.do(t, devPortalUser(), req{target: devOrdersURL + "/model?name=OrderList"}), "<title>OrderList · FlowCatalyst</title>", "array&lt;")
	if rec := h.rec(t, devPortalUser(), req{target: devOrdersURL + "/model?name=Nope"}); rec.Code != http.StatusNotFound {
		t.Errorf("unknown model: %d", rec.Code)
	}

	// The tab's lazy load still answers the whole panel.
	mustContain(t, h.do(t, devPortalUser(), req{target: devOrdersURL + "/tabs/api-docs", datastar: true}), `data: elements <div id="dev-docs"`, `id="dev-docs-filter"`)
}

// TestDeveloperDocsPlatformSpec renders the platform's own document (the
// committed lockfile, over a megabyte): the index, every operation and
// every model, and checks the index and an operation stay quick.
func TestDeveloperDocsPlatformSpec(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "api", "openapi.lock.json"))
	if err != nil {
		t.Skip("no lockfile:", err)
	}
	start := time.Now()
	doc, err := parseOpenAPICached(raw)
	if err != nil {
		t.Fatal(err)
	}
	parse := time.Since(start)
	if again, _ := parseOpenAPICached(raw); again != doc {
		t.Error("the parsed document is not cached")
	}
	if doc.Total < 300 || len(doc.Models) < 300 {
		t.Fatalf("operations %d models %d", doc.Total, len(doc.Models))
	}

	ctx := context.Background()
	app := devApp{ID: "app_platform", Code: "platform", Name: "Platform"}
	r := httptest.NewRequest(http.MethodGet, "/ui/developer/applications/app_platform", nil)
	h := &Developer{}

	start = time.Now()
	v := h.docsView(r, app, &openapispecs.OpenApiSpec{Version: "dev"}, doc, nil)
	var buf bytes.Buffer
	if err := devDocsPanel(v).Render(ctx, &buf); err != nil {
		t.Fatal(err)
	}
	index := time.Since(start)
	indexSize := buf.Len()

	links := devDocsLinks{appID: app.ID, doc: doc}
	var slowest time.Duration
	var slowestOp string
	var total time.Duration
	opSize := 0
	for _, g := range doc.Groups {
		for _, op := range g.Ops {
			if !op.First {
				continue
			}
			start := time.Now()
			view := doc.operation(op, oaViewCtx{Base: "https://platform.test", ModelHref: links.modelLink(op.Anchor), Permalink: links.permalink(op)})
			buf.Reset()
			if err := devOpBody(op, &view).Render(ctx, &buf); err != nil {
				t.Fatalf("%s: %v", op.Anchor, err)
			}
			if len(view.Samples) != 5 {
				t.Errorf("%s: %d samples", op.Anchor, len(view.Samples))
			}
			d := time.Since(start)
			total += d
			if d > slowest {
				slowest, slowestOp = d, op.Anchor
			}
			opSize = max(opSize, buf.Len())
		}
	}
	start = time.Now()
	for _, m := range doc.Models {
		buf.Reset()
		if err := devModelBody(doc.model(m, oaViewCtx{ModelHref: links.modelLink("")})).Render(ctx, &buf); err != nil {
			t.Fatalf("model %s: %v", m.Name, err)
		}
	}
	models := time.Since(start)
	t.Logf("platform spec: parse %v; index %v (%d KB); %d operations in %v (slowest %s %v, largest %d KB); %d models in %v",
		parse, index, indexSize/1024, len(doc.byAnchor), total, slowestOp, slowest, opSize/1024, len(doc.Models), models)

	// Generous bounds (the race detector is several times slower): the
	// point is that neither the index nor an operation grows out of hand.
	if index > 3*time.Second {
		t.Errorf("index took %v", index)
	}
	if slowest > 2*time.Second {
		t.Errorf("operation %s took %v", slowestOp, slowest)
	}
	if indexSize > 2<<20 {
		t.Errorf("index is %d bytes", indexSize)
	}
}
