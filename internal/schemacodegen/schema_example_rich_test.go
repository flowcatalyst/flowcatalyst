package schemacodegen

import (
	goparser "go/parser"
	"go/token"
	"strings"
	"testing"
)

func mustParse(t *testing.T, src string) Value {
	t.Helper()
	v, err := Parse(src)
	if err != nil {
		t.Fatalf("parse %s: %v", src, err)
	}
	return v
}

func richJSON(t *testing.T, src string, opts ...ExampleOption) string {
	t.Helper()
	ex, err := ExampleRich(mustParse(t, src), opts...)
	if err != nil {
		t.Fatalf("ExampleRich(%s): %v", src, err)
	}
	return Stringify(ex, "")
}

func TestExampleRichRules(t *testing.T) {
	cases := []struct{ name, schema, want string }{
		{"example", `{"type":"string","example":"x","default":"d"}`, `"x"`},
		{"examples array", `{"type":"integer","examples":[7,8]}`, `7`},
		{"example null verbatim", `{"type":"string","example":null}`, `null`},
		{"default", `{"type":"string","default":"d","enum":["e"]}`, `"d"`},
		{"const", `{"const":5,"enum":[6]}`, `5`},
		{"enum first", `{"enum":["a","b"]}`, `"a"`},
		{"enum skips leading null", `{"enum":[null,"a"]}`, `"a"`},
		{"enum only null", `{"enum":[null]}`, `null`},
		{"type array nullable", `{"type":["null","integer"]}`, `0`},
		{"nullable 3.0 ignored", `{"type":"string","nullable":true,"format":"date"}`, `"2026-03-14"`},
		{"only null type", `{"type":["null"]}`, `null`},
		{"anyOf skips null", `{"anyOf":[{"type":"null"},{"type":"boolean"}]}`, `true`},
		{"oneOf first", `{"oneOf":[{"type":"string"},{"type":"integer"}]}`, `"string"`},
		{"anyOf all null", `{"anyOf":[{"type":"null"}]}`, `null`},
		{"implicit object", `{"properties":{"a":{"type":"boolean"}}}`, `{"a":true}`},
		{"object keeps order", `{"type":"object","properties":{"z":{"type":"integer"},"a":{"type":"integer"}}}`, `{"z":0,"a":0}`},
		{"additionalProperties", `{"type":"object","additionalProperties":{"type":"integer"}}`, `{"key":0}`},
		{"additionalProperties ignored with properties", `{"type":"object","properties":{"a":{"type":"string"}},"additionalProperties":{"type":"integer"}}`, `{"a":"string"}`},
		{"patternProperties", `{"type":"object","patternProperties":{"^a":{"type":"boolean"}}}`, `{"key":true}`},
		{"array one item", `{"type":"array","minItems":4,"items":{"type":"integer"}}`, `[0]`},
		{"prefixItems", `{"type":"array","prefixItems":[{"type":"string"},{"type":"boolean"}]}`, `["string",true]`},
		{"integer minimum", `{"type":"integer","minimum":3}`, `3`},
		{"integer exclusiveMinimum", `{"type":"integer","exclusiveMinimum":9}`, `10`},
		{"number minimum", `{"type":"number","minimum":1.5}`, `1.5`},
		{"number default zero", `{"type":"number"}`, `0`},
		{"boolean", `{"type":"boolean"}`, `true`},
		{"null", `{"type":"null"}`, `null`},
		{"maxLength truncates", `{"type":"string","maxLength":3}`, `"str"`},
		{"format beats name", `{"type":"object","properties":{"id":{"type":"string","format":"email"}}}`, `{"id":"user@example.com"}`},
		{"untyped empty", `{}`, `{}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := richJSON(t, c.schema); got != c.want {
				t.Errorf("got %s, want %s", got, c.want)
			}
		})
	}
}

func TestExampleRichFormatsAndHints(t *testing.T) {
	formats := map[string]string{
		"date-time": "2026-03-14T09:30:00Z", "date": "2026-03-14", "time": "09:30:00Z", "duration": "PT15M",
		"uuid": "3fa85f64-5717-4562-b3fc-2c963f66afa6", "email": "user@example.com", "uri": "https://example.com",
		"url": "https://example.com", "hostname": "example.com", "ipv4": "192.0.2.10", "ipv6": "2001:db8::10",
		"byte": "U3dhZ2dlciByb2Nrcw==", "password": "********",
	}
	for f, want := range formats {
		if got := richJSON(t, `{"type":"string","format":"`+f+`"}`); got != `"`+want+`"` {
			t.Errorf("format %s: got %s", f, got)
		}
	}
	hints := map[string]string{
		"id": exampleTSID, "userId": exampleTSID, "user_id": exampleTSID, "email": "user@example.com",
		"contactEmail": "user@example.com", "url": "https://example.com", "profile_href": "https://example.com",
		"link": "https://example.com", "createdAt": "2026-03-14T09:30:00Z", "created_at": "2026-03-14T09:30:00Z",
		"timestamp": "2026-03-14T09:30:00Z", "dueDate": "2026-03-14", "date": "2026-03-14", "code": "example-code",
		"name": "Example name", "firstName": "Example name", "description": "Example description",
		"currency": "USD", "country": "US", "other": "string", "at": "string", "valid": "string",
	}
	for name, want := range hints {
		got := richJSON(t, `{"type":"object","properties":{"`+name+`":{"type":"string"}}}`)
		if got != `{"`+name+`":"`+want+`"}` {
			t.Errorf("hint %s: got %s, want %s", name, got, want)
		}
	}
	if len(exampleTSID) != 13 || strings.ContainsAny(exampleTSID, "ILOU") {
		t.Errorf("exampleTSID %q is not a valid Crockford TSID", exampleTSID)
	}
}

func TestExampleRichRefs(t *testing.T) {
	doc := `{"$defs":{"A":{"type":"object","properties":{"self":{"$ref":"#/$defs/A"},"list":{"type":"array","items":{"$ref":"#/$defs/A"}},"n":{"type":"integer"}}},
	"Str":{"type":"string","format":"date"},"a~b/c":{"type":"boolean"}},
	"definitions":{"D":{"type":"integer","minimum":2}},
	"components":{"schemas":{"C":{"type":"string","enum":["q"]}}},
	"type":"object","properties":{"a":{"$ref":"#/$defs/A"},"s":{"$ref":"#/$defs/Str"},"d":{"$ref":"#/definitions/D"},
	"c":{"$ref":"#/components/schemas/C"},"e":{"$ref":"#/$defs/a~0b~1c"},"missing":{"$ref":"#/nope"},"remote":{"$ref":"other.json#/X"}}}`
	got := richJSON(t, doc)
	want := `{"a":{"self":{},"list":[{}],"n":0},"s":"2026-03-14","d":2,"c":"q","e":true,"missing":null,"remote":null}`
	if got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}

	// A cycle through a non-object target yields null.
	if got := richJSON(t, `{"$defs":{"X":{"$ref":"#/$defs/X"}},"properties":{"x":{"$ref":"#/$defs/X"}}}`); got != `{"x":null}` {
		t.Errorf("non-object cycle: %s", got)
	}
}

func TestExampleRichAllOf(t *testing.T) {
	got := richJSON(t, `{"$defs":{"Base":{"type":"object","properties":{"id":{"type":"string"},"b":{"type":"integer"}}}},
	"allOf":[{"$ref":"#/$defs/Base"},{"properties":{"c":{"type":"boolean"},"id":{"type":"string","format":"uuid"}}},{"properties":{"d":{"type":"null"}}}]}`)
	want := `{"id":"3fa85f64-5717-4562-b3fc-2c963f66afa6","b":0,"c":true,"d":null}`
	if got != want {
		t.Errorf("got %s\nwant %s", got, want)
	}
	if got := richJSON(t, `{"allOf":[{"type":"integer","minimum":4},{"maximum":9}]}`); got != `4` {
		t.Errorf("scalar allOf: %s", got)
	}
	// Own properties come before allOf-contributed ones.
	if got := richJSON(t, `{"properties":{"own":{"type":"string"}},"allOf":[{"properties":{"extra":{"type":"string"}}}]}`); got != `{"own":"string","extra":"string"}` {
		t.Errorf("own+allOf: %s", got)
	}
}

func TestExampleRichDepthAndBudget(t *testing.T) {
	// Depth cap: 30 nested objects terminate with {} at the cap.
	s := `{"type":"string"}`
	for range 30 {
		s = `{"type":"object","properties":{"n":` + s + `}}`
	}
	got := richJSON(t, s)
	if strings.Count(got, `"n"`) > exampleMaxDepth+1 || !strings.HasSuffix(got, strings.Repeat("}", 1)) {
		t.Errorf("depth cap not applied: %s", got)
	}

	// Budget: an exponentially branching ref graph stays small and fast.
	defs := `"N":{"type":"object","properties":{"a":{"$ref":"#/$defs/M"},"b":{"$ref":"#/$defs/M"},"c":{"$ref":"#/$defs/M"}}},` +
		`"M":{"type":"object","properties":{"a":{"$ref":"#/$defs/K"},"b":{"$ref":"#/$defs/K"},"c":{"$ref":"#/$defs/K"}}},` +
		`"K":{"type":"object","properties":{"a":{"$ref":"#/$defs/N"},"b":{"$ref":"#/$defs/N"},"c":{"$ref":"#/$defs/N"}}}`
	out := richJSON(t, `{"$defs":{`+defs+`},"$ref":"#/$defs/N"}`)
	if len(out) > 1<<20 {
		t.Errorf("output too large: %d bytes", len(out))
	}
}

func TestExampleRichDeterministicAndErrors(t *testing.T) {
	src := mustParse(t, readFile(t, "testdata/schemas/rich_rules.json"))
	a, _ := ExampleRich(src)
	b, _ := ExampleRich(src)
	if Stringify(a, "  ") != Stringify(b, "  ") {
		t.Error("not deterministic")
	}
	for _, bad := range []string{`"str"`, `3`, `null`, `false`} {
		if _, err := ExampleRich(mustParse(t, bad)); err == nil {
			t.Errorf("ExampleRich(%s) should error", bad)
		}
	}
	if _, err := ExampleRich(mustParse(t, `true`)); err != nil {
		t.Errorf("true schema: %v", err)
	}
}

// TestExampleRichOpenAPIComponent resolves refs through WithRefResolver the
// way an API-docs page would: the component lives in a separate OpenAPI
// document, not in the schema being rendered.
func TestExampleRichOpenAPIComponent(t *testing.T) {
	spec := mustParse(t, `{
	  "openapi":"3.0.3",
	  "components":{"schemas":{
	    "Order":{"type":"object","required":["id","customer"],"properties":{
	      "id":{"type":"string"},
	      "status":{"$ref":"#/components/schemas/Status"},
	      "customer":{"$ref":"#/components/schemas/Customer"},
	      "lines":{"type":"array","items":{"$ref":"#/components/schemas/Line"}},
	      "placedAt":{"type":"string","format":"date-time"},
	      "note":{"type":"string","nullable":true},
	      "parent":{"$ref":"#/components/schemas/Order"}}},
	    "Status":{"type":"string","enum":["PENDING","SHIPPED"]},
	    "Customer":{"allOf":[{"$ref":"#/components/schemas/Party"},{"type":"object","properties":{"loyalty":{"type":"integer","minimum":1}}}]},
	    "Party":{"type":"object","properties":{"name":{"type":"string"},"email":{"type":"string","format":"email"}}},
	    "Line":{"type":"object","properties":{"sku":{"type":"string","example":"SKU-1"},"qty":{"type":"integer","minimum":1}}}
	  }}}`)
	resolver := func(ref string) (Value, bool) { return resolveLocalRef(spec, ref) }
	schema := mustParse(t, `{"$ref":"#/components/schemas/Order"}`)

	if _, err := ExampleRich(schema); err != nil {
		t.Fatal(err)
	}
	// Without the resolver the ref cannot be found: null, not a panic.
	if ex, _ := ExampleRich(schema); Stringify(ex, "") != "null" {
		t.Errorf("unresolved ref: %s", Stringify(ex, ""))
	}

	ex, err := ExampleRich(schema, WithRefResolver(resolver))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":"0HZXEQ5Y8JY5Z","status":"PENDING","customer":{"name":"Example name","email":"user@example.com","loyalty":1},` +
		`"lines":[{"sku":"SKU-1","qty":1}],"placedAt":"2026-03-14T09:30:00Z","note":"string","parent":{}}`
	if got := Stringify(ex, ""); got != want {
		t.Errorf("got  %s\nwant %s", got, want)
	}
}

func TestGoGenerator(t *testing.T) {
	src := `{"type":"object","properties":{
	  "id":{"type":"string"},"when":{"type":"string","format":"date-time"},"note":{"type":["string","null"]},
	  "state":{"type":"string","enum":["ON","OFF"]},"meta":{"type":"object","properties":{"k":{"type":"string"}},"required":["k"]},
	  "bag":{"type":"object","additionalProperties":{"type":"integer"}}},"required":["id","note"]}`
	out, err := Go(mustParse(t, src), "app:dom:thing:done")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"package thing", `import "time"`, "type ThingDoneData struct",
		"ID    string", "`json:\"id\"`", "Note  *string", "`json:\"note\"`",
		"*time.Time", "`json:\"when,omitempty\"`", "*ThingDoneDataState", "ThingDoneDataStateOn", `= "OFF"`,
		"Meta  *ThingDoneDataMeta", "map[string]int64", "type ThingDoneDataMeta struct",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in:\n%s", want, out)
		}
	}
	if _, err := goparser.ParseFile(token.NewFileSet(), "x.go", out, goparser.AllErrors); err != nil {
		t.Errorf("generated Go does not parse: %v\n%s", err, out)
	}
	if _, err := Go(mustParse(t, `{"properties":{"a":null}}`), "a:b:c:d"); err == nil {
		t.Error("null property should error like the other generators")
	}
	if got, _ := GenerateCode(mustParse(t, `{"type":"object"}`), "a:b:c:d", LangGo); !strings.Contains(got, "type CDData map[string]any") {
		t.Errorf("GenerateCode(go) = %q", got)
	}
}

func TestGoGeneratedAlwaysParses(t *testing.T) {
	for _, name := range schemaNames(t) {
		src := readFile(t, "testdata/schemas/"+name+".json")
		v, ok := parsedViewerSchema(src)
		if !ok {
			continue
		}
		out, err := Go(v, defaultEventCode)
		if err != nil {
			continue
		}
		if _, perr := goparser.ParseFile(token.NewFileSet(), name+".go", out, goparser.AllErrors); perr != nil {
			t.Errorf("%s: generated Go does not parse: %v\n%s", name, perr, out)
		}
	}
}
