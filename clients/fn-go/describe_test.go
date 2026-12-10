//go:build !wasip1

package fn

import (
	"encoding/json"
	"strings"
	"testing"
)

// TestDescribeGolden pins the exact describe JSON shape (plan §5.4) for a
// function exercising every declaration kind, including the optional
// endpoint fields and an explicit maxBodyBytes: 0 (which must be present,
// not omitted, distinguishing "declared zero" from "not declared").
func TestDescribeGolden(t *testing.T) {
	resetRegistry()

	Webhook("POST /events/order-created", noopHandler)
	Platform("GET /api/orders/{id}", noopHandler, CORS(CORSConfig{Origins: []string{"https://app.acme.com"}}))
	Open("GET /healthz", noopHandler, MaxBody(0))

	Subscribe("orders:order:order:created", "/events/order-created", Mode("IMMEDIATE"), MaxRetries(3))
	Schedule("0 */5 * * * *", "/events/tick", Timezone("UTC"))

	Config("GREETING")
	Secret("STRIPE_KEY")
	DB("main")
	HTTPAllow("api.stripe.com", "*.acme.com")
	Emits("orders:order:order:shipped")
	Dispatches("orders.invoice-logger", "/deliver", DispatchConnection("yard-conn"))
	Dispatches("orders.invoice-logger", "/pooled", DispatchPool("yard-process-pool"), DispatchConnection("yard-conn"))

	got := describeJSON()

	want := `{
	  "abi": 1,
	  "endpoints": [
	    {"method": "POST", "path": "/events/order-created", "auth": "webhook"},
	    {"method": "GET", "path": "/api/orders/{id}", "auth": "platform",
	     "cors": {"origins": ["https://app.acme.com"]}},
	    {"method": "GET", "path": "/healthz", "auth": "none", "maxBodyBytes": 0}
	  ],
	  "subscriptions": [
	    {"eventType": "orders:order:order:created", "path": "/events/order-created",
	     "mode": "IMMEDIATE", "maxRetries": 3}
	  ],
	  "schedules": [{"cron": "0 */5 * * * *", "timezone": "UTC", "path": "/events/tick"}],
	  "config": ["GREETING"], "secrets": ["STRIPE_KEY"], "db": ["main"],
	  "httpAllow": ["api.stripe.com", "*.acme.com"], "emits": ["orders:order:order:shipped"],
	  "dispatches": [{"target": "orders.invoice-logger", "path": "/deliver", "connection": "yard-conn"},
	    {"target": "orders.invoice-logger", "path": "/pooled", "pool": "yard-process-pool", "connection": "yard-conn"}]
	}`

	assertJSONEqual(t, got, []byte(want))
}

// TestDescribeOmitsEmptyOptionalArrays checks that a function with only
// endpoints declared omits subscriptions/schedules/config/secrets/db/
// httpAllow/emits entirely, while endpoints is still present (possibly
// empty) per the task's decision: "Omit empty optional fields; arrays may
// be empty" — endpoints is the one required, always-present array.
func TestDescribeOmitsEmptyOptionalArrays(t *testing.T) {
	resetRegistry()
	Open("GET /healthz", noopHandler)

	var doc map[string]json.RawMessage
	if err := json.Unmarshal(describeJSON(), &doc); err != nil {
		t.Fatalf("unmarshal describe: %v", err)
	}
	for _, key := range []string{"subscriptions", "schedules", "config", "secrets", "db", "httpAllow", "emits", "dispatches"} {
		if _, ok := doc[key]; ok {
			t.Errorf("describe: field %q present but should be omitted when empty", key)
		}
	}
	if _, ok := doc["endpoints"]; !ok {
		t.Error("describe: endpoints field missing")
	}
}

func TestDescribeNoEndpointsIsEmptyArray(t *testing.T) {
	resetRegistry()
	var doc struct {
		Endpoints []json.RawMessage `json:"endpoints"`
	}
	if err := json.Unmarshal(describeJSON(), &doc); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if doc.Endpoints == nil {
		t.Error("describe: endpoints should be an empty array, not null/omitted, when no endpoints are declared")
	}
}

func TestWebhookNonPostPanics(t *testing.T) {
	resetRegistry()
	defer func() {
		if recover() == nil {
			t.Error("Webhook with a non-POST method: want panic, got none")
		}
	}()
	Webhook("GET /events/x", noopHandler)
}

func TestAnyClientDescribe(t *testing.T) {
	resetRegistry()
	Platform("GET /api/catalog", noopHandler, AnyClient())
	Platform("GET /api/orders/{id}", noopHandler)
	want := `{"abi":1,"endpoints":[
	  {"method":"GET","path":"/api/catalog","auth":"platform","reach":"any"},
	  {"method":"GET","path":"/api/orders/{id}","auth":"platform"}]}`
	assertJSONEqual(t, describeJSON(), []byte(want))
	if strings.Contains(string(describeJSON()), `"reach":"client"`) {
		t.Error("describe must never write reach client")
	}
}

func TestAnyClientOnNonPlatformPanics(t *testing.T) {
	for name, register := range map[string]func(){
		"webhook": func() { Webhook("POST /events/x", noopHandler, AnyClient()) },
		"open":    func() { Open("GET /healthz", noopHandler, AnyClient()) },
	} {
		t.Run(name, func(t *testing.T) {
			resetRegistry()
			defer func() {
				if recover() == nil {
					t.Errorf("AnyClient on %s: want panic, got none", name)
				}
			}()
			register()
		})
	}
}

func TestWebhookPostOK(t *testing.T) {
	resetRegistry()
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("Webhook with POST: unexpected panic: %v", r)
		}
	}()
	Webhook("POST /events/x", noopHandler)
}

func TestEndpointPatternWithoutMethodPanics(t *testing.T) {
	resetRegistry()
	defer func() {
		if recover() == nil {
			t.Error("Open with a method-less pattern: want panic, got none")
		}
	}()
	Open("/healthz", noopHandler)
}

func TestEndpointNilHandlerPanics(t *testing.T) {
	resetRegistry()
	defer func() {
		if recover() == nil {
			t.Error("Open with a nil handler: want panic, got none")
		}
	}()
	Open("GET /healthz", nil)
}

// assertJSONEqual compares two JSON documents for structural equality
// (ignoring key order and formatting).
func assertJSONEqual(t *testing.T, got, want []byte) {
	t.Helper()
	var gv, wv any
	if err := json.Unmarshal(got, &gv); err != nil {
		t.Fatalf("got is not valid JSON: %v\n%s", err, got)
	}
	if err := json.Unmarshal(want, &wv); err != nil {
		t.Fatalf("want is not valid JSON: %v\n%s", err, want)
	}
	gb, _ := json.Marshal(gv)
	wb, _ := json.Marshal(wv)
	if string(gb) != string(wb) {
		t.Errorf("describe JSON mismatch:\n got: %s\nwant: %s", got, want)
	}
}

// A dispatch declaration without a connection fails at registration (so
// build, describe and deploy all fail) with a message naming the entry.
func TestDispatchesRequiresAConnection(t *testing.T) {
	resetRegistry()
	for name, opts := range map[string][]DispatchOption{
		"none":       nil,
		"pool only":  {DispatchPool("tower-pool")},
		"empty code": {DispatchConnection("")},
	} {
		func() {
			defer func() {
				r := recover()
				msg, _ := r.(string)
				if !strings.Contains(msg, `Dispatches("orders.logger", "/deliver") declares no connection`) {
					t.Errorf("%s: panic = %v, want the missing-connection message", name, r)
				}
			}()
			Dispatches("orders.logger", "/deliver", opts...)
		}()
	}
	if len(reg.dispatches) != 0 {
		t.Errorf("a refused declaration was registered: %+v", reg.dispatches)
	}
}

// A subscription's pool and connection are in describe only when declared.
func TestDescribeSubscriptionPoolAndConnection(t *testing.T) {
	resetRegistry()
	Webhook("POST /events/order-created", noopHandler)
	Subscribe("orders:order:order:created", "/events/order-created",
		SubPool("orders-pool"), SubConnection("orders-conn"))
	Subscribe("orders:order:order:shipped", "/events/order-created")

	var doc struct {
		Subscriptions []map[string]json.RawMessage `json:"subscriptions"`
	}
	if err := json.Unmarshal(describeJSON(), &doc); err != nil {
		t.Fatalf("unmarshal describe: %v", err)
	}
	if len(doc.Subscriptions) != 2 {
		t.Fatalf("subscriptions = %d, want 2", len(doc.Subscriptions))
	}
	if got := string(doc.Subscriptions[0]["pool"]); got != `"orders-pool"` {
		t.Errorf("pool = %s, want \"orders-pool\"", got)
	}
	if got := string(doc.Subscriptions[0]["connection"]); got != `"orders-conn"` {
		t.Errorf("connection = %s, want \"orders-conn\"", got)
	}
	for _, key := range []string{"pool", "connection"} {
		if _, ok := doc.Subscriptions[1][key]; ok {
			t.Errorf("undeclared %s is present in describe", key)
		}
	}
}
