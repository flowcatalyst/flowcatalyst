package pages

import (
	"encoding/json"
	"flag"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype"
)

var updateSnippets = flag.Bool("update-snippets", false, "rewrite testdata/event_snippets/*.golden")

// snippetOrderSchema is a realistic event schema: required and optional
// members, an enum, formats, a nested object, an array of objects, a map
// and a nullable member.
const snippetOrderSchema = `{
  "type": "object",
  "properties": {
    "orderId": {"type": "string", "example": "ord_0HZXEQ5Y8JY5Z"},
    "customerId": {"type": "string"},
    "status": {"type": "string", "enum": ["PLACED", "PAID"]},
    "total": {"type": "number", "example": 129.95},
    "currency": {"type": "string", "default": "EUR"},
    "placedAt": {"type": "string", "format": "date-time"},
    "lines": {
      "type": "array",
      "items": {
        "type": "object",
        "properties": {
          "sku": {"type": "string", "example": "SKU-42"},
          "quantity": {"type": "integer", "example": 2},
          "unitPrice": {"type": "number"}
        },
        "required": ["sku", "quantity"]
      }
    },
    "shippingAddress": {
      "type": "object",
      "properties": {"street": {"type": "string"}, "city": {"type": "string"}, "postcode": {"type": "string"}},
      "required": ["street", "city"]
    },
    "giftNote": {"type": ["string", "null"]},
    "attributes": {"type": "object", "additionalProperties": {"type": "string"}},
    "express": {"type": "boolean"}
  },
  "required": ["orderId", "customerId", "status", "total", "placedAt", "lines"]
}`

func snippetOrderEventType(clientScoped bool) *eventtype.EventType {
	e := et("evt_1", "orders:sales:order:placed", "Order placed", eventtype.StatusCurrent,
		spec("1.0", eventtype.SpecDeprecated, orderSchema), spec("2.0", eventtype.SpecCurrent, snippetOrderSchema))
	e.ClientScoped = clientScoped
	return &e
}

func snippetOrderInput(t *testing.T, clientScoped bool) snippetInput {
	t.Helper()
	e := snippetOrderEventType(clientScoped)
	in := newSnippetInput(e.Code, e.ClientScoped, snipGenerate(snippetOrderSchema, e.Code))
	if in.GoTypes == nil {
		t.Fatalf("the generated Go does not parse:\n%s", in.Gen.Go)
	}
	return in
}

func TestEventSnippetNames(t *testing.T) {
	in := snippetOrderInput(t, false)
	for got, want := range map[string]string{
		in.TSType: "OrderPlacedData", in.PHPClass: "OrderPlacedData", in.PHPNamespace: `Flowcatalyst\Events\Orders\Sales\Order`,
		in.JavaClass: "OrderPlacedData", in.JavaPackage: "com.orders.events.sales.order", in.PyClass: "OrderPlacedData",
		in.GoPkg: "order", in.GoTypes.root: "OrderPlacedData",
		in.Source: "orders:sales", in.EntityID: "ord_0HZXEQ5Y8JY5Z", in.Subject: "sales.order.ord_0HZXEQ5Y8JY5Z", in.Group: "sales:order:ord_0HZXEQ5Y8JY5Z",
	} {
		if got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
	if len(in.PHPParams) != 11 || in.PHPParams[1] != (snipNamedType{"string", "customerId"}) {
		t.Errorf("PHP params: %v", in.PHPParams)
	}
	if len(in.JavaComponents) != 11 || in.JavaComponents[3] != (snipNamedType{"double", "total"}) {
		t.Errorf("Java components: %v", in.JavaComponents)
	}
}

// One golden file per tab, for the realistic order event (client scoped, so
// the client members show).
func TestEventSnippetGolden(t *testing.T) {
	in := snippetOrderInput(t, true)
	for name, text := range map[string]string{
		"send.ts": snipSendTypeScript(in), "send.php": snipSendLaravel(in), "send.java": snipSendJava(in),
		"send.go": snipSendGo(in), "send.py": snipSendPython(in), "send.sh": snipSendHTTP(in),
		"delivery.http": snipDeliveryRequest(in), "receive.ts": snipReceiveTypeScript(in), "receive.php": snipReceiveLaravel(in),
		"receive.java": snipReceiveJava(in), "receive.go": snipReceiveGo(in), "receive.py": snipReceivePython(in),
	} {
		path := filepath.Join("testdata", "event_snippets", name+".golden")
		if *updateSnippets {
			if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
				t.Fatal(err)
			}
			continue
		}
		want, err := os.ReadFile(path) //nolint:gosec // G304: a fixed testdata path
		if err != nil {
			t.Fatalf("%s: %v (run with -update-snippets)", name, err)
		}
		if text != string(want) {
			t.Errorf("%s differs from %s (run with -update-snippets to accept):\n%s", name, path, text)
		}
	}
}

// mustParseGo parses a Go snippet as a file.
func mustParseGo(t *testing.T, name, src string) {
	t.Helper()
	if _, err := parser.ParseFile(token.NewFileSet(), name, src, parser.AllErrors); err != nil {
		t.Errorf("%s does not parse: %v\n%s", name, err, src)
	}
}

// heredocJSON is the body between `<<'JSON'` and the closing JSON line.
func heredocJSON(t *testing.T, sh string) string {
	t.Helper()
	_, rest, ok := strings.Cut(sh, "<<'JSON'\n")
	body, _, ok2 := strings.Cut(rest, "\nJSON\n")
	if !ok || !ok2 {
		t.Fatalf("no heredoc body:\n%s", sh)
	}
	return body
}

func TestEventSnippetsAreValidCode(t *testing.T) {
	for _, clientScoped := range []bool{false, true} {
		in := snippetOrderInput(t, clientScoped)
		mustParseGo(t, "send.go", snipSendGo(in))
		mustParseGo(t, "receive.go", snipReceiveGo(in))

		body := heredocJSON(t, snipSendHTTP(in))
		var create map[string]json.RawMessage
		if err := json.Unmarshal([]byte(body), &create); err != nil {
			t.Fatalf("POST /api/events body: %v\n%s", err, body)
		}
		// Exactly CreateEventRequest's members (huma refuses unknown ones).
		members := map[string]bool{
			"eventType": true, "source": true, "subject": true, "data": true, "messageGroup": true, "correlationId": true,
			"causationId": true, "deduplicationId": true, "clientId": true, "contextData": true,
		}
		for k := range create {
			if !members[k] {
				t.Errorf("POST /api/events has no member %q", k)
			}
		}
		if _, ok := create["clientId"]; ok != clientScoped {
			t.Errorf("clientId sent = %v for clientScoped %v", ok, clientScoped)
		}

		_, env, ok := strings.Cut(snipDeliveryRequest(in), "\n\n")
		var delivery map[string]any
		if err := json.Unmarshal([]byte(env), &delivery); !ok || err != nil {
			t.Fatalf("delivery body: %v\n%s", err, env)
		}
		if delivery["type"] != "orders:sales:order:placed" || delivery["subject"] != "sales.order.ord_0HZXEQ5Y8JY5Z" {
			t.Errorf("delivery envelope: %v", delivery)
		}
		if _, ok := delivery["clientCode"]; ok != clientScoped {
			t.Errorf("clientCode in the envelope = %v for clientScoped %v", ok, clientScoped)
		}
		// The sample payload is the Example tab's, member for member.
		data, _ := json.Marshal(delivery["data"])
		var example any
		_ = json.Unmarshal([]byte(in.Gen.Example), &example)
		want, _ := json.Marshal(example)
		if string(data) != string(want) {
			t.Errorf("delivery data %s, want the example %s", data, want)
		}
	}
}

// Every schema schemacodegen is tested with: the Go snippets parse, the
// JSON bodies are JSON, and nothing panics.
func TestEventSnippetsEverySchema(t *testing.T) {
	dir := filepath.Join("..", "..", "schemacodegen", "testdata", "schemas")
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no schemas in %s: %v", dir, err)
	}
	codes := []string{"orders:sales:order:placed", "platform:iam:time:created", "solo", "a:b"}
	for _, f := range files {
		src, err := os.ReadFile(f) //nolint:gosec // G304: testdata
		if err != nil {
			t.Fatal(err)
		}
		for _, code := range codes {
			name := filepath.Base(f) + " " + code
			in := newSnippetInput(code, true, snipGenerate(string(src), code))
			for _, s := range []string{
				snipSendTypeScript(in), snipSendLaravel(in), snipSendJava(in), snipReceiveTypeScript(in),
				snipReceiveLaravel(in), snipReceiveJava(in), snipReceivePython(in), snipSendPython(in),
			} {
				if !strings.Contains(s, code) && !strings.Contains(s, in.webhookPath()) {
					t.Errorf("%s: a snippet names neither the event nor its route:\n%s", name, s)
				}
			}
			if in.GoTypes != nil {
				mustParseGo(t, name+" send.go", snipSendGo(in))
				mustParseGo(t, name+" receive.go", snipReceiveGo(in))
			}
			if body := heredocJSON(t, snipSendHTTP(in)); !json.Valid([]byte(body)) {
				t.Errorf("%s: POST /api/events body is not JSON:\n%s", name, body)
			}
			if _, env, _ := strings.Cut(snipDeliveryRequest(in), "\n\n"); !json.Valid([]byte(env)) {
				t.Errorf("%s: delivery body is not JSON:\n%s", name, env)
			}
		}
	}
}

func TestEventSnippetGoPackageClash(t *testing.T) {
	in := newSnippetInput("platform:iam:time:created", false, snipGenerate(snippetOrderSchema, "platform:iam:time:created"))
	send := snipSendGo(in)
	mustParseGo(t, "send.go", send)
	mustContain(t, send, `timeevents "example.com/yourapp/events/time"`, "data         timeevents.TimeCreatedData", `"time"`)
}

func TestEventSnippetLiterals(t *testing.T) {
	n, err := snipParseJSON(`{"b": 1, "a": "it's \\ \"q\"\n", "z": [1, 2.5, null], "o": {}}`)
	if err != nil {
		t.Fatal(err)
	}
	if got := n.keys; strings.Join(got, ",") != "b,a,z,o" {
		t.Errorf("member order not kept: %v", got)
	}
	a, _ := n.get("a")
	for got, want := range map[string]string{
		snipPHPString(a.s):              `'it\'s \\ "q"` + "\n'",
		snipJavaString(a.s):             `"it's \\ \"q\"\n"`,
		snipJSON(a.s):                   `"it's \\ \"q\"\n"`,
		snipJavaString("\x01<&>\u2028"): "\"\\001<&>\u2028\"",
		snipJSON("<&>"):                 `"<&>"`,
	} {
		if got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	if got := snipTS(n, ""); !strings.Contains(got, "z: [1, 2.5, null],") || !strings.Contains(got, "o: {},") {
		t.Errorf("TypeScript literal:\n%s", got)
	}
	j := &snipJava{}
	if got := j.value("List<Double>", mustGet(t, n, "z"), ""); got != "java.util.Arrays.asList(1.0, 2.5, null)" {
		t.Errorf("Java list with a null: %s", got)
	}
	if got := j.value("Map<String, Object>", n, ""); !strings.Contains(got, `Map.of(`) || !strings.Contains(got, `"o", Map.of()`) {
		t.Errorf("Java map: %s", got)
	}
}

func mustGet(t *testing.T, n *jnode, key string) *jnode {
	t.Helper()
	v, ok := n.get(key)
	if !ok {
		t.Fatalf("no member %q", key)
	}
	return v
}

// The drawer shows the CURRENT version's samples, send and receive tabs.
func TestEventTypeDrawerSnippets(t *testing.T) {
	h := newETHarness()
	h.store.ets[0].SpecVersions = append(h.store.ets[0].SpecVersions[:1:1], spec("2.0", eventtype.SpecFinalising, snippetOrderSchema))
	body := h.do(t, anchorAdmin(), req{target: "/ui/event-types/evt_1", datastar: true})
	mustContain(t, body, "Samples (v1.0, CURRENT)", "Send this event", "Receive this event",
		`data-signals:et-sample-tab="&#39;example&#39;"`, `id="et-sample-example"`, `id="et-sample-go"`,
		`data-signals:et-send-tab="&#39;typescript&#39;"`, `id="et-send-laravel"`, `id="et-send-http"`,
		`data-signals:et-receive-tab="&#39;delivery&#39;"`, `id="et-receive-python"`,
		"PgOutboxDriver", "verifyDeliverySignature", "WebhookSignature", "outboxsql", "FlowCatalyst-Outcome")
	// The FINALISING 2.0 is not the CURRENT version: its members are not sampled.
	mustNotContain(t, body, "placedAt")

	none := h.do(t, anchorAdmin(), req{target: "/ui/event-types/evt_5", datastar: true})
	mustNotContain(t, none, "Send this event")
}
