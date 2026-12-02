package schemacodegen

import (
	"errors"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ExampleOption configures ExampleRich.
type ExampleOption func(*exampleGen)

// WithRefResolver lets the caller resolve $refs against its own document
// (for instance an OpenAPI spec's "#/components/schemas/X"). A ref the
// resolver does not know falls back to local resolution against the schema.
func WithRefResolver(fn func(ref string) (Value, bool)) ExampleOption {
	return func(g *exampleGen) { g.resolver = fn }
}

const (
	exampleMaxDepth = 12
	exampleBudget   = 4000
	// exampleTSID is a valid-looking 13-character Crockford Base32 platform id.
	exampleTSID = "0HZXEQ5Y8JY5Z"
)

// ExampleRich generates a realistic, deterministic sample payload for a JSON
// Schema / OpenAPI schema object. Unlike Example it honours example,
// examples, default, const and enum, resolves $ref, merges allOf, understands
// nullable type arrays, string formats and property-name hints. Object key
// order follows the document.
func ExampleRich(schema Schema, opts ...ExampleOption) (Value, error) {
	if schema.kind != KindObject && schema.kind != KindArray && (schema.kind != KindBool || !schema.b) {
		return Value{}, errors.New("schema must be a JSON object")
	}
	g := &exampleGen{root: schema, refs: map[string]bool{}, budget: exampleBudget}
	for _, o := range opts {
		o(g)
	}
	return g.node(schema, "", 0), nil
}

type exampleGen struct {
	root     Value
	resolver func(string) (Value, bool)
	refs     map[string]bool // $refs on the current path
	budget   int
}

func (g *exampleGen) resolve(ref string) (Value, bool) {
	if g.resolver != nil {
		if v, ok := g.resolver(ref); ok {
			return v, true
		}
	}
	return resolveLocalRef(g.root, ref)
}

func emptyObject() Value { return objValue(newObject()) }

func (g *exampleGen) node(s Value, name string, depth int) Value {
	g.budget--
	if s.kind != KindObject {
		if (s.kind == KindBool && s.b) || s.kind == KindArray {
			return emptyObject()
		}
		return nullValue()
	}
	if g.budget < 0 || depth > exampleMaxDepth {
		if objectish(s) {
			return emptyObject()
		}
		return nullValue()
	}

	if v, ok := s.Lookup("example"); ok {
		return v
	}
	if v, ok := s.Lookup("examples"); ok && v.kind == KindArray && len(v.arr) > 0 {
		return v.arr[0]
	}
	if v, ok := s.Lookup("default"); ok {
		return v
	}
	if v, ok := s.Lookup("const"); ok {
		return v
	}
	if v, ok := s.Lookup("enum"); ok && v.kind == KindArray && len(v.arr) > 0 {
		for _, e := range v.arr {
			if e.kind != KindNull {
				return e
			}
		}
		return v.arr[0]
	}

	if ref, ok := refOf(s); ok {
		target, found := g.resolve(ref)
		if !found {
			return nullValue()
		}
		if g.refs[ref] {
			if objectish(target) {
				return emptyObject()
			}
			return nullValue()
		}
		g.refs[ref] = true
		defer delete(g.refs, ref)
		return g.node(target, name, depth+1)
	}

	if a, ok := s.Lookup("allOf"); ok && a.kind == KindArray && len(a.arr) > 0 {
		if merged, ok := mergeAllOf(s, g.resolve); ok {
			return g.object(merged, depth)
		}
		return g.node(a.arr[0], name, depth+1)
	}

	if _, hasProps := s.Lookup("properties"); !hasProps {
		for _, kw := range []string{"anyOf", "oneOf"} {
			if v, ok := s.Lookup(kw); ok && v.kind == KindArray && len(v.arr) > 0 {
				return g.node(g.firstNonNull(v.arr), name, depth+1)
			}
		}
	}

	typ := g.typeOf(s)
	switch typ {
	case "object":
		return g.object(s, depth)
	case "array":
		return g.array(s, depth)
	case "string":
		return strValue(g.str(s, name))
	case "integer", "number":
		return numValue(g.num(s, typ == "integer"))
	case "boolean":
		return boolValue(true)
	case "null":
		return nullValue()
	}
	return emptyObject()
}

// firstNonNull picks the first variant that is not the null schema.
func (g *exampleGen) firstNonNull(vs []Value) Value {
	for _, v := range vs {
		if t, ok := v.Lookup("type"); ok && t.isString("null") {
			continue
		}
		if c, ok := v.Lookup("const"); ok && c.kind == KindNull {
			continue
		}
		return v
	}
	return vs[0]
}

// typeOf is the effective type: the first non-null of a type array, or one
// inferred from keywords when type is missing.
func (g *exampleGen) typeOf(s Value) string {
	if t, ok := s.Lookup("type"); ok {
		typ, hasNull := nonNullType(t)
		if typ != "" {
			return typ
		}
		if hasNull {
			return "null"
		}
	}
	for _, k := range []string{"properties", "additionalProperties", "patternProperties"} {
		if _, ok := s.Lookup(k); ok {
			return "object"
		}
	}
	for _, k := range []string{"items", "prefixItems"} {
		if _, ok := s.Lookup(k); ok {
			return "array"
		}
	}
	for _, k := range []string{"format", "pattern", "minLength", "maxLength"} {
		if _, ok := s.Lookup(k); ok {
			return "string"
		}
	}
	for _, k := range []string{"minimum", "maximum", "exclusiveMinimum", "exclusiveMaximum", "multipleOf"} {
		if _, ok := s.Lookup(k); ok {
			return "number"
		}
	}
	return ""
}

func (g *exampleGen) object(s Value, depth int) Value {
	out := newObject()
	if p, ok := s.Lookup("properties"); ok && p.kind == KindObject && len(p.obj.keys) > 0 {
		for i, k := range p.obj.keys {
			out.set(k, g.node(p.obj.vals[i], k, depth+1))
		}
		return objValue(out)
	}
	if a, ok := s.Lookup("additionalProperties"); ok && (a.kind == KindObject) {
		out.set("key", g.node(a, "", depth+1))
		return objValue(out)
	}
	if pp, ok := s.Lookup("patternProperties"); ok && pp.kind == KindObject && len(pp.obj.vals) > 0 && pp.obj.vals[0].kind == KindObject {
		out.set("key", g.node(pp.obj.vals[0], "", depth+1))
		return objValue(out)
	}
	return objValue(out)
}

func (g *exampleGen) array(s Value, depth int) Value {
	if p, ok := s.Lookup("prefixItems"); ok && p.kind == KindArray {
		out := make([]Value, len(p.arr))
		for i, e := range p.arr {
			out[i] = g.node(e, "", depth+1)
		}
		return arrValue(out)
	}
	if it, ok := s.Lookup("items"); ok {
		switch it.kind {
		case KindObject:
			return arrValue([]Value{g.node(it, "", depth+1)})
		case KindArray: // draft-4 tuple form
			out := make([]Value, len(it.arr))
			for i, e := range it.arr {
				out[i] = g.node(e, "", depth+1)
			}
			return arrValue(out)
		case KindUndefined, KindNull, KindBool, KindNumber, KindString:
		}
	}
	return arrValue([]Value{})
}

var formatExamples = map[string]string{
	"date-time": "2026-03-14T09:30:00Z",
	"date":      "2026-03-14",
	"time":      "09:30:00Z",
	"duration":  "PT15M",
	"uuid":      "3fa85f64-5717-4562-b3fc-2c963f66afa6",
	"email":     "user@example.com",
	"uri":       "https://example.com",
	"url":       "https://example.com",
	"hostname":  "example.com",
	"ipv4":      "192.0.2.10",
	"ipv6":      "2001:db8::10",
	"byte":      "U3dhZ2dlciByb2Nrcw==",
	"password":  "********",
}

func (g *exampleGen) str(s Value, name string) string {
	out := "string"
	if f, ok := s.Lookup("format"); ok && f.kind == KindString && formatExamples[f.s] != "" {
		out = formatExamples[f.s]
	} else if h := nameHint(name); h != "" {
		out = h
	}
	if ml, ok := s.Lookup("maxLength"); ok && ml.kind == KindNumber && ml.n >= 0 && utf8.RuneCountInString(out) > int(ml.n) {
		out = string([]rune(out)[:int(ml.n)])
	}
	return out
}

func (g *exampleGen) num(s Value, integer bool) float64 {
	numAt := func(k string) (float64, bool) {
		v, ok := s.Lookup(k)
		if ok && v.kind == KindNumber {
			return v.n, true
		}
		return 0, false
	}
	var n float64
	if m, ok := numAt("minimum"); ok {
		n = m
	} else if m, ok := numAt("exclusiveMinimum"); ok {
		n = m + 1
	} else if m, ok := numAt("maximum"); ok && m < 0 {
		n = m
	}
	if mx, ok := numAt("maximum"); ok && n > mx {
		n = mx
	}
	if integer {
		n = math.Ceil(n)
	}
	return n
}

// words splits camelCase / snake_case / kebab-case into lower-case tokens.
func words(name string) []string {
	var out []string
	var cur []rune
	flush := func() {
		if len(cur) > 0 {
			out = append(out, strings.ToLower(string(cur)))
			cur = nil
		}
	}
	rs := []rune(name)
	for i, r := range rs {
		switch {
		case !unicode.IsLetter(r) && !unicode.IsDigit(r):
			flush()
		case unicode.IsUpper(r) && len(cur) > 0 &&
			(unicode.IsLower(rs[i-1]) || unicode.IsDigit(rs[i-1]) ||
				(i+1 < len(rs) && unicode.IsLower(rs[i+1]) && unicode.IsUpper(rs[i-1]))):
			flush()
			cur = append(cur, r)
		default:
			cur = append(cur, r)
		}
	}
	flush()
	return out
}

// nameHint maps a property name to a plausible sample string, or "".
func nameHint(name string) string {
	ws := words(name)
	if len(ws) == 0 {
		return ""
	}
	last := ws[len(ws)-1]
	switch last {
	case "id":
		return exampleTSID
	case "email":
		return "user@example.com"
	case "url", "uri", "href", "link":
		return "https://example.com"
	case "timestamp", "time", "since", "until":
		return "2026-03-14T09:30:00Z"
	case "at":
		if len(ws) > 1 {
			return "2026-03-14T09:30:00Z"
		}
	case "date":
		return "2026-03-14"
	case "code":
		return "example-code"
	case "name":
		return "Example name"
	case "description":
		return "Example description"
	case "currency":
		return "USD"
	case "country":
		return "US"
	}
	return ""
}
