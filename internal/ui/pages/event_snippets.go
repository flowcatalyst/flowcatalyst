package pages

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"html"
	"io"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/a-h/templ"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/eventtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/schemacodegen"
	"github.com/flowcatalyst/framework/go/ui/kit"
)

// Event type samples: an event type's schema, a sample payload and generated
// types (the schema viewer's tabs), and how to send the event through each
// SDK's transactional outbox (or POST /api/events) and receive it as a
// subscription's webhook delivery. Everything is generated per request from
// the spec version's JSON Schema; the code uses only SDK APIs that exist
// (OutboxManager/CreateEventDto, outboxsql.Writer, verifyDeliverySignature,
// the flowcatalyst.webhook middleware, WebhookSignature.check,
// webhook.Validator). EventSnippetSections renders the three sections; the
// developer portal mounts them too, under its own key.

// EventSnippetView is the three sample sections of one event type's spec
// version. Build it with NewEventSnippetView.
type EventSnippetView struct {
	Code, Version, VersionStatus string
	Samples, Send, Receive       snippetGroup
}

// snippetGroup is one section's tabs: the panels' highlighted code, the
// signal holding the selected tab and the one behind "Copied".
type snippetGroup struct {
	Signal, Copied, IDPrefix, Selected string
	Panels                             []snippetPanel
}

// snippetPanel is one tab. HTML is escaped text plus the highlighter's
// hl-* spans only.
type snippetPanel struct {
	Value, Label, HTML string
}

// snipEntityIDExample stands in for the aggregate's id when the sample payload
// has none: a valid-looking platform TSID (as schemacodegen's examples use).
const snipEntityIDExample = "0HZXEQ5Y8JY5Z"

// snipClientID and snipClientCode stand in for the writer's client.
const (
	snipClientID   = "clt_0HZXEQ5Y8JY5Z"
	snipClientCode = "acme"
)

// EventSnippetsForCurrent is the samples of et's CURRENT JSON Schema version;
// ok is false when it has none.
func EventSnippetsForCurrent(key string, et *eventtype.EventType) (EventSnippetView, bool) {
	for _, sv := range et.SpecVersions {
		if sv.Status == eventtype.SpecCurrent && sv.SchemaType == eventtype.SchemaJSON && len(sv.SchemaContent) > 0 {
			return NewEventSnippetView(key, et, sv), true
		}
	}
	return EventSnippetView{}, false
}

// NewEventSnippetView builds the samples of sv, a JSON Schema version of et.
// key prefixes the sections' signals and element ids, so they can be on a
// page with another copy (camelCase, e.g. "et" or "devEt"; it panics on
// anything else: it is a programming constant).
func NewEventSnippetView(key string, et *eventtype.EventType, sv eventtype.SpecVersion) EventSnippetView {
	key = kit.Signal(key)
	gen := snipGenerate(string(sv.SchemaContent), et.Code)
	in := newSnippetInput(et.Code, et.ClientScoped, gen)
	group := func(name, selected string, panels []snippetPanel) snippetGroup {
		return snippetGroup{
			Signal: key + name + "Tab", Copied: key + name + "Copied",
			IDPrefix: kit.ID(key + "-" + strings.ToLower(name)), Selected: selected, Panels: panels,
		}
	}
	return EventSnippetView{
		Code: et.Code, Version: sv.Version, VersionStatus: string(sv.Status),
		Samples: group("Sample", "example", []snippetPanel{
			{"example", "Example", schemacodegen.HighlightJSON(gen.Example)},
			{"schema", "Schema", schemacodegen.HighlightJSON(gen.Schema)},
			{"typescript", "TypeScript", schemacodegen.HighlightTypeScript(gen.TypeScript)},
			{"php", "PHP", schemacodegen.HighlightPHP(gen.PHP)},
			{"python", "Python", schemacodegen.HighlightPython(gen.Python)},
			{"java", "Java", schemacodegen.HighlightJava(gen.Java)},
			{"go", "Go", schemacodegen.HighlightGo(gen.Go)},
		}),
		Send: group("Send", "typescript", []snippetPanel{
			{"typescript", "TypeScript", schemacodegen.HighlightTypeScript(snipSendTypeScript(in))},
			{"laravel", "Laravel", schemacodegen.HighlightPHP(snipSendLaravel(in))},
			{"java", "Java", schemacodegen.HighlightJava(snipSendJava(in))},
			{"go", "Go", schemacodegen.HighlightGo(snipSendGo(in))},
			{"python", "Python", schemacodegen.HighlightPython(snipSendPython(in))},
			{"http", "HTTP", html.EscapeString(snipSendHTTP(in))},
		}),
		Receive: group("Receive", "delivery", []snippetPanel{
			{"delivery", "Delivery", html.EscapeString(snipDeliveryRequest(in))},
			{"typescript", "TypeScript", schemacodegen.HighlightTypeScript(snipReceiveTypeScript(in))},
			{"laravel", "Laravel", schemacodegen.HighlightPHP(snipReceiveLaravel(in))},
			{"java", "Java", schemacodegen.HighlightJava(snipReceiveJava(in))},
			{"go", "Go", schemacodegen.HighlightGo(snipReceiveGo(in))},
			{"python", "Python", schemacodegen.HighlightPython(snipReceivePython(in))},
		}),
	}
}

func (v EventSnippetView) samplesTitle() string {
	return "Samples (v" + v.Version + ", " + v.VersionStatus + ")"
}

const (
	snippetSamplesHelp = "A sample payload, the schema and the types generated from it."
	snippetSendHelp    = "Write the event to your application's outbox in the same database transaction as the change it records; " +
		"the outbox poller (fcdev outbox locally) forwards it to the platform. HTTP posts it directly."
	snippetReceiveHelp = "A subscription to this event type delivers it to your endpoint as a signed POST. " +
		"Verify the signature over the raw body with your service account's signing secret, then answer."
)

// snippetOutcome is one row of the receive section's answer table: what the
// endpoint answers and what the platform then does with the delivery
// (internal/platform/dispatchjob/processing: exchange and advance).
type snippetOutcome struct{ Answer, Effect string }

var snippetOutcomes = []snippetOutcome{
	{"2xx (empty body or {\"ack\": true})", "Delivered."},
	{"2xx {\"ack\": false, \"notBefore\": \"<RFC 3339>\", \"delaySeconds\": n}, or 429 with Retry-After", "Delivered again at that time; no retry is spent."},
	{"422 with FlowCatalyst-Outcome: reject", "Failed; never retried."},
	{"401 or 403", "Failed at once: the credentials are wrong; requeue after fixing them."},
	{"Anything else (5xx, other 4xx, a timeout)", "Retried with backoff (5 s, 15 s, 30 s, 60 s, then 120 s) until the job's retries run out."},
}

func (g snippetGroup) tabs() kit.TabsProps {
	p := kit.TabsProps{Signal: g.Signal, Selected: g.Selected, ListClass: "flex-wrap", Panels: map[string]templ.Component{}}
	for _, panel := range g.Panels {
		p.Tabs = append(p.Tabs, kit.TabItem{Value: panel.Value, Label: panel.Label})
		code := templ.Raw(panel.HTML) //nolint:gosec // G203: the panels are highlighter output or html.EscapeString text
		id, label := g.IDPrefix+"-"+panel.Value, panel.Label
		p.Panels[panel.Value] = templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			return kit.CodeBlock(kit.CodeBlockProps{ID: id, Label: label}).Render(templ.WithChildren(ctx, code), w)
		})
	}
	return p
}

// signals declares the section's "Copied" flag.
func (g snippetGroup) signals() templ.Attributes {
	return templ.Attributes{"data-signals": "{" + kit.Signal(g.Copied) + ": false}"}
}

// copyExpr copies the visible tab's code and says so for two seconds (the
// schema viewer's copy button).
func (g snippetGroup) copyExpr() string {
	c := kit.Signal(g.Copied)
	return "navigator.clipboard.writeText(document.getElementById('" + kit.ID(g.IDPrefix) + "-' + $" + kit.Signal(g.Signal) +
		").textContent).then(() => { $" + c + " = true; setTimeout(() => $" + c + " = false, 2000) })"
}

func (g snippetGroup) copiedShow() string { return "$" + kit.Signal(g.Copied) }

// ── generated code ─────────────────────────────────────────────────────

// snipCode is what schemacodegen makes of one schema: the viewer's tab
// texts, unhighlighted.
type snipCode struct {
	Schema, Example, TypeScript, PHP, Python, Java, Go string
}

func snipGenerate(src, code string) snipCode {
	return snipCode{
		Schema:     schemacodegen.FormatSchema(src),
		Example:    schemacodegen.ExampleJSON(src),
		TypeScript: schemacodegen.TypeScriptText(src, code),
		PHP:        schemacodegen.PHPText(src, code),
		Python:     schemacodegen.PythonText(src, code),
		Java:       schemacodegen.JavaText(src, code),
		Go:         schemacodegen.GoText(src, code),
	}
}

// snippetInput is everything the send and receive snippets are built from:
// the event's code and conventions, the sample payload and the names of the
// generated types (read back from the generated code, so they always match
// the Samples tabs).
type snippetInput struct {
	Code, Source, Subject, Group, EntityID string
	ClientScoped                           bool
	// Data is the sample payload (an empty object when none could be made).
	Data *jnode
	Gen  snipCode

	// The generated types' names; a class name is empty when that
	// generator failed, and the snippets then use the language's map type.
	TSType                 string
	PHPNamespace, PHPClass string
	PHPParams              []snipNamedType
	JavaPackage, JavaClass string
	JavaComponents         []snipNamedType
	PyClass                string
	GoPkg                  string
	GoTypes                *snipGoTypes // nil when the Go source does not parse
}

// snipNamedType is a constructor parameter or record component: its type and name.
type snipNamedType struct{ Type, Name string }

var (
	snipReTS         = regexp.MustCompile(`(?m)^export interface (\w+)`)
	snipRePHPNS      = regexp.MustCompile(`(?m)^namespace ([^;\s]+);`)
	snipRePHPClass   = regexp.MustCompile(`(?m)^final readonly class (\w+)`)
	snipReJavaPkg    = regexp.MustCompile(`(?m)^package ([\w.]+);`)
	snipReJavaRecord = regexp.MustCompile(`(?m)^public record (\w+)\(`)
	snipRePyClass    = regexp.MustCompile(`(?m)^class (\w+):`)
	snipReGoPkg      = regexp.MustCompile(`(?m)^package (\w+)`)
	snipReEntityID   = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)
)

func snipFirstMatch(re *regexp.Regexp, s, fallback string) string {
	if m := re.FindStringSubmatch(s); m != nil {
		return m[1]
	}
	return fallback
}

func newSnippetInput(code string, clientScoped bool, gen snipCode) snippetInput {
	data, err := snipParseJSON(gen.Example)
	if err != nil {
		data = &jnode{kind: jObj}
	}
	in := snippetInput{
		Code: code, ClientScoped: clientScoped, Data: data, Gen: gen,
		TSType:       snipFirstMatch(snipReTS, gen.TypeScript, ""),
		PHPNamespace: snipFirstMatch(snipRePHPNS, gen.PHP, `Flowcatalyst\Events`),
		PHPClass:     snipFirstMatch(snipRePHPClass, gen.PHP, ""),
		PHPParams:    snipPHPParams(gen.PHP),
		JavaPackage:  snipFirstMatch(snipReJavaPkg, gen.Java, "com.example.events"),
		JavaClass:    snipFirstMatch(snipReJavaRecord, gen.Java, ""),
		PyClass:      snipFirstMatch(snipRePyClass, gen.Python, ""),
		GoPkg:        snipFirstMatch(snipReGoPkg, gen.Go, "events"),
	}
	if data.kind != jObj {
		// The payload is not an object (a string, number, list…): the
		// generators' types describe objects, so the snippets send and read
		// the plain value instead.
		in.TSType, in.PHPClass, in.JavaClass, in.PyClass = "", "", "", ""
	}
	in.JavaComponents = snipJavaComponents(gen.Java, in.JavaClass)
	if ts, err := snipParseGoTypes(gen.Go, snipGoQualifier(in.GoPkg)); err == nil {
		in.GoTypes = ts
	}

	segs := strings.Split(code, ":")
	if len(segs) >= 2 {
		in.Source = segs[0] + ":" + segs[1]
	}
	if len(segs) >= 3 {
		in.EntityID = snipEntityID(data, segs[2])
		in.Subject = segs[1] + "." + segs[2] + "." + in.EntityID
		in.Group = segs[1] + ":" + segs[2] + ":" + in.EntityID
	}
	return in
}

// entityID is the sample payload's id of the aggregate (a top-level
// "<aggregate>Id" or "id" string), or snipEntityIDExample.
func snipEntityID(data *jnode, aggregate string) string {
	norm := strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, aggregate)
	for _, want := range []string{norm + "id", "id"} {
		for i, k := range data.keys {
			if v := data.vals[i]; strings.ToLower(k) == want && v.kind == jStr && snipReEntityID.MatchString(v.s) {
				return v.s
			}
		}
	}
	return snipEntityIDExample
}

// snipPHPParams reads the generated DTO's constructor parameters.
func snipPHPParams(src string) []snipNamedType {
	_, rest, ok := strings.Cut(src, "public function __construct(\n")
	if !ok {
		return nil
	}
	body, _, ok := strings.Cut(rest, "\n    ) {}")
	if !ok {
		return nil
	}
	var out []snipNamedType
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "public "), ",")
		typ, name, ok := strings.Cut(line, " $")
		if !ok {
			return nil
		}
		out = append(out, snipNamedType{Type: typ, Name: name})
	}
	return out
}

// snipJavaComponents reads the generated record's components.
func snipJavaComponents(src, class string) []snipNamedType {
	_, rest, ok := strings.Cut(src, "public record "+class+"(\n")
	if !ok {
		return nil
	}
	body, _, ok := strings.Cut(rest, "\n) {")
	if !ok || strings.TrimSpace(body) == "" {
		return nil
	}
	var out []snipNamedType
	for line := range strings.SplitSeq(body, "\n") {
		line = strings.TrimSuffix(strings.TrimSpace(line), ",")
		i := strings.LastIndexByte(line, ' ')
		if i < 0 {
			return nil
		}
		out = append(out, snipNamedType{Type: line[:i], Name: line[i+1:]})
	}
	return out
}

// ── ordered JSON ───────────────────────────────────────────────────────

type jkind int

const (
	jNull jkind = iota
	jBool
	jNum
	jStr
	jArr
	jObj
)

// jnode is a JSON value that keeps its object members in document order
// (map[string]any would not), so samples read like the Example tab.
type jnode struct {
	kind jkind
	b    bool
	s    string // a string's value or a number's literal text
	arr  []*jnode
	keys []string
	vals []*jnode
}

func (n *jnode) get(key string) (*jnode, bool) {
	for i, k := range n.keys {
		if k == key {
			return n.vals[i], true
		}
	}
	return nil, false
}

func (n *jnode) scalar() bool { return n.kind != jArr && n.kind != jObj }

func snipParseJSON(src string) (*jnode, error) {
	dec := json.NewDecoder(strings.NewReader(src))
	dec.UseNumber()
	n, err := snipDecodeJSON(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data after the JSON value")
	}
	return n, nil
}

func snipDecodeJSON(dec *json.Decoder) (*jnode, error) {
	tok, err := dec.Token()
	if err != nil {
		return nil, err
	}
	switch t := tok.(type) {
	case json.Delim:
		n := &jnode{kind: jArr}
		if t == '{' {
			n.kind = jObj
		}
		for dec.More() {
			if n.kind == jObj {
				kt, err := dec.Token()
				if err != nil {
					return nil, err
				}
				k, _ := kt.(string)
				n.keys = append(n.keys, k)
			}
			v, err := snipDecodeJSON(dec)
			if err != nil {
				return nil, err
			}
			if n.kind == jObj {
				n.vals = append(n.vals, v)
			} else {
				n.arr = append(n.arr, v)
			}
		}
		if _, err := dec.Token(); err != nil { // the closing delimiter
			return nil, err
		}
		return n, nil
	case string:
		return &jnode{kind: jStr, s: t}, nil
	case json.Number:
		return &jnode{kind: jNum, s: t.String()}, nil
	case bool:
		return &jnode{kind: jBool, b: t}, nil
	case nil:
		return &jnode{kind: jNull}, nil
	}
	return nil, fmt.Errorf("unexpected JSON token %v", tok)
}

// snipJSON is a JSON string literal with < > & left as they are (valid
// JSON, JavaScript and Python text).
func snipJSON(s string) string {
	var sb strings.Builder
	enc := json.NewEncoder(&sb)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(sb.String(), "\n")
}

// text is a scalar's JSON text, or a composite's compact JSON.
func (n *jnode) text() string {
	switch n.kind {
	case jStr:
		return n.s
	case jNum:
		return n.s
	case jBool:
		return strconv.FormatBool(n.b)
	case jNull:
		return "null"
	case jArr, jObj:
		// below
	}
	return strings.Join(strings.Fields(n.indentJSON("")), " ")
}

// indentJSON is n as JSON indented by two spaces, continuation lines
// prefixed with indent.
func (n *jnode) indentJSON(indent string) string {
	switch n.kind {
	case jStr:
		return snipJSON(n.s)
	case jObj:
		if len(n.keys) == 0 {
			return "{}"
		}
		var sb strings.Builder
		sb.WriteString("{\n")
		for i, k := range n.keys {
			sb.WriteString(indent + "  " + snipJSON(k) + ": " + n.vals[i].indentJSON(indent+"  "))
			if i < len(n.keys)-1 {
				sb.WriteString(",")
			}
			sb.WriteString("\n")
		}
		return sb.String() + indent + "}"
	case jArr:
		if len(n.arr) == 0 {
			return "[]"
		}
		var sb strings.Builder
		sb.WriteString("[\n")
		for i, v := range n.arr {
			sb.WriteString(indent + "  " + v.indentJSON(indent+"  "))
			if i < len(n.arr)-1 {
				sb.WriteString(",")
			}
			sb.WriteString("\n")
		}
		return sb.String() + indent + "]"
	case jNull, jBool, jNum:
		// below
	}
	return n.text()
}

// ── literals per language ─────────────────────────────────────────────

var snipReJSIdent = regexp.MustCompile(`^[A-Za-z_$][A-Za-z0-9_$]*$`)

// snipTS is n as a TypeScript object literal.
func snipTS(n *jnode, indent string) string {
	switch n.kind {
	case jObj:
		if len(n.keys) == 0 {
			return "{}"
		}
		var sb strings.Builder
		sb.WriteString("{\n")
		for i, k := range n.keys {
			key := k
			if !snipReJSIdent.MatchString(k) {
				key = snipJSON(k)
			}
			sb.WriteString(indent + "  " + key + ": " + snipTS(n.vals[i], indent+"  ") + ",\n")
		}
		return sb.String() + indent + "}"
	case jArr:
		return snipList(n.arr, "[", "]", indent, "  ", snipTS)
	case jNull, jBool, jNum, jStr:
		// below
	}
	return n.indentJSON(indent)
}

// snipList writes a list inline when every item is a scalar, else one
// item per line, each followed by a comma.
func snipList(items []*jnode, open, closing, indent, step string, item func(*jnode, string) string) string {
	return snipListSep(items, open, closing, indent, step, ",", item)
}

// snipListSep is snipList with the multi-line list's last separator given
// (Java's argument lists allow no trailing comma).
func snipListSep(items []*jnode, open, closing, indent, step, last string, item func(*jnode, string) string) string {
	if len(items) == 0 {
		return open + closing
	}
	inline := true
	for _, v := range items {
		inline = inline && v.scalar()
	}
	parts := make([]string, len(items))
	for i, v := range items {
		parts[i] = item(v, indent+step)
	}
	if inline {
		return open + strings.Join(parts, ", ") + closing
	}
	return open + "\n" + indent + step + strings.Join(parts, ",\n"+indent+step) + last + "\n" + indent + closing
}

// snipPy is n as a Python literal (objects as dicts, lists as lists).
func snipPy(n *jnode, indent string) string {
	switch n.kind {
	case jObj:
		if len(n.keys) == 0 {
			return "{}"
		}
		var sb strings.Builder
		sb.WriteString("{\n")
		for i, k := range n.keys {
			sb.WriteString(indent + "    " + snipJSON(k) + ": " + snipPy(n.vals[i], indent+"    ") + ",\n")
		}
		return sb.String() + indent + "}"
	case jArr:
		return snipList(n.arr, "[", "]", indent, "    ", snipPy)
	case jNull:
		return "None"
	case jBool:
		if n.b {
			return "True"
		}
		return "False"
	case jStr:
		return snipJSON(n.s)
	case jNum:
		// below
	}
	return n.text()
}

// snipPHPString is a single-quoted PHP string.
func snipPHPString(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

// snipPHP is n as a PHP value (objects and lists as arrays).
func snipPHP(n *jnode, indent string) string {
	switch n.kind {
	case jStr:
		return snipPHPString(n.s)
	case jObj:
		if len(n.keys) == 0 {
			return "[]"
		}
		var sb strings.Builder
		sb.WriteString("[\n")
		for i, k := range n.keys {
			sb.WriteString(indent + "    " + snipPHPString(k) + " => " + snipPHP(n.vals[i], indent+"    ") + ",\n")
		}
		return sb.String() + indent + "]"
	case jArr:
		return snipList(n.arr, "[", "]", indent, "    ", snipPHP)
	case jNull, jBool, jNum:
		// below
	}
	return n.text()
}

// snipPHPArg is a constructor argument of PHP type typ from v (nil:
// absent).
func snipPHPArg(typ string, v *jnode, indent string) string {
	nullable := strings.HasPrefix(typ, "?") || typ == "mixed"
	base := strings.TrimPrefix(typ, "?")
	if v == nil || v.kind == jNull {
		if nullable {
			return "null"
		}
		return snipPHPZero(base)
	}
	switch base {
	case "string":
		return snipPHPString(v.text())
	case "int":
		return snipInt(v)
	case "float":
		if v.kind == jNum {
			return v.s
		}
		return "0.0"
	case "bool":
		return strconv.FormatBool(v.kind == jBool && v.b)
	case "array":
		if v.kind == jObj || v.kind == jArr {
			return snipPHP(v, indent)
		}
		return "[]"
	}
	return snipPHP(v, indent)
}

func snipPHPZero(typ string) string {
	switch typ {
	case "string":
		return "''"
	case "int":
		return "0"
	case "float":
		return "0.0"
	case "bool":
		return "false"
	case "array":
		return "[]"
	}
	return "null"
}

var snipRePHPIdent = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// snipInt is an integer literal for n (a fractional number is truncated,
// anything else is 0).
func snipInt(n *jnode) string {
	if n.kind != jNum {
		return "0"
	}
	if _, err := strconv.ParseInt(n.s, 10, 64); err == nil {
		return n.s
	}
	if f, err := strconv.ParseFloat(n.s, 64); err == nil {
		return strconv.FormatInt(int64(f), 10)
	}
	return "0"
}

// snipJavaString is a Java string literal. Control characters are octal
// escapes: Java reads \uXXXX before tokenising, so \u000a would end the
// literal.
func snipJavaString(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			sb.WriteString(`\"`)
		case '\\':
			sb.WriteString(`\\`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&sb, `\%03o`, r)
				continue
			}
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}

// snipJava builds Java values; uses records which java.util types the
// snippet must import.
type snipJava struct{ usesList, usesMap bool }

// value is v as a Java value of type typ (a generated record component's
// type: String, int/Integer, double/Double, boolean/Boolean, Void, Object,
// List<T>, Map<String, T>).
func (j *snipJava) value(typ string, v *jnode, indent string) string {
	boxed := typ == "Integer" || typ == "Double" || typ == "Boolean"
	if v == nil || v.kind == jNull {
		switch typ {
		case "int":
			return "0"
		case "double":
			return "0.0"
		case "boolean":
			return "false"
		}
		return "null"
	}
	switch {
	case typ == "String":
		return snipJavaString(v.text())
	case typ == "int" || typ == "Integer":
		if v.kind != jNum {
			return map[bool]string{true: "null", false: "0"}[boxed]
		}
		return snipInt(v)
	case typ == "double" || typ == "Double":
		if v.kind != jNum {
			return map[bool]string{true: "null", false: "0.0"}[boxed]
		}
		return snipJavaDouble(v.s)
	case typ == "boolean" || typ == "Boolean":
		if v.kind != jBool {
			return map[bool]string{true: "null", false: "false"}[boxed]
		}
		return strconv.FormatBool(v.b)
	case typ == "Void":
		return "null"
	case strings.HasPrefix(typ, "List<") && strings.HasSuffix(typ, ">"):
		if v.kind != jArr {
			return "null"
		}
		return j.list(strings.TrimSuffix(strings.TrimPrefix(typ, "List<"), ">"), v.arr, indent)
	case strings.HasPrefix(typ, "Map<String, ") && strings.HasSuffix(typ, ">"):
		if v.kind != jObj {
			return "null"
		}
		return j.mapOf(strings.TrimSuffix(strings.TrimPrefix(typ, "Map<String, "), ">"), v, indent)
	}
	return j.any(v, indent)
}

// any is v as a Java Object (numbers as int, long or double literals).
func (j *snipJava) any(v *jnode, indent string) string {
	switch v.kind {
	case jStr:
		return snipJavaString(v.s)
	case jNum:
		if i, err := strconv.ParseInt(v.s, 10, 64); err == nil {
			if i == int64(int32(i)) {
				return v.s
			}
			return v.s + "L"
		}
		return snipJavaDouble(v.s)
	case jArr:
		return j.list("Object", v.arr, indent)
	case jObj:
		return j.mapOf("Object", v, indent)
	case jNull, jBool:
		// below
	}
	return v.text()
}

func snipJavaDouble(s string) string {
	if strings.ContainsAny(s, ".eE") {
		return s
	}
	return s + ".0"
}

// list is List.of(...) (Arrays.asList when an item is null: List.of
// refuses nulls).
func (j *snipJava) list(elem string, items []*jnode, indent string) string {
	open := "List.of("
	for _, v := range items {
		if v.kind == jNull {
			open = "java.util.Arrays.asList("
		}
	}
	if open == "List.of(" {
		j.usesList = true
	}
	return snipListSep(items, open, ")", indent, "        ", "", func(v *jnode, ind string) string { return j.value(elem, v, ind) })
}

// mapOf is Map.of(...) (Map.ofEntries past ten entries); null members are
// left out, as Map refuses them.
func (j *snipJava) mapOf(elem string, v *jnode, indent string) string {
	j.usesMap = true
	var entries []string
	for i, k := range v.keys {
		if v.vals[i].kind == jNull {
			continue
		}
		entries = append(entries, snipJavaString(k)+", "+j.value(elem, v.vals[i], indent+"        "))
	}
	if len(entries) == 0 {
		return "Map.of()"
	}
	if len(entries) <= 10 {
		return "Map.of(\n" + indent + "        " + strings.Join(entries, ",\n"+indent+"        ") + ")"
	}
	for i, e := range entries {
		entries[i] = "Map.entry(" + e + ")"
	}
	return "Map.ofEntries(\n" + indent + "        " + strings.Join(entries, ",\n"+indent+"        ") + ")"
}

// ── Go literals ────────────────────────────────────────────────────────

// snipGoTypes is the generated Go source's declarations: its structs, other
// named types and enum constants, to write the sample payload as a typed
// composite literal.
type snipGoTypes struct {
	qual    string // the package qualifier in the snippet
	root    string
	structs map[string]*ast.StructType
	named   map[string]ast.Expr
	consts  map[string]map[string]string // type → value → constant name

	usesPtr bool
}

// snipGoReserved are names the snippets use for packages and variables: a
// generated package of one of these names is imported under another.
var snipGoReserved = map[string]bool{
	"context": true, "sql": true, "json": true, "time": true, "outboxsql": true, "tsid": true, "webhook": true,
	"http": true, "io": true, "errors": true, "log": true, "os": true, "fmt": true, "main": true, "ptr": true,
	"data": true, "tx": true, "w": true, "r": true, "err": true, "db": true, "ctx": true, "v": true, "mux": true,
	"body": true, "d": true, "e": true, "event": true, "delivery": true, "handle": true,
}

func snipGoQualifier(pkg string) string {
	if snipGoReserved[pkg] {
		return pkg + "events"
	}
	return pkg
}

func snipParseGoTypes(src, qual string) (*snipGoTypes, error) {
	f, err := parser.ParseFile(token.NewFileSet(), "types.go", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	ts := &snipGoTypes{qual: qual, structs: map[string]*ast.StructType{}, named: map[string]ast.Expr{}, consts: map[string]map[string]string{}}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok {
			continue
		}
		for _, s := range gd.Specs {
			switch spec := s.(type) {
			case *ast.TypeSpec:
				if ts.root == "" {
					ts.root = spec.Name.Name
				}
				if st, ok := spec.Type.(*ast.StructType); ok {
					ts.structs[spec.Name.Name] = st
				} else {
					ts.named[spec.Name.Name] = spec.Type
				}
			case *ast.ValueSpec:
				typ, ok := spec.Type.(*ast.Ident)
				if !ok || len(spec.Values) != 1 || len(spec.Names) != 1 {
					continue
				}
				lit, ok := spec.Values[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					continue
				}
				if val, err := strconv.Unquote(lit.Value); err == nil {
					if ts.consts[typ.Name] == nil {
						ts.consts[typ.Name] = map[string]string{}
					}
					ts.consts[typ.Name][val] = spec.Names[0].Name
				}
			}
		}
	}
	if ts.root == "" {
		return nil, errors.New("no type declared")
	}
	return ts, nil
}

func (ts *snipGoTypes) local(name string) bool {
	_, s := ts.structs[name]
	_, n := ts.named[name]
	return s || n
}

// typeString is e as written in the snippet (generated types qualified).
func (ts *snipGoTypes) typeString(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		if ts.local(t.Name) {
			return ts.qual + "." + t.Name
		}
		return t.Name
	case *ast.StarExpr:
		return "*" + ts.typeString(t.X)
	case *ast.ArrayType:
		return "[]" + ts.typeString(t.Elt)
	case *ast.MapType:
		return "map[" + ts.typeString(t.Key) + "]" + ts.typeString(t.Value)
	case *ast.SelectorExpr:
		if x, ok := t.X.(*ast.Ident); ok {
			return x.Name + "." + t.Sel.Name
		}
	}
	return "any"
}

// rootLiteral is the sample payload as a literal of the root type.
func (ts *snipGoTypes) rootLiteral(data *jnode) string {
	if s, ok := ts.literal(&ast.Ident{Name: ts.root}, data, false); ok {
		return s
	}
	return ts.qual + "." + ts.root + "{}"
}

// literal is v as a Go expression of type e; ok is false when v is null or
// absent (the field is left out). elide drops a struct literal's type, as
// inside a slice or map literal of that type.
func (ts *snipGoTypes) literal(e ast.Expr, v *jnode, elide bool) (string, bool) {
	if v == nil || v.kind == jNull {
		return "", false
	}
	switch t := e.(type) {
	case *ast.Ident:
		return ts.identLiteral(t.Name, v, elide), true
	case *ast.StarExpr:
		if x, ok := t.X.(*ast.Ident); ok {
			if _, isStruct := ts.structs[x.Name]; isStruct {
				s := ts.structLiteral(x.Name, v, elide)
				if elide {
					return s, true
				}
				return "&" + s, true
			}
		}
		ts.usesPtr = true
		return "ptr(" + ts.typedLiteral(t.X, v) + ")", true
	case *ast.SelectorExpr:
		return snipGoTime(v), true
	case *ast.ArrayType:
		if x, ok := t.Elt.(*ast.Ident); ok && x.Name == "byte" {
			return snipGoBytes(v), true
		}
		if v.kind != jArr {
			return "", false
		}
		_, composite := ts.compositeElem(t.Elt)
		return snipList(v.arr, ts.typeString(t)+"{", "}", "", "\t", func(item *jnode, _ string) string {
			return ts.element(t.Elt, item, composite)
		}), true
	case *ast.MapType:
		if v.kind != jObj {
			return "", false
		}
		return ts.mapLiteral(ts.typeString(t), t.Value, v), true
	}
	return snipGoAny(v), true
}

// compositeElem reports whether a slice or map element type is a struct
// (or pointer to one), whose literal can drop its type.
func (ts *snipGoTypes) compositeElem(e ast.Expr) (string, bool) {
	if s, ok := e.(*ast.StarExpr); ok {
		e = s.X
	}
	if x, ok := e.(*ast.Ident); ok {
		if _, isStruct := ts.structs[x.Name]; isStruct {
			return x.Name, true
		}
	}
	return "", false
}

// element is an item of a slice or map literal (null is the zero value).
func (ts *snipGoTypes) element(e ast.Expr, v *jnode, elide bool) string {
	if s, ok := ts.literal(e, v, elide); ok {
		return s
	}
	return ts.zero(e)
}

func (ts *snipGoTypes) zero(e ast.Expr) string {
	if x, ok := e.(*ast.Ident); ok {
		switch x.Name {
		case "string":
			return `""`
		case "bool":
			return "false"
		case "int", "int32", "int64", "float32", "float64", "byte":
			return "0"
		}
		if _, isStruct := ts.structs[x.Name]; isStruct {
			return ts.typeString(x) + "{}"
		}
		if u, ok := ts.named[x.Name]; ok {
			if _, isIdent := u.(*ast.Ident); isIdent {
				return ts.typeString(x) + `("")`
			}
		}
	}
	if s, ok := e.(*ast.SelectorExpr); ok && ts.typeString(s) == "time.Time" {
		return "time.Time{}"
	}
	return "nil"
}

func (ts *snipGoTypes) mapLiteral(typ string, elem ast.Expr, v *jnode) string {
	if len(v.keys) == 0 {
		return typ + "{}"
	}
	_, composite := ts.compositeElem(elem)
	var sb strings.Builder
	sb.WriteString(typ + "{\n")
	for i, k := range v.keys {
		sb.WriteString(strconv.Quote(k) + ": " + ts.element(elem, v.vals[i], composite) + ",\n")
	}
	return sb.String() + "}"
}

func (ts *snipGoTypes) identLiteral(name string, v *jnode, elide bool) string {
	switch name {
	case "string":
		return strconv.Quote(v.text())
	case "int", "int32", "int64", "byte":
		return snipInt(v)
	case "float32", "float64":
		if v.kind == jNum {
			return v.s
		}
		return "0"
	case "bool":
		return strconv.FormatBool(v.kind == jBool && v.b)
	case "any":
		return snipGoAny(v)
	}
	if _, ok := ts.structs[name]; ok {
		return ts.structLiteral(name, v, elide)
	}
	if u, ok := ts.named[name]; ok {
		qualified := ts.qual + "." + name
		if v.kind == jStr {
			if c, ok := ts.consts[name][v.s]; ok {
				return ts.qual + "." + c
			}
		}
		switch ut := u.(type) {
		case *ast.MapType:
			if v.kind == jObj {
				return ts.mapLiteral(qualified, ut.Value, v)
			}
			return qualified + "{}"
		case *ast.ArrayType:
			if s, ok := ts.literal(ut, v, false); ok {
				return qualified + "(" + s + ")"
			}
			return "nil"
		}
		if s, ok := ts.literal(u, v, false); ok {
			return qualified + "(" + s + ")"
		}
		return ts.zero(&ast.Ident{Name: name})
	}
	return snipGoAny(v)
}

// typedLiteral is v as an expression whose type is exactly e, for ptr().
func (ts *snipGoTypes) typedLiteral(e ast.Expr, v *jnode) string {
	if x, ok := e.(*ast.Ident); ok {
		switch x.Name {
		case "int", "int32", "int64", "float32", "float64", "byte":
			s, _ := ts.literal(x, v, false)
			return x.Name + "(" + s + ")"
		case "any":
			return "any(" + snipGoAny(v) + ")"
		}
		if _, ok := ts.named[x.Name]; ok {
			s := ts.identLiteral(x.Name, v, false)
			if !strings.HasPrefix(s, ts.qual+".") {
				return ts.qual + "." + x.Name + "(" + s + ")"
			}
			return s
		}
	}
	s, _ := ts.literal(e, v, false)
	return s
}

func (ts *snipGoTypes) structLiteral(name string, v *jnode, elide bool) string {
	prefix := ts.qual + "." + name
	if elide {
		prefix = ""
	}
	if v.kind != jObj {
		return prefix + "{}"
	}
	var sb strings.Builder
	for _, f := range ts.structs[name].Fields.List {
		// An unexported field (a property name with no upper case, e.g. 日本語)
		// cannot be set from another package.
		if len(f.Names) != 1 || f.Tag == nil || !f.Names[0].IsExported() {
			continue
		}
		tag, err := strconv.Unquote(f.Tag.Value)
		if err != nil {
			continue
		}
		key, _, _ := strings.Cut(reflect.StructTag(tag).Get("json"), ",")
		child, ok := v.get(key)
		if !ok {
			continue
		}
		if s, ok := ts.literal(f.Type, child, false); ok {
			sb.WriteString(f.Names[0].Name + ": " + s + ",\n")
		}
	}
	if sb.Len() == 0 {
		return prefix + "{}"
	}
	return prefix + "{\n" + sb.String() + "}"
}

func snipGoTime(v *jnode) string {
	t, err := time.Parse(time.RFC3339Nano, v.s)
	if v.kind != jStr || err != nil {
		return "time.Now()"
	}
	t = t.UTC()
	return fmt.Sprintf("time.Date(%d, time.%s, %d, %d, %d, %d, %d, time.UTC)",
		t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond())
}

// snipGoBytes is a []byte: JSON carries bytes as base64.
func snipGoBytes(v *jnode) string {
	if b, err := base64.StdEncoding.DecodeString(v.s); v.kind == jStr && err == nil && utf8.Valid(b) {
		return "[]byte(" + strconv.Quote(string(b)) + ")"
	}
	return "[]byte(" + strconv.Quote(v.text()) + ")"
}

// snipGoAny is v as a Go value of type any.
func snipGoAny(v *jnode) string {
	switch v.kind {
	case jStr:
		return strconv.Quote(v.s)
	case jNull:
		return "nil"
	case jArr:
		return snipList(v.arr, "[]any{", "}", "", "\t", func(item *jnode, _ string) string { return snipGoAny(item) })
	case jObj:
		if len(v.keys) == 0 {
			return "map[string]any{}"
		}
		var sb strings.Builder
		sb.WriteString("map[string]any{\n")
		for i, k := range v.keys {
			sb.WriteString(strconv.Quote(k) + ": " + snipGoAny(v.vals[i]) + ",\n")
		}
		return sb.String() + "}"
	case jBool, jNum:
		// below
	}
	return v.text()
}

// gofmt formats Go source; the input is returned as it is when it does not
// parse (the tests parse every Go snippet, so that would fail them).
func snipGofmt(src string) string {
	out, err := format.Source([]byte(src))
	if err != nil {
		return src
	}
	return string(out)
}

// snipGoEventName is the event struct's (unexported) name: the generated root
// type less its "Data" suffix, lower camel case.
func snipGoEventName(root string) string {
	name := strings.TrimSuffix(root, "Data")
	if name == "" {
		return "event"
	}
	r, size := utf8.DecodeRuneInString(name)
	name = string(unicode.ToLower(r)) + name[size:]
	if token.IsKeyword(name) || snipGoReserved[name] {
		return name + "Event"
	}
	return name
}
