package pages

import (
	"sort"
	"strconv"
	"strings"
)

// The send and receive snippets, one function per tab. Each uses only what
// its SDK has:
//
//   - TypeScript: OutboxManager, PgOutboxDriver.withTransaction and
//     CreateEventDto (clients/typescript-sdk/src/outbox); verifyDeliverySignature,
//     WebhookSignatureError and parseDelivery (src/webhook).
//   - Laravel: the Outbox facade (OutboxManager::createEvent) and
//     CreateEventDto (clients/laravel-sdk/src/Outbox); the flowcatalyst.webhook
//     middleware (Http/Middleware/ValidateWebhookSignature) and
//     Webhook\Delivery::fromRequest.
//   - Java: JdbcOutboxDriver.withTransaction, OutboxManager, CreateEventDto
//     (io.flowcatalyst.sdk.outbox); WebhookSignature.check and Delivery.parse
//     (…sdk.webhook).
//   - Go: outboxsql.NewWriter / Writer.WriteEvent with a usecase.DomainEvent
//     (pkg/fcsdk/outboxsql, examples/outbox-sql); webhook.ValidatorFromEnv /
//     Validator.Validate and ParseDelivery (pkg/fcsdk/webhook).
//   - Python: OutboxManager, DbApiOutboxDriver and CreateEventDto
//     (flowcatalyst.outbox) on psycopg 3; verify_delivery_signature,
//     WebhookSignatureError and parse_delivery (flowcatalyst.webhook).
//
// The delivery they receive is POST /api/dispatch/process's request to the
// subscription's target (internal/platform/dispatchjob/processing:
// buildRequest, buildPayloadWithGroup); the answers are the ones its exchange
// and advance act on (docs/wire-contract.md "Mediation response").

const (
	snipAnswerComment = "Answer 2xx when done (an empty body or {\"ack\": true}).\n" +
		"Not now: 2xx {\"ack\": false, \"notBefore\": \"<RFC 3339>\", \"delaySeconds\": n}, or 429 with\n" +
		"Retry-After: the platform delivers again then, without spending a retry.\n" +
		"Never: 422 with \"FlowCatalyst-Outcome: reject\" fails the job without retrying.\n" +
		"Anything else (5xx, other 4xx, a timeout) is retried with backoff."
	snipIDComment       = "the dispatch job id: the same on every retry, so handle the delivery idempotently on it"
	snipSignatureReject = "A bad signature answers 401, which fails the job at once (no retries):\nfix the signing secret, then requeue the job."
)

// comment prefixes every line of text with prefix.
func snipComment(prefix, indent, text string) string {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = indent + prefix + " " + l
	}
	return strings.Join(lines, "\n") + "\n"
}

// webhookPath is the receiving route of the examples: /webhooks/<aggregate>-<event>.
func (in snippetInput) webhookPath() string {
	segs := strings.Split(in.Code, ":")
	var parts []string
	for _, s := range segs[min(2, len(segs)-1):] {
		if p := strings.Map(func(r rune) rune {
			switch {
			case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-':
				return r
			case r >= 'A' && r <= 'Z':
				return r + 'a' - 'A'
			}
			return '-'
		}, s); p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return "/webhooks/flowcatalyst"
	}
	return "/webhooks/" + strings.Join(parts, "-")
}

// ── send ───────────────────────────────────────────────────────────────

func snipSendTypeScript(in snippetInput) string {
	var b strings.Builder
	b.WriteString(`import { Pool } from "pg";
import { CreateEventDto, OutboxManager, PgOutboxDriver } from "@flowcatalyst/sdk";
` + snipTSImport(in) + `
const pool = new Pool({ connectionString: process.env.DATABASE_URL });
const driver = new PgOutboxDriver(pool);
// The outbox rows' client_id: your platform client id.
const outbox = new OutboxManager(driver, ` + snipJSON(snipClientID) + `);

const data = ` + snipTS(in.Data, "") + snipTSSatisfies(in) + `;

// The row commits (or rolls back) with your own writes on tx; the outbox
// poller (fcdev outbox locally) forwards it to FlowCatalyst.
await driver.withTransaction(async (tx) => {
  // await tx.query("UPDATE ... WHERE id = $1", [id]);
  await outbox.createEvent(
    CreateEventDto.create(` + snipJSON(in.Code) + `, data)`)
	if in.Source != "" {
		b.WriteString("\n      .withSource(" + snipJSON(in.Source) + ")")
	}
	if in.Subject != "" {
		b.WriteString("\n      .withSubject(" + snipJSON(in.Subject) + ")")
		b.WriteString("\n      .withMessageGroup(" + snipJSON(in.Group) + ")")
	}
	if in.ClientScoped {
		b.WriteString("\n      // the client the event belongs to\n      .withClientCode(" + snipJSON(snipClientCode) + ")")
	}
	b.WriteString(",\n    tx,\n  );\n});\n")
	return b.String()
}

func snipSendLaravel(in snippetInput) string {
	var b strings.Builder
	b.WriteString("<?php\n\n" + snipPHPUse(in) + `use FlowCatalyst\Facades\Outbox;
use FlowCatalyst\Outbox\DTOs\CreateEventDto;
use Illuminate\Support\Facades\DB;

$data = ` + snipPHPConstruct(in) + `;

// The row commits (or rolls back) with your own writes; the outbox poller
// (fcdev outbox locally) forwards it to FlowCatalyst.
DB::transaction(function () use ($data) {
    // ... your own writes ...
    Outbox::createEvent(
        CreateEventDto::create(` + snipPHPString(in.Code) + `, ` + snipPHPData(in) + `)`)
	if in.Source != "" {
		b.WriteString("\n            ->withSource(" + snipPHPString(in.Source) + ")")
	}
	if in.Subject != "" {
		b.WriteString("\n            ->withSubject(" + snipPHPString(in.Subject) + ")")
		b.WriteString("\n            ->withMessageGroup(" + snipPHPString(in.Group) + ")")
	}
	if in.ClientScoped {
		b.WriteString("\n            // the client the event belongs to\n            ->withClientCode(" + snipPHPString(snipClientCode) + ")")
	}
	b.WriteString("\n    );\n});\n")
	return b.String()
}

// snipPHPConstruct is `new Class(...)` with the sample payload: named arguments,
// or positional ones with the names in comments when a property name is not
// a PHP identifier.
func snipPHPConstruct(in snippetInput) string {
	if in.PHPClass == "" {
		return snipPHP(in.Data, "")
	}
	if len(in.PHPParams) == 0 {
		return "new " + in.PHPClass + "()"
	}
	named := true
	for _, p := range in.PHPParams {
		named = named && snipRePHPIdent.MatchString(p.Name)
	}
	var b strings.Builder
	b.WriteString("new " + in.PHPClass + "(\n")
	for _, p := range in.PHPParams {
		v, _ := in.Data.get(p.Name)
		arg := snipPHPArg(p.Type, v, "    ")
		if named {
			b.WriteString("    " + p.Name + ": " + arg + ",\n")
		} else {
			b.WriteString("    " + arg + ", // " + p.Name + "\n")
		}
	}
	return b.String() + ")"
}

func snipSendJava(in snippetInput) string {
	j := &snipJava{}
	construct := snipJavaConstruct(in, j)
	var b strings.Builder
	b.WriteString(snipJavaImport(in))
	b.WriteString("import io.flowcatalyst.sdk.outbox.CreateEventDto;\nimport io.flowcatalyst.sdk.outbox.JdbcOutboxDriver;\nimport io.flowcatalyst.sdk.outbox.OutboxManager;\n")
	if j.usesList {
		b.WriteString("import java.util.List;\n")
	}
	if j.usesMap {
		b.WriteString("import java.util.Map;\n")
	}
	b.WriteString(`
var driver = new JdbcOutboxDriver(dataSource);
// The outbox rows' client_id: your platform client id.
var outbox = new OutboxManager(driver, ` + snipJavaString(snipClientID) + `);

` + snipJavaDataDecl(in) + ` = ` + construct + `;

// The row commits (or rolls back) with your own writes on tx; the outbox
// poller (fcdev outbox locally) forwards it to FlowCatalyst.
driver.withTransaction(tx -> {
    // your own writes on (java.sql.Connection) tx ...
    outbox.createEvent(CreateEventDto
            .create(` + snipJavaString(in.Code) + `, ` + snipJavaData(in) + `)`)
	if in.Source != "" {
		b.WriteString("\n            .withSource(" + snipJavaString(in.Source) + ")")
	}
	if in.Subject != "" {
		b.WriteString("\n            .withSubject(" + snipJavaString(in.Subject) + ")")
		b.WriteString("\n            .withMessageGroup(" + snipJavaString(in.Group) + ")")
	}
	if in.ClientScoped {
		b.WriteString("\n            // the client the event belongs to\n            .withClientCode(" + snipJavaString(snipClientCode) + ")")
	}
	b.WriteString(", tx);\n    return null;\n});\n")
	return b.String()
}

// snipJavaConstruct is `new Record(...)` with the sample payload, one component
// per line with its name in a comment.
func snipJavaConstruct(in snippetInput, j *snipJava) string {
	if in.JavaClass == "" {
		if in.Data.kind != jObj {
			// The payload is not an object: any JSON value is event data.
			return j.any(in.Data, "")
		}
		return j.mapOf("Object", in.Data, "")
	}
	if len(in.JavaComponents) == 0 {
		return "new " + in.JavaClass + "()"
	}
	var b strings.Builder
	b.WriteString("new " + in.JavaClass + "(\n")
	for i, c := range in.JavaComponents {
		v, _ := in.Data.get(c.Name)
		sep := ","
		if i == len(in.JavaComponents)-1 {
			sep = ""
		}
		b.WriteString("        " + j.value(c.Type, v, "        ") + sep + " // " + c.Name + "\n")
	}
	return b.String() + ")"
}

func snipSendGo(in snippetInput) string {
	ts := in.GoTypes
	if ts == nil {
		return "// The Go types could not be generated for this schema (see the Go tab).\n"
	}
	name := snipGoEventName(ts.root)
	literal, dataType, imp := ts.rootLiteral(in.Data), ts.qual+"."+ts.root, "\n\t"+snipGoImport(in)+" // the Go tab\n"
	if in.Data.kind != jObj {
		// The payload is not an object: the generated type describes one,
		// so the event carries the plain value.
		literal, dataType, imp = snipGoAny(in.Data), "any", ""
	}
	subject, group := `""`, `""`
	if in.Subject != "" {
		segs := strings.Split(in.Code, ":")
		subject = strconv.Quote(segs[1]+"."+segs[2]+".") + " + e.entityID"
		group = strconv.Quote(segs[1]+":"+segs[2]+":") + " + e.entityID"
	}
	var b strings.Builder
	b.WriteString(`package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/flowcatalyst/go-sdk/outboxsql"
	"github.com/flowcatalyst/go-sdk/tsid"
` + imp + `)

// ` + name + ` is the ` + in.Code + ` event, a usecase.DomainEvent.
type ` + name + ` struct {
	id, entityID string
	at           time.Time
	data         ` + dataType + `
}

func (e ` + name + `) EventID() string       { return e.id }
func (e ` + name + `) EventType() string     { return ` + strconv.Quote(in.Code) + ` }
func (e ` + name + `) SpecVersion() string   { return "1.0" }
func (e ` + name + `) Source() string        { return ` + strconv.Quote(in.Source) + ` }
func (e ` + name + `) Subject() string       { return ` + subject + ` }
func (e ` + name + `) Time() time.Time       { return e.at }
func (e ` + name + `) PrincipalID() string   { return "" }
func (e ` + name + `) CorrelationID() string { return "" }
func (e ` + name + `) CausationID() string   { return "" }
func (e ` + name + `) ExecutionID() string   { return "" }
func (e ` + name + `) MessageGroup() string  { return ` + group + ` }
func (e ` + name + `) ToDataJSON() ([]byte, error) { return json.Marshal(e.data) }

// publish writes the event to the outbox in the transaction of your own
// writes; the outbox poller (fcdev outbox locally) forwards it to
// FlowCatalyst. (In a usecaseop use case, return the event from the plan
// instead: outboxpgx.Sink writes it in the use case's transaction.)
func publish(ctx context.Context, db *sql.DB) error {
	w, err := outboxsql.NewWriter(outboxsql.DialectPostgres, outboxsql.WriterConfig{
		ClientID: ` + strconv.Quote(snipClientID) + `, // the outbox rows' client_id
`)
	if in.ClientScoped {
		b.WriteString("\t\tClientCode: " + strconv.Quote(snipClientCode) + ", // the client the event belongs to\n")
	}
	b.WriteString(`	})
	if err != nil {
		return err
	}
	data := ` + literal + `

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// ... your own writes on tx ...
	event := ` + name + `{id: tsid.GenerateUntyped(), entityID: ` + strconv.Quote(in.EntityID) + `, at: time.Now(), data: data}
	if err := w.WriteEvent(ctx, tx, event); err != nil {
		return err
	}
	return tx.Commit()
}
`)
	if ts.usesPtr {
		b.WriteString("\nfunc ptr[T any](v T) *T { return &v }\n")
	}
	return snipGofmt(b.String())
}

// snipGoImport is the generated package's import line (renamed when its name is
// one the snippet uses).
func snipGoImport(in snippetInput) string {
	path := strconv.Quote("example.com/yourapp/events/" + in.GoPkg)
	if q := snipGoQualifier(in.GoPkg); q != in.GoPkg {
		return q + " " + path
	}
	return path
}

// snipSendHTTP is POST /api/events (event/api.CreateEventRequest): eventType,
// source, subject, messageGroup, clientId and data.
func snipSendPython(in snippetInput) string {
	var b strings.Builder
	b.WriteString(`import os

import psycopg
from flowcatalyst import CreateEventDto, DbApiOutboxDriver, OutboxManager

`)
	if in.PyClass != "" {
		b.WriteString("# Shaped like " + in.PyClass + " (the Python tab).\n")
	}
	b.WriteString(snipPyDataDecl(in.Data) + ` = ` + snipPy(in.Data, "") + `

# The row commits (or rolls back) with your own writes; the outbox poller
# (fcdev outbox locally) forwards it to FlowCatalyst.
with psycopg.connect(os.environ["DATABASE_URL"]) as conn:  # leaving the block commits, or rolls back
    # conn.execute("UPDATE ... WHERE id = %s", (id,))
    # The outbox rows' client_id: your platform client id.
    outbox = OutboxManager(DbApiOutboxDriver(conn, "postgres"), client_id=` + snipJSON(snipClientID) + `)
    outbox.create_event(
        CreateEventDto.create(` + snipJSON(in.Code) + `, data)`)
	if in.Source != "" {
		b.WriteString("\n        .with_source(" + snipJSON(in.Source) + ")")
	}
	if in.Subject != "" {
		b.WriteString("\n        .with_subject(" + snipJSON(in.Subject) + ")")
		b.WriteString("\n        .with_message_group(" + snipJSON(in.Group) + ")")
	}
	if in.ClientScoped {
		b.WriteString("\n        # the client the event belongs to\n        .with_client_code(" + snipJSON(snipClientCode) + ")")
	}
	b.WriteString("\n    )\n")
	return b.String()
}

// snipPyDataDecl names the payload variable, annotated when it is a dict or
// list (a type checker cannot infer one from empty or mixed members).
func snipPyDataDecl(n *jnode) string {
	switch n.kind {
	case jObj:
		return "data: dict[str, object]"
	case jArr:
		return "data: list[object]"
	case jNull, jBool, jNum, jStr:
	}
	return "data"
}

func snipSendHTTP(in snippetInput) string {
	var b strings.Builder
	b.WriteString(`# A service account's access token (client_credentials at
# $FLOWCATALYST_BASE_URL/oauth/token) with platform:messaging:batch:events-write.
# Prefer the outbox: this call is not part of your database transaction.
curl -X POST "$FLOWCATALYST_BASE_URL/api/events" \
  -H "Authorization: Bearer $FLOWCATALYST_TOKEN" \
  -H "Content-Type: application/json" \
  --data-binary @- <<'JSON'
`)
	b.WriteString(snipHTTPBody(in))
	b.WriteString("\nJSON\n")
	return b.String()
}

// snipHTTPBody is the JSON body of POST /api/events.
func snipHTTPBody(in snippetInput) string {
	members := [][2]string{{"eventType", snipJSON(in.Code)}}
	if in.Source != "" {
		members = append(members, [2]string{"source", snipJSON(in.Source)})
	}
	if in.Subject != "" {
		members = append(members, [2]string{"subject", snipJSON(in.Subject)}, [2]string{"messageGroup", snipJSON(in.Group)})
	}
	if in.ClientScoped {
		members = append(members, [2]string{"clientId", snipJSON(snipClientID)})
	}
	members = append(members, [2]string{"data", in.Data.indentJSON("  ")})
	return snipJSONObject(members)
}

func snipJSONObject(members [][2]string) string {
	parts := make([]string, len(members))
	for i, m := range members {
		parts[i] = "  " + snipJSON(m[0]) + ": " + m[1]
	}
	return "{\n" + strings.Join(parts, ",\n") + "\n}"
}

// ── receive ────────────────────────────────────────────────────────────

// snipEnvelope is the body the platform POSTs for this event (the
// members of buildPayloadWithGroup, in encoding/json's sorted key order).
func snipEnvelope(in snippetInput) string {
	m := map[string]string{
		"id":              snipJSON("0J0QNBQ5D4XKA"),
		"type":            snipJSON(in.Code),
		"attemptNumber":   "1",
		"time":            snipJSON("2026-03-14T09:30:00.000Z"),
		"dataContentType": snipJSON("application/json"),
		"data":            in.Data.indentJSON("  "),
	}
	if in.Source != "" {
		m["source"] = snipJSON(in.Source)
	}
	if in.Subject != "" {
		m["subject"] = snipJSON(in.Subject)
		m["messageGroup"] = snipJSON(in.Group)
	}
	if in.ClientScoped {
		m["clientId"] = snipJSON(snipClientID)
		m["clientCode"] = snipJSON(snipClientCode)
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	members := make([][2]string, len(keys))
	for i, k := range keys {
		members[i] = [2]string{k, m[k]}
	}
	return snipJSONObject(members)
}

// snipDeliveryRequest is the whole request, headers first.
func snipDeliveryRequest(in snippetInput) string {
	var b strings.Builder
	b.WriteString("POST " + in.webhookPath() + " HTTP/1.1\n")
	b.WriteString("Content-Type: application/json\n")
	b.WriteString("X-Dispatch-Job-Id: 0J0QNBQ5D4XKA\n")
	b.WriteString("X-Event-Type: " + in.Code + "\n")
	if in.ClientScoped {
		b.WriteString("X-FlowCatalyst-Client: " + snipClientID + ":" + snipClientCode + "\n")
	}
	b.WriteString("X-FlowCatalyst-Timestamp: 2026-03-14T09:30:00.000Z\n")
	b.WriteString("X-FlowCatalyst-Signature: <hex HMAC-SHA256 of the timestamp + the raw body, keyed with the signing secret>\n")
	b.WriteString("Authorization: Bearer <the service account's webhook token>\n\n")
	b.WriteString(snipEnvelope(in) + "\n")
	return b.String()
}

func snipReceiveTypeScript(in snippetInput) string {
	return `import express from "express";
import { parseDelivery, verifyDeliverySignature, WebhookSignatureError } from "@flowcatalyst/sdk";
` + snipTSImport(in) + `
const app = express();

// The signature covers the raw body: read the bytes, verify, then parse.
app.post(` + snipJSON(in.webhookPath()) + `, express.raw({ type: "*/*" }), async (req, res) => {
  const rawBody = req.body as Buffer;
  try {
    verifyDeliverySignature({
      rawBody,
      signature: req.headers["x-flowcatalyst-signature"],
      timestamp: req.headers["x-flowcatalyst-timestamp"],
      secret: process.env.FLOWCATALYST_SIGNING_SECRET!,
    });
  } catch (err) {
    if (err instanceof WebhookSignatureError) {
` + snipComment("//", "      ", snipSignatureReject) + `      res.status(401).json({ error: err.code });
      return;
    }
    throw err;
  }

  // The envelope: id, type, attemptNumber, time, source, subject, messageGroup,
  // clientId, clientCode and data (the type of data is your assertion).
  const delivery = parseDelivery<` + snipTSDataType(in) + `>(rawBody);
  // ... handle delivery.data, idempotently on delivery.id (` + snipIDComment + `) ...

` + snipComment("//", "  ", snipAnswerComment) + `  res.json({ ack: true });
});
`
}

func snipReceiveLaravel(in snippetInput) string {
	class := snipTypeStem(in.PHPClass) + "Webhook"
	return `<?php

// routes/api.php: the flowcatalyst.webhook middleware verifies the
// X-FlowCatalyst-Signature header over the raw body with
// flowcatalyst.signing_secret (FLOWCATALYST_SIGNING_SECRET) and answers 401
// when it does not match (and, when FLOWCATALYST_WEBHOOK_AUTH_TOKEN is set,
// also checks the Authorization bearer).
Route::post(` + snipPHPString(in.webhookPath()) + `, ` + class + `::class)
    ->middleware('flowcatalyst.webhook');

// app/Http/Controllers/` + class + `.php
` + snipPHPUse(in) + `use FlowCatalyst\Webhook\Delivery;
use Illuminate\Http\JsonResponse;
use Illuminate\Http\Request;

final class ` + class + `
{
    public function __invoke(Request $request): JsonResponse
    {
        // The envelope: id, type, attemptNumber, time, source, subject,
        // messageGroup, clientId, clientCode and data (decoded to arrays).
        $delivery = Delivery::fromRequest($request);
        $data = ` + snipPHPReceiveData(in) + `;

        // ... handle $data, idempotently on $delivery->id (` + snipIDComment + `) ...

` + snipComment("//", "        ", snipAnswerComment) + `        return response()->json(['ack' => true]);
    }
}
`
}

// snipTypeStem is the generated type's name less its "Data" suffix.
func snipTypeStem(class string) string {
	if name := strings.TrimSuffix(class, "Data"); name != "" {
		return name
	}
	return "Event"
}

func snipReceiveJava(in snippetInput) string {
	class := snipTypeStem(in.JavaClass) + "Webhook"
	return `import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpHandler;
` + snipJavaImport(in) + `import io.flowcatalyst.sdk.webhook.Delivery;
import io.flowcatalyst.sdk.webhook.DeliveryParseException;
import io.flowcatalyst.sdk.webhook.WebhookSignature;
import java.io.IOException;
import java.nio.charset.StandardCharsets;

/** POST ` + in.webhookPath() + `: a subscription's delivery of ` + in.Code + `. */
public final class ` + class + ` implements HttpHandler {

    private final String signingSecret = System.getenv("FLOWCATALYST_SIGNING_SECRET");

    @Override
    public void handle(HttpExchange exchange) throws IOException {
        // The signature covers the raw body: read the bytes, verify, then parse.
        byte[] rawBody = exchange.getRequestBody().readAllBytes();
        var headers = exchange.getRequestHeaders();
        if (WebhookSignature.check(rawBody,
                headers.getFirst("X-FlowCatalyst-Signature"),
                headers.getFirst("X-FlowCatalyst-Timestamp"),
                signingSecret) instanceof WebhookSignature.Invalid invalid) {
` + snipComment("//", "            ", snipSignatureReject) + `            respond(exchange, 401, "{\"error\":\"" + invalid.code() + "\"}");
            return;
        }
        // The envelope: id, type, attemptNumber, time, source, subject, messageGroup,
        // clientId, clientCode and data, read into the generated type.
        Delivery<` + snipJavaDataType(in) + `> delivery;
        try {
            delivery = ` + snipJavaParse(in) + `;
        } catch (DeliveryParseException e) {
            // The payload does not fit the type: retrying cannot help.
            exchange.getResponseHeaders().set("FlowCatalyst-Outcome", "reject");
            respond(exchange, 422, "{\"error\":\"" + e.code() + "\"}");
            return;
        }
        // ... handle delivery.data(), idempotently on delivery.id() (` + snipIDComment + `) ...

` + snipComment("//", "        ", snipAnswerComment) + `        respond(exchange, 200, "{\"ack\":true}");
    }

    private static void respond(HttpExchange exchange, int status, String json) throws IOException {
        byte[] body = json.getBytes(StandardCharsets.UTF_8);
        exchange.getResponseHeaders().set("Content-Type", "application/json");
        exchange.sendResponseHeaders(status, body.length);
        try (var out = exchange.getResponseBody()) {
            out.write(body);
        }
    }
}
`
}

func snipReceiveGo(in snippetInput) string {
	ts := in.GoTypes
	if ts == nil {
		return "// The Go types could not be generated for this schema (see the Go tab).\n"
	}
	dataType, imp := ts.qual+"."+ts.root, "\n\t"+snipGoImport(in)+" // the Go tab\n"
	if in.Data.kind != jObj {
		dataType, imp = "any", ""
	}
	return snipGofmt(`package main

import (
	"io"
	"log"
	"net/http"

	"github.com/flowcatalyst/go-sdk/webhook"
` + imp + `)

func main() {
	v, err := webhook.ValidatorFromEnv() // FLOWCATALYST_SIGNING_SECRET
	if err != nil {
		log.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc(` + strconv.Quote("POST "+in.webhookPath()) + `, func(w http.ResponseWriter, r *http.Request) {
		// The signature covers the raw body: read the bytes, verify, then parse.
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 10<<20))
		if err != nil {
			http.Error(w, "read body", http.StatusBadRequest)
			return
		}
		if err := v.Validate(r.Header.Get(webhook.ValidatorSignatureHeader), r.Header.Get(webhook.ValidatorTimestampHeader), body); err != nil {
` + snipComment("//", "\t\t\t", snipSignatureReject) + `			http.Error(w, err.Error(), http.StatusUnauthorized)
			return
		}
		// The envelope: ID, Type, AttemptNumber, Time, Source, Subject,
		// MessageGroup, ClientID, ClientCode and Data, read into the generated type.
		d, err := webhook.ParseDelivery[` + dataType + `](body)
		if err != nil {
			// The payload does not fit the type: retrying cannot help.
			w.Header().Set("FlowCatalyst-Outcome", "reject")
			http.Error(w, err.Error(), http.StatusUnprocessableEntity)
			return
		}
		log.Printf("%s: attempt %d", d.Type, d.AttemptNumber)
		// ... handle d.Data, idempotently on d.ID (` + snipIDComment + `) ...

` + snipComment("//", "\t\t", snipAnswerComment) + `		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(` + "`{\"ack\":true}`" + `))
	})
	log.Fatal(http.ListenAndServe(":8080", mux))
}
`)
}

func snipReceivePython(in snippetInput) string {
	return `import os

from flask import Flask, jsonify, request
from flowcatalyst import WebhookSignatureError, parse_delivery, verify_delivery_signature

` + snipPyImport(in) + `
app = Flask(__name__)
SIGNING_SECRET = os.environ["FLOWCATALYST_SIGNING_SECRET"]


@app.post(` + snipJSON(in.webhookPath()) + `)
def receive():
    raw_body = request.get_data()  # the raw bytes: the signature covers them exactly
    try:
        verify_delivery_signature(
            raw_body,
            request.headers.get("X-FlowCatalyst-Signature"),
            request.headers.get("X-FlowCatalyst-Timestamp"),
            SIGNING_SECRET,
        )
    except WebhookSignatureError as err:
` + snipComment("#", "        ", snipSignatureReject) + `        return jsonify(error=err.code), 401
    # The envelope: id, type, attempt_number, time, source, subject, message_group,
    # client_id, client_code and data.
    delivery = parse_delivery(raw_body)
    data = ` + snipPyData(in) + `
    # ... handle data, idempotently on delivery.id (` + snipIDComment + `) ...

` + snipComment("#", "    ", snipAnswerComment) + `    return jsonify(ack=True)
`
}

// The type-or-map choices: each snippet names the generated type when its
// generator made one, else the language's map type.

func snipTSImport(in snippetInput) string {
	if in.TSType == "" {
		return ""
	}
	return "import type { " + in.TSType + " } from \"./events\"; // the TypeScript tab\n"
}

func snipTSSatisfies(in snippetInput) string {
	if in.TSType == "" {
		return ""
	}
	return " satisfies " + in.TSType
}

func snipTSDataType(in snippetInput) string {
	if in.Data.kind != jObj {
		return "unknown"
	}
	if in.TSType == "" {
		return "Record<string, unknown>"
	}
	return in.TSType
}

func snipPHPUse(in snippetInput) string {
	if in.PHPClass == "" {
		return ""
	}
	return "use " + in.PHPNamespace + `\` + in.PHPClass + "; // the PHP tab\n"
}

func snipPHPData(in snippetInput) string {
	if in.Data.kind != jObj && in.Data.kind != jArr {
		// A PHP string is taken as the JSON text itself: encode the value.
		return "json_encode($data)"
	}
	if in.PHPClass == "" {
		return "$data"
	}
	return "$data->toArray()"
}

func snipPHPReceiveData(in snippetInput) string {
	if in.PHPClass == "" {
		return "$delivery->data"
	}
	return in.PHPClass + "::fromArray($delivery->data)"
}

func snipJavaImport(in snippetInput) string {
	if in.JavaClass == "" {
		return ""
	}
	return "import " + in.JavaPackage + "." + in.JavaClass + "; // the Java tab\n"
}

func snipJavaDataDecl(in snippetInput) string {
	if in.JavaClass == "" {
		if in.Data.kind != jObj {
			return "Object data"
		}
		return "Map<String, Object> data"
	}
	return "var data"
}

func snipJavaData(in snippetInput) string {
	if in.JavaClass == "" {
		return "data"
	}
	return "data.toMap()"
}

// snipJavaParse reads the delivery with its data as the generated class, or
// as a map when there is none.
func snipJavaParse(in snippetInput) string {
	if in.Data.kind != jObj {
		return "Delivery.parse(rawBody)"
	}
	if in.JavaClass == "" {
		return "Delivery.parse(rawBody, new tools.jackson.core.type.TypeReference<>() {})"
	}
	return "Delivery.parse(rawBody, " + in.JavaClass + ".class)"
}

func snipJavaDataType(in snippetInput) string {
	if in.Data.kind != jObj {
		return "tools.jackson.databind.JsonNode"
	}
	if in.JavaClass == "" {
		return "java.util.Map<String, Object>"
	}
	return in.JavaClass
}

func snipPyImport(in snippetInput) string {
	if in.PyClass == "" {
		return ""
	}
	return "from events import " + in.PyClass + "  # the Python tab\n"
}

func snipPyData(in snippetInput) string {
	if in.PyClass == "" {
		return `delivery.data`
	}
	return in.PyClass + `.from_dict(delivery.data)`
}
