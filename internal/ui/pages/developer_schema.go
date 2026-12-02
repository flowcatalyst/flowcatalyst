package pages

import (
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/schemacodegen"
)

// The API docs' schema tree and examples. The document is held as
// schemacodegen's order-preserving JSON model, so properties, keywords and
// paths keep the order the document gives them.

// oaVal is a node of the parsed document.
type oaVal = schemacodegen.Value

func oaGet(v oaVal, key string) oaVal {
	x, _ := v.Lookup(key)
	return x
}

func oaHas(v oaVal, key string) bool {
	_, ok := v.Lookup(key)
	return ok
}

// oaStr is a string member ("" when absent or not a string).
func oaStr(v oaVal, key string) string { return oaGet(v, key).String() }

// oaTrue reports whether a member is the boolean true.
func oaTrue(v oaVal, key string) bool {
	x := oaGet(v, key)
	return x.Kind() == schemacodegen.KindBool && schemacodegen.Stringify(x, "") == "true"
}

func oaIsObject(v oaVal) bool { return v.Kind() == schemacodegen.KindObject }

// oaItems is an array's elements. The value model exposes objects but not
// array elements, so the array is written out and its elements read back;
// arrays in a document (tags, parameters, required, enum, allOf) are small.
func oaItems(v oaVal) []oaVal {
	if v.Kind() != schemacodegen.KindArray {
		return nil
	}
	var raws []json.RawMessage
	if json.Unmarshal([]byte(schemacodegen.Stringify(v, "")), &raws) != nil {
		return nil
	}
	out := make([]oaVal, 0, len(raws))
	for _, r := range raws {
		if e, err := schemacodegen.Parse(string(r)); err == nil {
			out = append(out, e)
		}
	}
	return out
}

// oaStrings is the strings of an array (anything else skipped).
func oaStrings(v oaVal) []string {
	var out []string
	for _, e := range oaItems(v) {
		if e.Kind() == schemacodegen.KindString && e.String() != "" {
			out = append(out, e.String())
		}
	}
	return out
}

// oaJSON is a value as compact JSON.
func oaJSON(v oaVal) string { return schemacodegen.Stringify(v, "") }

// oaText is a value for display: a string as itself, anything else as JSON.
func oaText(v oaVal) string {
	if v.Kind() == schemacodegen.KindString {
		return v.String()
	}
	return oaJSON(v)
}

// oaQuote is s as a JSON string literal (no HTML escaping).
func oaQuote(s string) string {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

// oaLookup follows a local JSON pointer ("#/components/schemas/Name").
func oaLookup(root oaVal, ref string) (oaVal, bool) {
	rest, ok := strings.CutPrefix(ref, "#")
	if !ok {
		return oaVal{}, false
	}
	if rest == "" {
		return root, true
	}
	rest, ok = strings.CutPrefix(rest, "/")
	if !ok {
		return oaVal{}, false
	}
	cur := root
	for seg := range strings.SplitSeq(rest, "/") {
		if dec, err := url.PathUnescape(seg); err == nil {
			seg = dec
		}
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		switch cur.Kind() {
		case schemacodegen.KindObject:
			next, found := cur.Lookup(seg)
			if !found {
				return oaVal{}, false
			}
			cur = next
		case schemacodegen.KindArray:
			items := oaItems(cur)
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(items) {
				return oaVal{}, false
			}
			cur = items[i]
		case schemacodegen.KindUndefined, schemacodegen.KindNull, schemacodegen.KindBool, schemacodegen.KindNumber, schemacodegen.KindString:
			return oaVal{}, false
		}
	}
	return cur, true
}

// oaModelRef is the prefix of a reference to a named model.
const oaModelRef = "#/components/schemas/"

// oaModelName is the model a reference names ("" if it is not one).
func oaModelName(ref string) string {
	name, ok := strings.CutPrefix(ref, oaModelRef)
	if !ok || name == "" || strings.Contains(name, "/") {
		return ""
	}
	if dec, err := url.PathUnescape(name); err == nil {
		name = dec
	}
	return strings.ReplaceAll(strings.ReplaceAll(name, "~1", "/"), "~0", "~")
}

// ── the tree ───────────────────────────────────────────────────────────

const (
	// A tree expands references down to this depth and shows at most this
	// many rows; past either a reference is shown as its model's name (a
	// link to the model) without its members.
	oaTreeMaxDepth = 10
	oaTreeBudget   = 1500
)

// oaTypePart is a piece of a type label: text, or a model name linking to
// the model.
type oaTypePart struct {
	Text, Href string
}

// oaFact is one labelled detail of a schema (default, example, a
// constraint), shown as code.
type oaFact struct {
	Label, Value string
}

// oaNode is one row of a schema tree.
type oaNode struct {
	// Name is the property name; Label names a row that is not a property
	// (an alternative, the values of a map).
	Name, Label string
	Type        []oaTypePart
	Required    bool
	Nullable    bool
	ReadOnly    bool
	WriteOnly   bool
	Deprecated  bool
	Description string
	Enum        []string
	Facts       []oaFact
	// Children are the members; when Combinator is set they are
	// alternatives ("One of").
	Children   []oaNode
	Combinator string
	// Note says why a row is not expanded (recursion, depth, size).
	Note string
	// model is the model the row is (a reference), for the array label.
	model string
}

// oaTree builds schema trees against one document.
type oaTree struct {
	root oaVal
	// href is a model's link.
	href func(model string) string
	// skip drops properties marked with this keyword (readOnly in a
	// request, writeOnly in a response).
	skip   string
	budget int
	stack  []string
}

func newOATree(root oaVal, href func(string) string, skip string) *oaTree {
	return &oaTree{root: root, href: href, skip: skip, budget: oaTreeBudget}
}

func (t *oaTree) modelPart(name string) oaTypePart {
	if t.href == nil {
		return oaTypePart{Text: name}
	}
	return oaTypePart{Text: name, Href: t.href(name)}
}

// node builds a schema's row and, within the limits, its members.
func (t *oaTree) node(s oaVal, depth int) oaNode {
	t.budget--
	base := len(t.stack)
	defer func() { t.stack = t.stack[:base] }()

	var n oaNode
	// Follow references. Keywords next to a $ref (OpenAPI 3.1) describe
	// this use of the model, so they win over the model's own.
	for range oaMaxDepth {
		ref := oaStr(s, "$ref")
		if ref == "" {
			break
		}
		t.siblings(s, &n)
		name := oaModelName(ref)
		if n.model == "" && name != "" {
			n.model = name
		}
		label := cmpOrString(name, ref)
		if slices.Contains(t.stack, ref) {
			n.Type = []oaTypePart{t.modelPart(label)}
			n.Note = "Refers back to " + label + " (recursive); see the model."
			return n
		}
		target, ok := oaLookup(t.root, ref)
		if !ok {
			n.Type = []oaTypePart{{Text: label}}
			n.Note = "The reference " + ref + " is not in this document."
			return n
		}
		if depth >= oaTreeMaxDepth || t.budget <= 0 {
			n.Type = []oaTypePart{t.modelPart(label)}
			n.Note = "Not expanded here; see the model."
			return n
		}
		t.stack = append(t.stack, ref)
		s = target
	}
	if !oaIsObject(s) {
		// true / {} / anything: any value.
		if len(n.Type) == 0 {
			n.Type = []oaTypePart{{Text: "any"}}
		}
		return n
	}
	t.siblings(s, &n)

	// A nullable wrapper (anyOf/oneOf of one schema and null) or a single
	// allOf around a reference is the inner schema.
	if inner, nullable, ok := t.unwrap(s); ok {
		c := t.node(inner, depth)
		oaMergeOuter(&c, n)
		c.Nullable = c.Nullable || nullable || n.Nullable
		t.facts(s, &c)
		return c
	}

	types := t.types(s, &n)
	t.facts(s, &n)
	if n.model != "" {
		n.Type = []oaTypePart{t.modelPart(n.model)}
	}

	switch {
	case oaHas(s, "allOf"):
		t.allOf(s, depth, &n)
	case oaHas(s, "oneOf") || oaHas(s, "anyOf"):
		t.alternatives(s, depth, &n)
	case slices.Contains(types, "array") || (len(types) == 0 && oaHas(s, "items")):
		t.array(s, depth, &n)
	case slices.Contains(types, "object") || (len(types) == 0 && (oaHas(s, "properties") || oaHas(s, "additionalProperties"))):
		t.object(s, depth, &n)
	}
	if len(n.Type) == 0 {
		switch {
		case len(types) > 0:
			n.Type = []oaTypePart{{Text: oaTypeText(types, oaStr(s, "format"))}}
		case len(n.Children) > 0 && n.Combinator == "":
			n.Type = []oaTypePart{{Text: "object"}}
		case n.Combinator != "":
			n.Type = []oaTypePart{{Text: strings.ToLower(n.Combinator)}}
		default:
			n.Type = []oaTypePart{{Text: "any"}}
		}
	}
	return n
}

// siblings takes the descriptive keywords of a schema (or of a $ref's
// siblings) that are not set yet.
func (t *oaTree) siblings(s oaVal, n *oaNode) {
	if n.Description == "" {
		n.Description = cmpOrString(oaStr(s, "description"), oaStr(s, "title"))
	}
	n.Deprecated = n.Deprecated || oaTrue(s, "deprecated")
	n.ReadOnly = n.ReadOnly || oaTrue(s, "readOnly")
	n.WriteOnly = n.WriteOnly || oaTrue(s, "writeOnly")
	n.Nullable = n.Nullable || oaTrue(s, "nullable")
}

// oaMergeOuter carries what the wrapper said onto the inner row.
func oaMergeOuter(c *oaNode, outer oaNode) {
	if outer.Description != "" {
		c.Description = outer.Description
	}
	c.Deprecated = c.Deprecated || outer.Deprecated
	c.ReadOnly = c.ReadOnly || outer.ReadOnly
	c.WriteOnly = c.WriteOnly || outer.WriteOnly
	if outer.model != "" && c.model == "" {
		c.model = outer.model
	}
}

func oaIsNullSchema(s oaVal) bool {
	return oaStr(s, "type") == "null" && len(s.Keys()) <= 2
}

// unwrap finds the one schema a wrapper stands for: anyOf/oneOf of one
// schema and null (nullable), or an allOf of one schema with no members of
// its own.
func (t *oaTree) unwrap(s oaVal) (oaVal, bool, bool) {
	if oaHas(s, "properties") || oaHas(s, "type") && oaStr(s, "type") != "" {
		return oaVal{}, false, false
	}
	for _, kw := range []string{"anyOf", "oneOf"} {
		if !oaHas(s, kw) {
			continue
		}
		var rest []oaVal
		nullable := false
		for _, v := range oaItems(oaGet(s, kw)) {
			if oaIsNullSchema(v) {
				nullable = true
			} else {
				rest = append(rest, v)
			}
		}
		if len(rest) == 1 && !oaHas(s, "allOf") {
			return rest[0], nullable, true
		}
		return oaVal{}, false, false
	}
	if parts := oaItems(oaGet(s, "allOf")); len(parts) == 1 {
		return parts[0], false, true
	}
	return oaVal{}, false, false
}

// types reads "type" (a string or, in 3.1, a list with "null").
func (t *oaTree) types(s oaVal, n *oaNode) []string {
	tv := oaGet(s, "type")
	var types []string
	switch tv.Kind() {
	case schemacodegen.KindString:
		types = []string{tv.String()}
	case schemacodegen.KindArray:
		types = oaStrings(tv)
	case schemacodegen.KindUndefined, schemacodegen.KindNull, schemacodegen.KindBool, schemacodegen.KindNumber, schemacodegen.KindObject:
	}
	out := types[:0:0]
	for _, ty := range types {
		if ty == "null" {
			n.Nullable = true
			continue
		}
		out = append(out, ty)
	}
	return out
}

// oaTypeText is "string (date-time)", "integer | string".
func oaTypeText(types []string, format string) string {
	s := strings.Join(types, " | ")
	if format != "" {
		s += " (" + format + ")"
	}
	return s
}

// facts collects the enum, default, example and constraints.
func (t *oaTree) facts(s oaVal, n *oaNode) {
	if e := oaGet(s, "enum"); e.Kind() == schemacodegen.KindArray && len(n.Enum) == 0 {
		for _, v := range oaItems(e) {
			n.Enum = append(n.Enum, oaText(v))
		}
	}
	add := func(label, value string) {
		if !slices.Contains(n.Facts, oaFact{label, value}) {
			n.Facts = append(n.Facts, oaFact{label, value})
		}
	}
	if v, ok := s.Lookup("const"); ok {
		add("Constant", oaJSON(v))
	}
	if v, ok := s.Lookup("default"); ok {
		add("Default", oaJSON(v))
	}
	if v, ok := s.Lookup("example"); ok {
		add("Example", oaJSON(v))
	} else if ex := oaItems(oaGet(s, "examples")); len(ex) > 0 {
		add("Example", oaJSON(ex[0]))
	}
	num := func(key string) (string, bool) {
		v, ok := s.Lookup(key)
		if !ok || v.Kind() != schemacodegen.KindNumber {
			return "", false
		}
		return oaJSON(v), true
	}
	if v, ok := num("minimum"); ok {
		op := "≥ "
		if oaTrue(s, "exclusiveMinimum") {
			op = "> "
		}
		add("Minimum", op+v)
	}
	if v, ok := num("exclusiveMinimum"); ok {
		add("Minimum", "> "+v)
	}
	if v, ok := num("maximum"); ok {
		op := "≤ "
		if oaTrue(s, "exclusiveMaximum") {
			op = "< "
		}
		add("Maximum", op+v)
	}
	if v, ok := num("exclusiveMaximum"); ok {
		add("Maximum", "< "+v)
	}
	if v, ok := num("multipleOf"); ok {
		add("Multiple of", v)
	}
	rangeFact := func(label, minKey, maxKey string) {
		lo, hasLo := num(minKey)
		hi, hasHi := num(maxKey)
		switch {
		case hasLo && hasHi && lo == hi:
			add(label, lo)
		case hasLo && hasHi:
			add(label, lo+"–"+hi)
		case hasLo:
			add(label, "≥ "+lo)
		case hasHi:
			add(label, "≤ "+hi)
		}
	}
	rangeFact("Length", "minLength", "maxLength")
	rangeFact("Items", "minItems", "maxItems")
	rangeFact("Properties", "minProperties", "maxProperties")
	if p := oaStr(s, "pattern"); p != "" {
		add("Pattern", p)
	}
	if oaTrue(s, "uniqueItems") {
		add("Items", "unique")
	}
	if d := oaGet(s, "discriminator"); oaIsObject(d) && oaStr(d, "propertyName") != "" {
		add("Discriminator", oaStr(d, "propertyName"))
	}
}

func (t *oaTree) object(s oaVal, depth int, n *oaNode) {
	required := map[string]bool{}
	for _, r := range oaStrings(oaGet(s, "required")) {
		required[r] = true
	}
	props := oaGet(s, "properties")
	for _, name := range props.Keys() {
		p := oaGet(props, name)
		if t.skip != "" && t.skipped(p) {
			continue
		}
		if t.budget <= 0 {
			n.Note = "Only part of this schema is shown; see Raw for all of it."
			break
		}
		c := t.node(p, depth+1)
		c.Name, c.Required = name, required[name]
		n.Children = append(n.Children, c)
	}
	if ap, ok := s.Lookup("additionalProperties"); ok && (ap.Kind() != schemacodegen.KindBool || oaJSON(ap) != "false") {
		val := oaNode{Type: []oaTypePart{{Text: "any"}}}
		if oaIsObject(ap) && len(ap.Keys()) > 0 {
			val = t.node(ap, depth+1)
		}
		if len(n.Children) == 0 && n.model == "" {
			n.Type = slices.Concat([]oaTypePart{{Text: "map<string, "}}, val.Type, []oaTypePart{{Text: ">"}})
		}
		if len(val.Children) > 0 || len(n.Children) > 0 {
			val.Label = "[additional properties]"
			n.Children = append(n.Children, val)
		}
	}
}

// skipped reports whether a property is left out of this tree (its
// readOnly or writeOnly, also behind a reference).
func (t *oaTree) skipped(p oaVal) bool {
	for range oaMaxDepth {
		if oaTrue(p, t.skip) {
			return true
		}
		ref := oaStr(p, "$ref")
		if ref == "" {
			return false
		}
		target, ok := oaLookup(t.root, ref)
		if !ok {
			return false
		}
		p = target
	}
	return false
}

func (t *oaTree) array(s oaVal, depth int, n *oaNode) {
	items, ok := s.Lookup("items")
	if !ok || !oaIsObject(items) {
		n.Type = []oaTypePart{{Text: "array"}}
		return
	}
	it := t.node(items, depth+1)
	n.Type = slices.Concat([]oaTypePart{{Text: "array<"}}, it.Type, []oaTypePart{{Text: ">"}})
	n.Children, n.Combinator = it.Children, it.Combinator
	if len(n.Enum) == 0 {
		n.Enum = it.Enum
	}
	for _, f := range it.Facts {
		n.Facts = append(n.Facts, oaFact{"Each item: " + strings.ToLower(f.Label), f.Value})
	}
	if n.Note == "" {
		n.Note = it.Note
	}
	if n.Description == "" && it.Description != "" && len(it.Children) > 0 {
		n.Description = it.Description
	}
}

// allOf merges the parts' members into one object, the parts named.
func (t *oaTree) allOf(s oaVal, depth int, n *oaNode) {
	var names []string
	for i, part := range oaItems(oaGet(s, "allOf")) {
		p := t.node(part, depth+1)
		if p.model != "" {
			names = append(names, p.model)
		} else {
			names = append(names, "part "+strconv.Itoa(i+1))
		}
		if p.Combinator != "" {
			p.Label = p.Combinator
			n.Children = append(n.Children, p)
			continue
		}
		n.Children = append(n.Children, p.Children...)
		n.Facts = append(n.Facts, p.Facts...)
		n.Enum = append(n.Enum, p.Enum...)
	}
	if oaHas(s, "properties") {
		t.object(s, depth, n)
	}
	n.Facts = append(n.Facts, oaFact{"All of", strings.Join(names, ", ")})
}

// alternatives lists oneOf / anyOf variants.
func (t *oaTree) alternatives(s oaVal, depth int, n *oaNode) {
	kw, label := "oneOf", "One of"
	if !oaHas(s, kw) {
		kw, label = "anyOf", "Any of"
	}
	n.Combinator = label
	for i, v := range oaItems(oaGet(s, kw)) {
		c := t.node(v, depth+1)
		c.Label = "Option " + strconv.Itoa(i+1)
		n.Children = append(n.Children, c)
	}
	if oaHas(s, "properties") {
		// Members shared by every alternative come first.
		var shared oaNode
		t.object(s, depth, &shared)
		n.Children = append(shared.Children, n.Children...)
	}
}

// leaf reports whether a row has nothing to expand.
func (n oaNode) leaf() bool { return len(n.Children) == 0 }

// ── examples ───────────────────────────────────────────────────────────

// oaExampler generates examples against one document. In a request the
// read-only properties are left out, in a response the write-only ones.
type oaExampler struct {
	root  oaVal
	skip  string
	memo  map[string]oaVal
	memoK map[string]bool
}

func newOAExampler(root oaVal, skip string) *oaExampler {
	return &oaExampler{root: root, skip: skip, memo: map[string]oaVal{}, memoK: map[string]bool{}}
}

// resolve is ExampleRich's reference resolver: the document's pointers,
// with the skipped properties taken out.
func (e *oaExampler) resolve(ref string) (oaVal, bool) {
	if v, ok := e.memo[ref]; ok {
		return v, e.memoK[ref]
	}
	v, ok := oaLookup(e.root, ref)
	if ok {
		v = e.strip(v)
	}
	e.memo[ref], e.memoK[ref] = v, ok
	return v, ok
}

// example is a schema's generated example.
func (e *oaExampler) example(schema oaVal) (oaVal, bool) {
	if !oaIsObject(schema) {
		return oaVal{}, false
	}
	v, err := schemacodegen.ExampleRich(e.strip(schema), schemacodegen.WithRefResolver(e.resolve))
	if err != nil {
		return oaVal{}, false
	}
	return v, true
}

// strip removes the properties marked with the skipped keyword. The value
// model is read-only, so a schema that has any is written out without them
// and read back.
func (e *oaExampler) strip(schema oaVal) oaVal {
	if e.skip == "" || !strings.Contains(oaJSON(schema), `"`+e.skip+`":true`) {
		return schema
	}
	var b strings.Builder
	e.write(&b, schema, false)
	v, err := schemacodegen.Parse(b.String())
	if err != nil {
		return schema
	}
	return v
}

// write writes v as JSON; inProps: v is a "properties" map.
func (e *oaExampler) write(b *strings.Builder, v oaVal, inProps bool) {
	switch v.Kind() {
	case schemacodegen.KindObject:
		b.WriteByte('{')
		first := true
		for _, k := range v.Keys() {
			child := oaGet(v, k)
			if inProps && oaTrue(child, e.skip) {
				continue
			}
			if !first {
				b.WriteByte(',')
			}
			first = false
			b.WriteString(oaQuote(k))
			b.WriteByte(':')
			e.write(b, child, !inProps && k == "properties")
		}
		b.WriteByte('}')
	case schemacodegen.KindArray:
		b.WriteByte('[')
		for i, el := range oaItems(v) {
			if i > 0 {
				b.WriteByte(',')
			}
			e.write(b, el, false)
		}
		b.WriteByte(']')
	case schemacodegen.KindUndefined, schemacodegen.KindNull, schemacodegen.KindBool, schemacodegen.KindNumber, schemacodegen.KindString:
		b.WriteString(oaJSON(v))
	}
}

// oaParamExample is an example value for a parameter: its example, the first
// of its examples, else one generated from its schema with the parameter's
// name as the hint (an "id" gets an id).
func oaParamExample(root oaVal, p oaVal) (oaVal, bool) {
	if v, ok := p.Lookup("example"); ok {
		return v, true
	}
	if v, ok := oaFirstExample(root, oaGet(p, "examples")); ok {
		return v, true
	}
	schema := oaGet(p, "schema")
	if !oaIsObject(schema) {
		return oaVal{}, false
	}
	name := oaStr(p, "name")
	wrapped, err := schemacodegen.Parse(`{"type":"object","properties":{` + oaQuote(name) + `:` + oaJSON(schema) + `}}`)
	if err != nil {
		return oaVal{}, false
	}
	v, ok := newOAExampler(root, "").example(wrapped)
	if !ok {
		return oaVal{}, false
	}
	return v.Lookup(name)
}

// oaFirstExample is the value of the first entry of an "examples" map
// (following a $ref to components/examples); an externalValue is not one.
func oaFirstExample(root, examples oaVal) (oaVal, bool) {
	keys := examples.Keys()
	if len(keys) == 0 {
		return oaVal{}, false
	}
	ex := oaShallowRef(root, oaGet(examples, keys[0]))
	v, ok := ex.Lookup("value")
	return v, ok
}

// oaShallowRef follows a reference chain to the object it names (parameters,
// request bodies, responses, examples, headers).
func oaShallowRef(root, v oaVal) oaVal {
	for range oaMaxDepth {
		ref := oaStr(v, "$ref")
		if ref == "" {
			return v
		}
		target, ok := oaLookup(root, ref)
		if !ok {
			return v
		}
		v = target
	}
	return v
}
