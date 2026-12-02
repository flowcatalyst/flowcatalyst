package pages

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/schemacodegen"
)

// Request samples for an operation of the API docs: cURL, TypeScript
// (fetch), PHP (Laravel's Http facade), Go (net/http) and Java
// (java.net.http), built on the server from the operation's method and
// path, example parameter values, its authentication and its example body.
//
// Every value from the document reaches the code through the target
// language's own quoting: shell single quotes, JSON string literals (valid
// TypeScript, Go and Java strings), PHP single-quoted strings, a Go raw
// string or a Java text block for a JSON body. developer_samples_test.go
// parses the Go sample and reads the cURL body back.

type oaSampleBodyKind int

const (
	oaSampleNoBody oaSampleBodyKind = iota
	oaSampleJSON
	oaSampleForm
	oaSampleMultipart
	oaSampleText
	oaSampleBinary
)

type oaSampleHeader struct {
	Name, Value string
}

type oaSampleField struct {
	Name, Value string
	// File: the part is a file upload.
	File bool
}

// oaSampleInput is one request, ready to be written in any language.
type oaSampleInput struct {
	// Method is upper case.
	Method string
	// URL is absolute: path parameters substituted, query included.
	URL string
	// Bearer is the token placeholder when the request authenticates with
	// a bearer token.
	Bearer string
	// Headers are the other headers (a non-bearer credential, header
	// parameters), without Accept and Content-Type.
	Headers []oaSampleHeader
	Accept  string
	// AuthNote is a comment put above the request.
	AuthNote    string
	ContentType string
	Kind        oaSampleBodyKind
	// JSON is the body of a oaSampleJSON request.
	JSON oaVal
	// Text is the body of a oaSampleText request.
	Text string
	// Fields are the parts of a form or multipart body.
	Fields []oaSampleField
	// File is the file a oaSampleBinary body reads.
	File string
}

// oaSample is one language's sample: the code and its highlighted HTML.
type oaSample struct {
	Lang, Label, ID string
	Code, HTML      string
}

var oaSampleLangs = []struct{ Lang, Label string }{
	{"curl", "cURL"}, {"typescript", "TypeScript"}, {"php", "PHP"}, {"go", "Go"}, {"java", "Java"},
}

func oaBuildSamples(in oaSampleInput, idPrefix string) []oaSample {
	out := make([]oaSample, 0, len(oaSampleLangs))
	for _, l := range oaSampleLangs {
		s := oaSample{Lang: l.Lang, Label: l.Label, ID: idPrefix + "-" + l.Lang}
		switch l.Lang {
		case "curl":
			s.Code = oaSampleCurl(in)
			s.HTML = oaHighlightShell(s.Code)
		case "typescript":
			s.Code = oaSampleTypeScript(in)
			s.HTML = schemacodegen.HighlightTypeScript(s.Code)
		case "php":
			s.Code = oaSamplePHP(in)
			s.HTML = schemacodegen.HighlightPHP(s.Code)
		case "go":
			s.Code = oaSampleGo(in)
			s.HTML = schemacodegen.HighlightGo(s.Code)
		case "java":
			s.Code = oaSampleJava(in)
			s.HTML = schemacodegen.HighlightJava(s.Code)
		}
		out = append(out, s)
	}
	return out
}

// ── from the operation ─────────────────────────────────────────────────

// oaSampleBody is the request body the samples send.
type oaSampleBody struct {
	MediaType string
	Kind      oaSampleBodyKind
	Value     oaVal
	HasValue  bool
	// Files are the properties of a multipart schema that are files.
	Files map[string]bool
}

// sampleBody picks the body the samples send: a JSON media type if there
// is one, else the first; its example with the read-only properties left
// out.
func (d *oaDoc) sampleBody(content oaVal) *oaSampleBody {
	keys := content.Keys()
	if len(keys) == 0 {
		return nil
	}
	mt := keys[0]
	for _, k := range keys {
		if oaIsJSONMedia(k) {
			mt = k
			break
		}
	}
	m := oaShallowRef(d.root, oaGet(content, mt))
	schema := oaGet(m, "schema")
	b := &oaSampleBody{MediaType: mt, Kind: oaBodyKind(mt)}
	b.Value, _, b.HasValue = d.example(m, schema, newOAExampler(d.root, "readOnly"))
	if b.Kind == oaSampleMultipart {
		b.Files = map[string]bool{}
		props := oaGet(oaShallowRef(d.root, schema), "properties")
		for _, name := range props.Keys() {
			p := oaShallowRef(d.root, oaGet(props, name))
			if f := oaStr(p, "format"); f == "binary" || f == "base64" || oaStr(p, "contentMediaType") != "" {
				b.Files[name] = true
			}
		}
	}
	return b
}

func oaBodyKind(mt string) oaSampleBodyKind {
	base := strings.ToLower(strings.TrimSpace(strings.SplitN(mt, ";", 2)[0]))
	switch {
	case oaIsJSONMedia(base):
		return oaSampleJSON
	case base == "application/x-www-form-urlencoded":
		return oaSampleForm
	case strings.HasPrefix(base, "multipart/"):
		return oaSampleMultipart
	case strings.HasPrefix(base, "text/"), base == "application/xml", strings.HasSuffix(base, "+xml"), base == "application/yaml", base == "application/x-yaml":
		return oaSampleText
	}
	return oaSampleBinary
}

// oaSampleFile is the file name a binary body reads.
func oaSampleFile(mt string) string {
	switch strings.ToLower(strings.TrimSpace(strings.SplitN(mt, ";", 2)[0])) {
	case "image/png":
		return "image.png"
	case "image/jpeg":
		return "image.jpg"
	case "image/webp":
		return "image.webp"
	case "application/wasm":
		return "module.wasm"
	case "application/pdf":
		return "document.pdf"
	case "application/zip":
		return "archive.zip"
	}
	return "payload.bin"
}

// The placeholders the samples carry for credentials.
const (
	oaSampleToken  = "<token>"
	oaSampleAPIKey = "<api-key>"
)

// request builds the request the samples show: the base URL and path
// with example path parameters, the required query parameters, the
// credential the operation asks for (a bearer token when the document
// declares none, with a note), the required header parameters, and the
// example body.
func (v oaOpView) request(d *oaDoc, base string) oaSampleInput {
	in := oaSampleInput{Method: strings.ToUpper(v.method), Accept: v.accept}
	path := v.path
	var query []string
	addQuery := func(name, value string) {
		query = append(query, url.QueryEscape(name)+"="+url.QueryEscape(value))
	}
	for _, p := range v.params {
		name := oaStr(p, "name")
		ex, ok := oaParamExample(d.root, p)
		value := name
		if ok {
			value = oaText(ex)
		}
		switch oaStr(p, "in") {
		case "path":
			path = strings.ReplaceAll(path, "{"+name+"}", url.PathEscape(value))
		case "query":
			if oaTrue(p, "required") {
				addQuery(name, value)
			}
		case "header":
			if oaTrue(p, "required") && !strings.EqualFold(name, "Accept") && !strings.EqualFold(name, "Content-Type") && !strings.EqualFold(name, "Authorization") {
				in.Headers = append(in.Headers, oaSampleHeader{name, value})
			}
		}
	}

	// Authentication.
	s := v.authScheme
	switch {
	case v.explicitNoAuth:
	case !oaIsObject(s) && !v.documentDeclaresAuth:
		in.Bearer = oaSampleToken
		in.AuthNote = "The document declares no security scheme; the platform's API takes a bearer token."
	case !oaIsObject(s):
	case oaStr(s, "type") == "http" && strings.EqualFold(oaStr(s, "scheme"), "basic"):
		in.Headers = append([]oaSampleHeader{{"Authorization", "Basic <base64 of user:password>"}}, in.Headers...)
	case oaStr(s, "type") == "apiKey":
		switch oaStr(s, "in") {
		case "query":
			addQuery(oaStr(s, "name"), oaSampleAPIKey)
		case "cookie":
			in.Headers = append([]oaSampleHeader{{"Cookie", oaStr(s, "name") + "=" + oaSampleAPIKey}}, in.Headers...)
		default:
			in.Headers = append([]oaSampleHeader{{oaStr(s, "name"), oaSampleAPIKey}}, in.Headers...)
		}
	default:
		// HTTP bearer, OAuth 2.0, OpenID Connect.
		in.Bearer = oaSampleToken
	}

	in.URL = strings.TrimRight(base, "/") + path
	if len(query) > 0 {
		in.URL += "?" + strings.Join(query, "&")
	}

	if b := v.sampleBody; b != nil {
		in.ContentType, in.Kind = b.MediaType, b.Kind
		switch b.Kind {
		case oaSampleJSON:
			in.JSON = b.Value
			if !b.HasValue {
				in.JSON, _ = schemacodegen.Parse("{}")
			}
		case oaSampleText:
			if b.HasValue {
				in.Text = oaText(b.Value)
			}
		case oaSampleForm, oaSampleMultipart:
			for _, k := range b.Value.Keys() {
				in.Fields = append(in.Fields, oaSampleField{Name: k, Value: oaText(oaGet(b.Value, k)), File: b.Files[k]})
			}
			if b.Kind == oaSampleForm {
				var parts []string
				for _, f := range in.Fields {
					parts = append(parts, url.QueryEscape(f.Name)+"="+url.QueryEscape(f.Value))
				}
				in.Text = strings.Join(parts, "&")
			}
		case oaSampleBinary:
			in.File = oaSampleFile(b.MediaType)
		case oaSampleNoBody:
		}
	}
	return in
}

// allHeaders is every header in the order the samples write them.
func (in oaSampleInput) allHeaders(withContentType bool) []oaSampleHeader {
	var hs []oaSampleHeader
	if in.Bearer != "" {
		hs = append(hs, oaSampleHeader{"Authorization", "Bearer " + in.Bearer})
	}
	hs = append(hs, in.Headers...)
	if in.Accept != "" {
		hs = append(hs, oaSampleHeader{"Accept", in.Accept})
	}
	if withContentType && in.ContentType != "" {
		hs = append(hs, oaSampleHeader{"Content-Type", in.ContentType})
	}
	return hs
}

// jsonBody is the JSON body, two-space indented.
func (in oaSampleInput) jsonBody() string { return schemacodegen.Stringify(in.JSON, "  ") }

func oaIndentLines(s, prefix string) string {
	return strings.ReplaceAll(s, "\n", "\n"+prefix)
}

// ── cURL ───────────────────────────────────────────────────────────────

// oaShellQuote is s in POSIX shell single quotes.
func oaShellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func oaSampleCurl(in oaSampleInput) string {
	var b strings.Builder
	if in.AuthNote != "" {
		b.WriteString("# " + in.AuthNote + "\n")
	}
	b.WriteString("curl")
	switch in.Method {
	case "GET":
	case "HEAD":
		b.WriteString(" --head")
	default:
		b.WriteString(" -X " + in.Method)
	}
	b.WriteString(" " + oaShellQuote(in.URL))
	line := func(s string) { b.WriteString(" \\\n  " + s) }
	for _, h := range in.allHeaders(in.Kind != oaSampleMultipart) {
		line("-H " + oaShellQuote(h.Name+": "+h.Value))
	}
	switch in.Kind {
	case oaSampleJSON:
		line("--data-raw " + oaShellQuote(in.jsonBody()))
	case oaSampleForm, oaSampleText:
		line("--data-raw " + oaShellQuote(in.Text))
	case oaSampleMultipart:
		for _, f := range in.Fields {
			if f.File {
				line("-F " + oaShellQuote(f.Name+"=@"+f.Name+".bin"))
			} else {
				line("--form-string " + oaShellQuote(f.Name+"="+f.Value))
			}
		}
	case oaSampleBinary:
		line("--data-binary " + oaShellQuote("@"+in.File))
	case oaSampleNoBody:
	}
	b.WriteString("\n")
	return b.String()
}

var oaShellTokens = regexp.MustCompile(`(?m)(^#[^\n]*)|('[^']*')|(\\')|((?:^|\s)-{1,2}[A-Za-z][-A-Za-z]*)|(^curl\b)`)

// oaHighlightShell highlights a cURL sample: comments, quoted strings,
// options and the command. The result is escaped text plus hl-* spans.
func oaHighlightShell(code string) string {
	var b strings.Builder
	last := 0
	for _, m := range oaShellTokens.FindAllStringSubmatchIndex(code, -1) {
		b.WriteString(oaHtmlText(code[last:m[0]]))
		text := code[m[0]:m[1]]
		switch {
		case m[2] >= 0:
			b.WriteString(`<span class="hl-comment">` + oaHtmlText(text) + `</span>`)
		case m[4] >= 0, m[6] >= 0:
			b.WriteString(`<span class="hl-str">` + oaHtmlText(text) + `</span>`)
		case m[8] >= 0:
			trimmed := strings.TrimLeft(text, " \t\n")
			b.WriteString(oaHtmlText(text[:len(text)-len(trimmed)]) + `<span class="hl-kw">` + oaHtmlText(trimmed) + `</span>`)
		default:
			b.WriteString(`<span class="hl-type">` + oaHtmlText(text) + `</span>`)
		}
		last = m[1]
	}
	b.WriteString(oaHtmlText(code[last:]))
	return b.String()
}

// ── TypeScript (fetch) ─────────────────────────────────────────────────

func oaSampleTypeScript(in oaSampleInput) string {
	var b strings.Builder
	if in.Kind == oaSampleBinary {
		b.WriteString("import { readFile } from \"node:fs/promises\";\n\n")
	}
	if in.AuthNote != "" {
		b.WriteString("// " + in.AuthNote + "\n")
	}
	if in.Kind == oaSampleMultipart {
		b.WriteString("const form = new FormData();\n")
		for _, f := range in.Fields {
			if f.File {
				b.WriteString("form.append(" + oaQuote(f.Name) + ", new Blob([await readFileBytes()]), " + oaQuote(f.Name+".bin") + ");\n")
			} else {
				b.WriteString("form.append(" + oaQuote(f.Name) + ", " + oaQuote(f.Value) + ");\n")
			}
		}
		b.WriteString("\n")
	}
	b.WriteString("const response = await fetch(" + oaQuote(in.URL) + ", {\n")
	b.WriteString("  method: " + oaQuote(in.Method) + ",\n")
	if hs := in.allHeaders(in.Kind != oaSampleMultipart); len(hs) > 0 {
		b.WriteString("  headers: {\n")
		for _, h := range hs {
			b.WriteString("    " + oaQuote(h.Name) + ": " + oaQuote(h.Value) + ",\n")
		}
		b.WriteString("  },\n")
	}
	switch in.Kind {
	case oaSampleJSON:
		b.WriteString("  body: JSON.stringify(" + oaIndentLines(in.jsonBody(), "  ") + "),\n")
	case oaSampleForm, oaSampleText:
		b.WriteString("  body: " + oaQuote(in.Text) + ",\n")
	case oaSampleMultipart:
		b.WriteString("  body: form,\n")
	case oaSampleBinary:
		b.WriteString("  body: await readFile(" + oaQuote(in.File) + "),\n")
	case oaSampleNoBody:
	}
	b.WriteString("});\n")
	b.WriteString("if (!response.ok) {\n  throw new Error(\"HTTP \" + response.status);\n}\n")
	if oaIsJSONMedia(in.Accept) {
		b.WriteString("const data = await response.json();\n")
	} else {
		b.WriteString("const data = await response.text();\n")
	}
	b.WriteString("console.log(data);\n")
	return b.String()
}

// ── PHP (Laravel) ──────────────────────────────────────────────────────

// oaPHPQuote is s as a PHP single-quoted string.
func oaPHPQuote(s string) string {
	return "'" + strings.ReplaceAll(strings.ReplaceAll(s, `\`, `\\`), "'", `\'`) + "'"
}

// oaPHPIntKey: PHP turns such a string key into an integer key, so an
// object with one is written as (object) [...] to stay a JSON object.
var oaPHPIntKey = regexp.MustCompile(`^(0|-?[1-9][0-9]*)$`)

// oaPHPValue writes a JSON value as a PHP literal that json_encode turns back
// into the same JSON: objects as arrays with string keys ((object) [...]
// when empty or when a key would become an integer), arrays as lists.
func oaPHPValue(b *strings.Builder, v oaVal, indent string) {
	switch v.Kind() {
	case schemacodegen.KindObject:
		keys := v.Keys()
		cast := len(keys) == 0
		for _, k := range keys {
			if oaPHPIntKey.MatchString(k) {
				cast = true
			}
		}
		if cast {
			b.WriteString("(object) ")
		}
		if len(keys) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for _, k := range keys {
			b.WriteString(indent + "    " + oaPHPQuote(k) + " => ")
			oaPHPValue(b, oaGet(v, k), indent+"    ")
			b.WriteString(",\n")
		}
		b.WriteString(indent + "]")
	case schemacodegen.KindArray:
		items := oaItems(v)
		if len(items) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteString("[\n")
		for _, e := range items {
			b.WriteString(indent + "    ")
			oaPHPValue(b, e, indent+"    ")
			b.WriteString(",\n")
		}
		b.WriteString(indent + "]")
	case schemacodegen.KindString:
		b.WriteString(oaPHPQuote(v.String()))
	case schemacodegen.KindUndefined, schemacodegen.KindNull, schemacodegen.KindBool, schemacodegen.KindNumber:
		// numbers, booleans, null: JSON's spelling is PHP's.
		b.WriteString(oaJSON(v))
	}
}

func oaSamplePHP(in oaSampleInput) string {
	var b strings.Builder
	b.WriteString("<?php\n\nuse Illuminate\\Support\\Facades\\Http;\n\n")
	if in.AuthNote != "" {
		b.WriteString("// " + in.AuthNote + "\n")
	}
	var chain []string
	if in.Bearer != "" {
		chain = append(chain, "withToken("+oaPHPQuote(in.Bearer)+")")
	}
	if len(in.Headers) > 0 {
		var h strings.Builder
		h.WriteString("withHeaders([\n")
		for _, x := range in.Headers {
			h.WriteString("        " + oaPHPQuote(x.Name) + " => " + oaPHPQuote(x.Value) + ",\n")
		}
		h.WriteString("    ])")
		chain = append(chain, h.String())
	}
	switch {
	case in.Accept == "":
	case oaIsJSONMedia(in.Accept):
		chain = append(chain, "acceptJson()")
	default:
		chain = append(chain, "accept("+oaPHPQuote(in.Accept)+")")
	}
	method := strings.ToLower(in.Method)
	dataMethod := method == "post" || method == "put" || method == "patch" || method == "delete"
	var call string
	switch in.Kind {
	case oaSampleJSON:
		var data strings.Builder
		oaPHPValue(&data, in.JSON, "    ")
		switch {
		case in.JSON.Kind() != schemacodegen.KindObject && in.JSON.Kind() != schemacodegen.KindArray:
			chain = append(chain, "withBody("+oaPHPQuote(oaJSON(in.JSON))+", "+oaPHPQuote(in.ContentType)+")")
			call = oaPHPSend(method, in.URL, "")
		case dataMethod:
			if !strings.EqualFold(in.ContentType, "application/json") {
				chain = append(chain, "contentType("+oaPHPQuote(in.ContentType)+")")
			}
			call = method + "(" + oaPHPQuote(in.URL) + ", " + data.String() + ")"
		default:
			call = "send(" + oaPHPQuote(in.Method) + ", " + oaPHPQuote(in.URL) + ", ['json' => " + data.String() + "])"
		}
	case oaSampleForm:
		chain = append(chain, "asForm()")
		var data strings.Builder
		data.WriteString("[\n")
		for _, f := range in.Fields {
			data.WriteString("        " + oaPHPQuote(f.Name) + " => " + oaPHPQuote(f.Value) + ",\n")
		}
		data.WriteString("    ]")
		call = oaPHPSendData(method, in.Method, in.URL, data.String(), dataMethod)
	case oaSampleMultipart:
		chain = append(chain, "asMultipart()")
		var data strings.Builder
		data.WriteString("[\n")
		for _, f := range in.Fields {
			if f.File {
				chain = append(chain, "attach("+oaPHPQuote(f.Name)+", file_get_contents("+oaPHPQuote(f.Name+".bin")+"), "+oaPHPQuote(f.Name+".bin")+")")
				continue
			}
			data.WriteString("        " + oaPHPQuote(f.Name) + " => " + oaPHPQuote(f.Value) + ",\n")
		}
		data.WriteString("    ]")
		call = oaPHPSendData(method, in.Method, in.URL, data.String(), dataMethod)
	case oaSampleText:
		chain = append(chain, "withBody("+oaPHPQuote(in.Text)+", "+oaPHPQuote(in.ContentType)+")")
		call = oaPHPSend(method, in.URL, in.Method)
	case oaSampleBinary:
		chain = append(chain, "withBody(file_get_contents("+oaPHPQuote(in.File)+"), "+oaPHPQuote(in.ContentType)+")")
		call = oaPHPSend(method, in.URL, in.Method)
	case oaSampleNoBody:
		call = oaPHPSend(method, in.URL, in.Method)
	}
	chain = append(chain, call)
	b.WriteString("$response = Http::" + chain[0])
	for _, c := range chain[1:] {
		b.WriteString("\n    ->" + c)
	}
	b.WriteString(";\n\n")
	if oaIsJSONMedia(in.Accept) {
		b.WriteString("$data = $response->throw()->json();\n")
	} else {
		b.WriteString("$data = $response->throw()->body();\n")
	}
	return b.String()
}

// oaPHPSend is the request call without data: the method's own call where
// Laravel has one, else send().
func oaPHPSend(method, u, upper string) string {
	switch method {
	case "get", "head", "post", "put", "patch", "delete":
		return method + "(" + oaPHPQuote(u) + ")"
	}
	if upper == "" {
		upper = strings.ToUpper(method)
	}
	return "send(" + oaPHPQuote(upper) + ", " + oaPHPQuote(u) + ")"
}

func oaPHPSendData(method, upper, u, data string, dataMethod bool) string {
	if dataMethod {
		return method + "(" + oaPHPQuote(u) + ", " + data + ")"
	}
	return "send(" + oaPHPQuote(upper) + ", " + oaPHPQuote(u) + ", ['form_params' => " + data + "])"
}

// ── Go (net/http) ──────────────────────────────────────────────────────

var oaGoMethods = map[string]string{
	"GET": "http.MethodGet", "HEAD": "http.MethodHead", "POST": "http.MethodPost", "PUT": "http.MethodPut",
	"PATCH": "http.MethodPatch", "DELETE": "http.MethodDelete", "OPTIONS": "http.MethodOptions", "TRACE": "http.MethodTrace",
}

// oaGoString is s as a Go literal: a raw string when it can be one (the JSON
// body keeps its lines), else a quoted string.
func oaGoString(s string) string {
	if !strings.ContainsAny(s, "`\r") && !strings.ContainsRune(s, 0xFEFF) {
		return "`" + s + "`"
	}
	return strconv.Quote(s)
}

func oaSampleGo(in oaSampleInput) string {
	imports := []string{"fmt", "io", "net/http"}
	var body strings.Builder
	reader := "nil"
	contentType := oaQuote(in.ContentType)
	switch in.Kind {
	case oaSampleJSON:
		imports = append(imports, "strings")
		body.WriteString("\tbody := strings.NewReader(" + oaGoString(in.jsonBody()) + ")\n")
		reader = "body"
	case oaSampleForm, oaSampleText:
		imports = append(imports, "strings")
		body.WriteString("\tbody := strings.NewReader(" + oaGoString(in.Text) + ")\n")
		reader = "body"
	case oaSampleMultipart:
		imports = append(imports, "bytes", "mime/multipart")
		hasFile := false
		body.WriteString("\tvar body bytes.Buffer\n\tform := multipart.NewWriter(&body)\n")
		for _, f := range in.Fields {
			if f.File {
				hasFile = true
				body.WriteString("\tpart, err := form.CreateFormFile(" + oaQuote(f.Name) + ", " + oaQuote(f.Name+".bin") + ")\n")
				body.WriteString("\tif err != nil {\n\t\tpanic(err)\n\t}\n")
				body.WriteString("\tcontent, err := os.ReadFile(" + oaQuote(f.Name+".bin") + ")\n")
				body.WriteString("\tif err != nil {\n\t\tpanic(err)\n\t}\n")
				body.WriteString("\tif _, err := part.Write(content); err != nil {\n\t\tpanic(err)\n\t}\n")
				break
			}
		}
		for _, f := range in.Fields {
			if !f.File {
				body.WriteString("\tif err := form.WriteField(" + oaQuote(f.Name) + ", " + oaQuote(f.Value) + "); err != nil {\n\t\tpanic(err)\n\t}\n")
			}
		}
		body.WriteString("\tif err := form.Close(); err != nil {\n\t\tpanic(err)\n\t}\n")
		if hasFile {
			imports = append(imports, "os")
		}
		reader = "&body"
		contentType = "form.FormDataContentType()"
	case oaSampleBinary:
		imports = append(imports, "os")
		body.WriteString("\tbody, err := os.Open(" + oaQuote(in.File) + ")\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\tdefer body.Close()\n")
		reader = "body"
	case oaSampleNoBody:
	}
	oaSortImports(imports)

	var b strings.Builder
	b.WriteString("package main\n\nimport (\n")
	for _, imp := range imports {
		b.WriteString("\t" + oaQuote(imp) + "\n")
	}
	b.WriteString(")\n\nfunc main() {\n")
	if in.AuthNote != "" {
		b.WriteString("\t// " + in.AuthNote + "\n")
	}
	b.WriteString(body.String())
	method := oaGoMethods[in.Method]
	if method == "" {
		method = oaQuote(in.Method)
	}
	b.WriteString("\treq, err := http.NewRequest(" + method + ", " + oaQuote(in.URL) + ", " + reader + ")\n")
	b.WriteString("\tif err != nil {\n\t\tpanic(err)\n\t}\n")
	for _, h := range in.allHeaders(false) {
		b.WriteString("\treq.Header.Set(" + oaQuote(h.Name) + ", " + oaQuote(h.Value) + ")\n")
	}
	if in.Kind != oaSampleNoBody {
		b.WriteString("\treq.Header.Set(\"Content-Type\", " + contentType + ")\n")
	}
	b.WriteString("\n\tresp, err := http.DefaultClient.Do(req)\n\tif err != nil {\n\t\tpanic(err)\n\t}\n\tdefer resp.Body.Close()\n\n")
	b.WriteString("\tdata, err := io.ReadAll(resp.Body)\n\tif err != nil {\n\t\tpanic(err)\n\t}\n")
	b.WriteString("\tfmt.Println(resp.Status)\n\tfmt.Println(string(data))\n}\n")
	return b.String()
}

// oaSortImports orders imports the way gofmt keeps a single block: by path.
func oaSortImports(xs []string) {
	for i := 1; i < len(xs); i++ {
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
}

// ── Java (java.net.http) ───────────────────────────────────────────────

// oaJavaString is s as a Java string literal. A JSON string literal (as
// encoding/json writes it) is one: Java reads a \uXXXX before anything
// else, but the encoder only writes those for characters that mean the
// same raw (never for a quote, a backslash or a line break), and a
// backslash of the text is doubled, which Java does not read as an escape.
func oaJavaString(s string) string { return oaQuote(s) }

// oaJavaTextBlock is s as a Java text block whose content lines start at
// indent: backslashes doubled (a text block reads escapes), a """ inside
// broken up, no trailing newline.
func oaJavaTextBlock(s, indent string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	if strings.HasSuffix(s, `"`) {
		// A quote right before the closing delimiter would run into it.
		s = s[:len(s)-1] + `\"`
	}
	s = strings.ReplaceAll(s, `"""`, `""\"`)
	return "\"\"\"\n" + indent + strings.ReplaceAll(s, "\n", "\n"+indent) + "\"\"\""
}

func oaSampleJava(in oaSampleInput) string {
	imports := []string{"java.net.URI", "java.net.http.HttpClient", "java.net.http.HttpRequest", "java.net.http.HttpResponse"}
	var publisher string
	switch in.Kind {
	case oaSampleJSON:
		publisher = "HttpRequest.BodyPublishers.ofString(" + oaJavaTextBlock(in.jsonBody(), "                        ") + ")"
	case oaSampleForm, oaSampleText:
		publisher = "HttpRequest.BodyPublishers.ofString(" + oaJavaString(in.Text) + ")"
	case oaSampleBinary:
		imports = append(imports, "java.nio.file.Path")
		publisher = "HttpRequest.BodyPublishers.ofFile(Path.of(" + oaJavaString(in.File) + "))"
	case oaSampleMultipart:
		publisher = "HttpRequest.BodyPublishers.noBody() /* java.net.http has no multipart builder: assemble the parts */"
	case oaSampleNoBody:
	}
	var b strings.Builder
	for _, imp := range imports {
		b.WriteString("import " + imp + ";\n")
	}
	b.WriteString("\npublic class Example {\n    public static void main(String[] args) throws Exception {\n")
	if in.AuthNote != "" {
		b.WriteString("        // " + in.AuthNote + "\n")
	}
	b.WriteString("        HttpClient client = HttpClient.newHttpClient();\n")
	b.WriteString("        HttpRequest request = HttpRequest.newBuilder()\n")
	b.WriteString("                .uri(URI.create(" + oaJavaString(in.URL) + "))\n")
	for _, h := range in.allHeaders(in.Kind != oaSampleNoBody) {
		b.WriteString("                .header(" + oaJavaString(h.Name) + ", " + oaJavaString(h.Value) + ")\n")
	}
	switch {
	case publisher == "" && in.Method == "GET":
		b.WriteString("                .GET()\n")
	case publisher == "" && in.Method == "DELETE":
		b.WriteString("                .DELETE()\n")
	case publisher == "":
		b.WriteString("                .method(" + oaJavaString(in.Method) + ", HttpRequest.BodyPublishers.noBody())\n")
	case in.Method == "POST" || in.Method == "PUT":
		b.WriteString("                ." + in.Method + "(" + publisher + ")\n")
	default:
		b.WriteString("                .method(" + oaJavaString(in.Method) + ", " + publisher + ")\n")
	}
	b.WriteString("                .build();\n")
	b.WriteString("        HttpResponse<String> response = client.send(request, HttpResponse.BodyHandlers.ofString());\n")
	b.WriteString("        System.out.println(response.statusCode());\n        System.out.println(response.body());\n    }\n}\n")
	return b.String()
}
