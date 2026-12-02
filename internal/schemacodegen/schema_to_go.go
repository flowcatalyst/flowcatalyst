package schemacodegen

import (
	"go/format"
	"strconv"
	"strings"
	"unicode"
)

// Go generates idiomatic Go source from a JSON Schema: an exported struct for
// the root object and a named type for every nested object, enums as named
// string types with consts, fields in document order. Nested objects become
// named types (ParentField), unlike the flatter other generators. The output
// is gofmt-formatted. It returns an error exactly where the other generators
// would throw (e.g. a null property schema).
func Go(schema Schema, eventCode string) (string, error) {
	return guard(func() string { return generateGoSource(schema, eventCode) })
}

type goGen struct {
	root     Value
	decls    []string
	names    map[string]bool
	refNames map[string]string
	usesTime bool
}

func generateGoSource(schema Value, eventCode string) string {
	pkg, name := eventCodeToGoNames(eventCode)
	g := &goGen{root: schema, names: map[string]bool{}, refNames: map[string]string{}}
	g.names[name] = true

	var body string
	if truthy(get(schema, "properties")) {
		body = g.structDecl(name, schema, "")
	} else {
		body = "type " + name + " " + g.mapType(schema, name) + "\n"
	}

	var sb strings.Builder
	sb.WriteString("package " + pkg + "\n\n")
	if g.usesTime {
		sb.WriteString("import \"time\"\n\n")
	}
	sb.WriteString("// " + name + " is the payload of the " + eventCode + " event.\n")
	sb.WriteString(body)
	for _, d := range g.decls {
		sb.WriteString("\n" + d)
	}
	src := sb.String()
	if out, err := format.Source([]byte(src)); err == nil {
		return string(out)
	}
	return src
}

// goFieldType is a resolved Go type plus whether it needs a pointer when
// optional/nullable.
type goFieldType struct {
	typ     string
	scalar  bool // pointer-able when optional: primitives, time.Time, enums, structs
	nilable bool // already nil-able (slice, map, any)
}

// structDecl renders `type Name struct {...}` for an object schema.
func (g *goGen) structDecl(name string, schema Value, doc string) string {
	required := requiredSet(schema)
	var sb strings.Builder
	if doc != "" {
		sb.WriteString(goComment("", doc))
	}
	sb.WriteString("type " + name + " struct {\n")
	used := map[string]bool{}
	for _, e := range entries(get(schema, "properties")) {
		ft, nullable := g.fieldType(e.val, name, e.key)
		typ := ft.typ
		isReq := required[e.key]
		if ft.scalar && (!isReq || nullable) {
			typ = "*" + typ
		}
		tag := e.key
		if !isReq {
			tag += ",omitempty"
		}
		field := goIdent(e.key)
		for base, i := field, 2; used[field]; i++ {
			field = base + strconv.Itoa(i)
		}
		used[field] = true
		if d := descriptionOf(e.val); d != "" {
			sb.WriteString(goComment("\t", d))
		}
		full := "json:" + strconv.Quote(tag)
		if strings.Contains(full, "`") {
			full = strconv.Quote(full)
		} else {
			full = "`" + full + "`"
		}
		sb.WriteString("\t" + field + " " + typ + " " + full + "\n")
	}
	sb.WriteString("}\n")
	return sb.String()
}

func descriptionOf(s Value) string {
	if s.kind != KindObject {
		return ""
	}
	if d, ok := s.Lookup("description"); ok && d.kind == KindString {
		return strings.TrimSpace(d.s)
	}
	return ""
}

func goComment(indent, text string) string {
	var sb strings.Builder
	for l := range strings.SplitSeq(strings.ReplaceAll(text, "\r", ""), "\n") {
		sb.WriteString(indent + "// " + strings.TrimRight(l, " \t") + "\n")
	}
	return sb.String()
}

// fieldType resolves a property schema. nullable reports a null-admitting
// schema (type array with "null", anyOf/oneOf with a null variant, or
// OpenAPI nullable: true).
func (g *goGen) fieldType(s Value, parent, prop string) (goFieldType, bool) {
	nullable := false
	if s.kind == KindObject {
		if n, ok := s.Lookup("nullable"); ok && n.kind == KindBool && n.b {
			nullable = true
		}
	}
	ft, n := g.resolve(s, parent, goIdent(prop), 0)
	return ft, nullable || n
}

func (g *goGen) resolve(s Value, parent, prop string, depth int) (goFieldType, bool) {
	anyT := goFieldType{typ: "any", nilable: true}
	if s.kind == KindNull {
		get(s, "type") // a null schema is a TypeError, as in the other generators
	}
	if s.kind != KindObject || depth > 20 {
		return anyT, false
	}
	typedName := parent + prop

	if ref, ok := refOf(s); ok {
		target, found := resolveLocalRef(g.root, ref)
		if !found {
			return anyT, false
		}
		if n, seen := g.refNames[ref]; seen {
			return goFieldType{typ: n, scalar: true}, false
		}
		segs := strings.Split(ref, "/")
		n := g.unique(goIdent(segs[len(segs)-1]))
		if objectish(target) {
			g.refNames[ref] = n
			g.addDecl(g.structDecl(n, target, descriptionOf(target)))
			return goFieldType{typ: n, scalar: true}, false
		}
		return g.resolve(target, parent, prop, depth+1)
	}

	if a, ok := s.Lookup("allOf"); ok && a.kind == KindArray && len(a.arr) > 0 {
		if merged, ok := mergeAllOf(s, func(r string) (Value, bool) { return resolveLocalRef(g.root, r) }); ok {
			return g.objectType(merged, typedName), false
		}
		return g.resolve(a.arr[0], parent, prop, depth+1)
	}

	if c, ok := s.Lookup("const"); ok {
		return goConstType(c), false
	}

	if e, ok := s.Lookup("enum"); ok && e.kind == KindArray && len(e.arr) > 0 {
		return g.enumType(e.arr, typedName, s), false
	}

	if _, hasProps := s.Lookup("properties"); !hasProps {
		for _, kw := range []string{"anyOf", "oneOf"} {
			if v, ok := s.Lookup(kw); ok && v.kind == KindArray {
				return g.unionType(flattenAnyOf(v.arr), parent, prop, depth)
			}
		}
	}

	typ, hasNull := "", false
	if t, ok := s.Lookup("type"); ok {
		var n int
		if t.kind == KindArray {
			for _, e := range t.arr {
				if e.kind == KindString && e.s != "null" {
					n++
				}
			}
		}
		typ, hasNull = nonNullType(t)
		if n > 1 {
			return anyT, hasNull
		}
	} else if objectish(s) {
		typ = "object"
	}
	switch typ {
	case "string":
		return g.stringType(s), hasNull
	case "integer":
		if f, ok := s.Lookup("format"); ok && f.isString("int32") {
			return goFieldType{typ: "int32", scalar: true}, hasNull
		}
		return goFieldType{typ: "int64", scalar: true}, hasNull
	case "number":
		return goFieldType{typ: "float64", scalar: true}, hasNull
	case "boolean":
		return goFieldType{typ: "bool", scalar: true}, hasNull
	case "array":
		it, ok := s.Lookup("items")
		if !ok || it.kind != KindObject {
			return goFieldType{typ: "[]any", nilable: true}, hasNull
		}
		inner, innerNull := g.resolve(it, typedName, "Item", depth+1)
		t := inner.typ
		if inner.scalar && innerNull {
			t = "*" + t
		}
		return goFieldType{typ: "[]" + t, nilable: true}, hasNull
	case "object":
		return g.objectType(s, typedName), hasNull
	case "null":
		return anyT, true
	}
	return anyT, hasNull
}

func (g *goGen) stringType(s Value) goFieldType {
	if f, ok := s.Lookup("format"); ok && f.kind == KindString {
		switch f.s {
		case "date-time":
			g.usesTime = true
			return goFieldType{typ: "time.Time", scalar: true}
		case "byte":
			return goFieldType{typ: "[]byte", nilable: true}
		}
	}
	return goFieldType{typ: "string", scalar: true}
}

func goConstType(c Value) goFieldType {
	switch c.kind {
	case KindString:
		return goFieldType{typ: "string", scalar: true}
	case KindBool:
		return goFieldType{typ: "bool", scalar: true}
	case KindNumber:
		if c.n == float64(int64(c.n)) {
			return goFieldType{typ: "int64", scalar: true}
		}
		return goFieldType{typ: "float64", scalar: true}
	case KindUndefined, KindNull, KindArray, KindObject:
	}
	return goFieldType{typ: "any", nilable: true}
}

// enumType renders a named string type with consts for an all-string enum;
// other enums fall back to the primitive type.
func (g *goGen) enumType(vals []Value, name string, s Value) goFieldType {
	var strs []string
	for _, v := range vals {
		switch v.kind {
		case KindString:
			strs = append(strs, v.s)
		case KindNull:
		case KindUndefined, KindBool, KindNumber, KindArray, KindObject:
			return goConstType(v)
		}
	}
	if len(strs) == 0 {
		return goFieldType{typ: "any", nilable: true}
	}
	return goFieldType{typ: g.stringEnum(name, strs, descriptionOf(s)), scalar: true}
}

func (g *goGen) stringEnum(name string, vals []string, doc string) string {
	name = g.unique(name)
	var sb strings.Builder
	if doc != "" {
		sb.WriteString(goComment("", doc))
	} else {
		sb.WriteString("// " + name + " enumerates the allowed values.\n")
	}
	sb.WriteString("type " + name + " string\n\nconst (\n")
	used := map[string]bool{}
	for _, v := range vals {
		c := name + goIdent(v)
		if goIdent(v) == "X" {
			c = name + "Value"
		}
		for base, i := c, 2; used[c]; i++ {
			c = base + strconv.Itoa(i)
		}
		used[c] = true
		sb.WriteString("\t" + c + " " + name + " = " + strconv.Quote(v) + "\n")
	}
	sb.WriteString(")\n")
	g.decls = append(g.decls, sb.String())
	return name
}

func (g *goGen) unionType(variants []Value, parent, prop string, depth int) (goFieldType, bool) {
	var nonNull []Value
	hasNull := false
	for _, v := range variants {
		if t, ok := v.Lookup("type"); ok && t.isString("null") {
			hasNull = true
			continue
		}
		nonNull = append(nonNull, v)
	}
	allConst := len(nonNull) > 0
	var consts []string
	for _, v := range nonNull {
		c, ok := v.Lookup("const")
		if !ok || c.kind != KindString {
			allConst = false
			break
		}
		consts = append(consts, c.s)
	}
	if allConst {
		return goFieldType{typ: g.stringEnum(parent+prop, consts, ""), scalar: true}, hasNull
	}
	if len(nonNull) == 1 {
		ft, n := g.resolve(nonNull[0], parent, prop, depth+1)
		return ft, n || hasNull
	}
	return goFieldType{typ: "any", nilable: true}, hasNull
}

// objectType returns a named struct for objects with properties and a map
// type otherwise.
func (g *goGen) objectType(s Value, name string) goFieldType {
	if truthy(get(s, "properties")) {
		n := g.unique(name)
		g.addDecl(g.structDecl(n, s, descriptionOf(s)))
		return goFieldType{typ: n, scalar: true}
	}
	return goFieldType{typ: g.mapType(s, name), nilable: true}
}

func (g *goGen) mapType(s Value, name string) string {
	value := "any"
	if a, ok := s.Lookup("additionalProperties"); ok && a.kind == KindObject {
		ft, n := g.resolve(a, name, "Value", 1)
		value = ft.typ
		if ft.scalar && n {
			value = "*" + value
		}
	} else if pp, ok := s.Lookup("patternProperties"); ok && pp.kind == KindObject && len(pp.obj.vals) > 0 {
		ft, _ := g.resolve(pp.obj.vals[0], name, "Value", 1)
		value = ft.typ
	}
	return "map[string]" + value
}

// addDecl appends a rendered declaration (structs referencing themselves are
// registered by name before their fields are resolved, so order is by
// completion; nested types therefore precede the parent only when finished
// first, which gofmt does not care about).
func (g *goGen) addDecl(decl string) { g.decls = append(g.decls, decl) }

func (g *goGen) unique(name string) string {
	base := name
	for i := 2; g.names[name]; i++ {
		name = base + strconv.Itoa(i)
	}
	g.names[name] = true
	return name
}

var goInitialisms = map[string]string{
	"id": "ID", "url": "URL", "uri": "URL", "api": "API", "http": "HTTP", "https": "HTTPS",
	"json": "JSON", "uuid": "UUID", "ip": "IP", "html": "HTML", "xml": "XML", "sql": "SQL",
	"tsid": "TSID", "ui": "UI",
}

// goIdent turns a JSON property name into an exported Go identifier.
func goIdent(s string) string {
	var sb strings.Builder
	for _, w := range words(s) {
		if ini, ok := goInitialisms[w]; ok {
			sb.WriteString(ini)
			continue
		}
		r := []rune(w)
		r[0] = unicode.ToUpper(r[0])
		sb.WriteString(string(r))
	}
	out := sb.String()
	if out == "" {
		return "X"
	}
	if r := []rune(out)[0]; unicode.IsDigit(r) {
		return "N" + out
	}
	return out
}

// eventCodeToGoNames derives the package name (the aggregate segment,
// lower-cased to a valid identifier) and the root type name (as the
// TypeScript and Python generators name theirs).
func eventCodeToGoNames(eventCode string) (pkg, name string) {
	segs := strings.Split(eventCode, ":")
	pkg = "events"
	if len(segs) > 2 {
		var sb strings.Builder
		for _, r := range strings.ToLower(segs[2]) {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				sb.WriteRune(r)
			}
		}
		if p := sb.String(); p != "" && !unicode.IsDigit([]rune(p)[0]) {
			pkg = p
		}
	}
	var sb strings.Builder
	for _, r := range eventCodeToInterfaceName(eventCode) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			sb.WriteRune(r)
		}
	}
	name = sb.String()
	if r := []rune(name)[0]; !unicode.IsUpper(r) {
		name = "X" + name
	}
	return pkg, name
}
