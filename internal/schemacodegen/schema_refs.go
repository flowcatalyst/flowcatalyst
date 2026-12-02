package schemacodegen

import (
	"net/url"
	"strconv"
	"strings"
)

// refFn resolves a $ref string to the schema it points at.
type refFn func(ref string) (Value, bool)

// resolveLocalRef resolves a same-document JSON-pointer reference
// ("#", "#/$defs/X", "#/definitions/X", "#/components/schemas/X") against
// root, unescaping percent-encoding and the ~0 / ~1 pointer escapes.
func resolveLocalRef(root Value, ref string) (Value, bool) {
	if !strings.HasPrefix(ref, "#") {
		return Value{}, false
	}
	p := ref[1:]
	if p == "" {
		return root, true
	}
	if p[0] != '/' {
		return Value{}, false // plain-name anchors are not supported
	}
	cur := root
	for seg := range strings.SplitSeq(p[1:], "/") {
		if u, err := url.PathUnescape(seg); err == nil {
			seg = u
		}
		seg = strings.ReplaceAll(strings.ReplaceAll(seg, "~1", "/"), "~0", "~")
		switch cur.kind {
		case KindObject:
			next, ok := cur.Lookup(seg)
			if !ok {
				return Value{}, false
			}
			cur = next
		case KindArray:
			i, err := strconv.Atoi(seg)
			if err != nil || i < 0 || i >= len(cur.arr) {
				return Value{}, false
			}
			cur = cur.arr[i]
		case KindUndefined, KindNull, KindBool, KindNumber, KindString:
			return Value{}, false
		}
	}
	return cur, true
}

// refOf returns the $ref string of a schema node, if any.
func refOf(s Value) (string, bool) {
	r, ok := s.Lookup("$ref")
	if ok && r.kind == KindString {
		return r.s, true
	}
	return "", false
}

// objectish reports whether a schema describes an object (explicit type or
// object keywords).
func objectish(s Value) bool {
	if s.kind != KindObject {
		return false
	}
	if t, ok := s.Lookup("type"); ok {
		if t.isString("object") {
			return true
		}
		if t.kind == KindArray {
			for _, e := range t.arr {
				if e.isString("object") {
					return true
				}
			}
		}
	}
	_, ok := s.Lookup("properties")
	return ok
}

// mergeAllOf folds a schema's allOf (and the schema's own object keywords)
// into one object schema {type, properties, required}: properties are merged
// in order (later keys appended, earlier positions kept, a repeated key takes
// the later definition), required is unioned. ok is false when no part is an
// object, in which case callers fall back to the first variant.
func mergeAllOf(schema Value, resolve refFn) (Value, bool) {
	props := newObject()
	var required []string
	seenReq := map[string]bool{}
	isObj := false
	active := map[string]bool{}

	var add func(s Value, depth int)
	add = func(s Value, depth int) {
		if s.kind != KindObject || depth > 8 {
			return
		}
		if ref, ok := refOf(s); ok {
			if active[ref] {
				return
			}
			active[ref] = true
			defer delete(active, ref)
			if t, ok := resolve(ref); ok {
				add(t, depth+1)
			}
		}
		if objectish(s) {
			isObj = true
		}
		if p, ok := s.Lookup("properties"); ok && p.kind == KindObject {
			for i, k := range p.obj.keys {
				props.set(k, p.obj.vals[i])
			}
		}
		if r, ok := s.Lookup("required"); ok && r.kind == KindArray {
			for _, e := range r.arr {
				if e.kind == KindString && !seenReq[e.s] {
					seenReq[e.s] = true
					required = append(required, e.s)
				}
			}
		}
		if a, ok := s.Lookup("allOf"); ok && a.kind == KindArray {
			for _, v := range a.arr {
				add(v, depth+1)
			}
		}
	}
	add(schema, 0)
	if !isObj {
		return Value{}, false
	}
	out := newObject()
	out.set("type", strValue("object"))
	out.set("properties", objValue(props))
	reqVals := make([]Value, len(required))
	for i, r := range required {
		reqVals[i] = strValue(r)
	}
	out.set("required", arrValue(reqVals))
	if d, ok := schema.Lookup("description"); ok {
		out.set("description", d)
	}
	return objValue(out), true
}

// nonNullType returns the first non-"null" entry of a type keyword (string or
// array) and whether the type list contained "null".
func nonNullType(t Value) (typ string, hasNull bool) {
	switch t.kind {
	case KindString:
		if t.s == "null" {
			return "", true
		}
		return t.s, false
	case KindArray:
		for _, e := range t.arr {
			if e.kind != KindString {
				continue
			}
			if e.s == "null" {
				hasNull = true
			} else if typ == "" {
				typ = e.s
			}
		}
	case KindUndefined, KindNull, KindBool, KindNumber, KindObject:
	}
	return typ, hasNull
}
