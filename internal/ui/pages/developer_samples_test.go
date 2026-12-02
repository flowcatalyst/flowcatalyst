package pages

import (
	"bytes"
	"encoding/json"
	"go/ast"
	"go/format"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/schemacodegen"
)

// devTrickyJSON exercises every quoting rule: quotes and apostrophes, a
// backslash, a backtick, "$x" and "{y}", a would-be Java unicode escape,
// a """, an integer-like key (PHP), empty object and array, non-ASCII,
// a line separator, a control character and an HTML-ish string.
const devTrickyJSON = `{"0":"zero","s":"it's \"q\" \\ ` + "`" + ` $x {y} \\u0041 \"\"\" é   \u0001 </script>","e":{},"l":[],"n":[1.5e+30,-2,0.25],"b":true,"z":null,"nested":{"k":[{"a":"b"}]}}`

func trickyInput(t *testing.T) oaSampleInput {
	t.Helper()
	v, err := schemacodegen.Parse(devTrickyJSON)
	if err != nil {
		t.Fatal(err)
	}
	return oaSampleInput{
		Method: "POST", URL: "https://api.test/x/it's%20here?q=a%27b&r=%24x", Bearer: oaSampleToken,
		Headers: []oaSampleHeader{{"X-Note", `it's "odd" \ $x`}}, Accept: "application/json",
		AuthNote: "Bearer token.", ContentType: "application/json", Kind: oaSampleJSON, JSON: v,
	}
}

func sameJSON(t *testing.T, what, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("%s: not JSON: %v\n%s", what, err, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("%s: got %s\nwant %s", what, got, want)
	}
}

// TestSampleGo: the Go sample parses, is gofmt-clean, and its body literal
// is the JSON.
func TestSampleGo(t *testing.T) {
	for name, in := range devSampleInputs(t) {
		code := oaSampleGo(in)
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, "main.go", code, parser.ParseComments)
		if err != nil {
			t.Fatalf("%s: %v\n%s", name, err, code)
		}
		if formatted, err := format.Source([]byte(code)); err != nil || string(formatted) != code {
			t.Errorf("%s: not gofmt-clean:\n%s", name, code)
		}
		if in.Kind != oaSampleJSON {
			continue
		}
		var body string
		ast.Inspect(f, func(n ast.Node) bool {
			if c, ok := n.(*ast.CallExpr); ok {
				if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "NewReader" {
					lit := c.Args[0].(*ast.BasicLit)
					body, err = strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
				}
			}
			return true
		})
		sameJSON(t, name+" go body", body, oaJSON(in.JSON))
	}
}

// TestSampleGoVet compiles the Go samples (go vet) when the toolchain is
// at hand.
func TestSampleGoVet(t *testing.T) {
	if testing.Short() {
		t.Skip("compiles programs")
	}
	gobin, err := exec.LookPath("go")
	if err != nil {
		t.Skip("no go toolchain")
	}
	for name, in := range devSampleInputs(t) {
		dir := t.TempDir()
		devWrite(t, filepath.Join(dir, "go.mod"), "module sample\n\ngo 1.22\n")
		devWrite(t, filepath.Join(dir, "main.go"), oaSampleGo(in))
		cmd := exec.Command(gobin, "vet", ".")
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: go vet: %v\n%s", name, err, out)
		}
	}
}

// TestSampleCurl: the shell reads the command back into the same
// arguments: the URL, each header, and the body byte for byte.
func TestSampleCurl(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	in := trickyInput(t)
	code := oaSampleCurl(in)
	script := `curl() { for a in "$@"; do printf '%s\0' "$a"; done; }` + "\n" + code
	out, err := exec.Command(sh, "-c", script).Output()
	if err != nil {
		t.Fatalf("sh: %v\n%s", err, code)
	}
	args := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	want := []string{
		"-X", "POST", in.URL,
		"-H", "Authorization: Bearer <token>", "-H", `X-Note: it's "odd" \ $x`, "-H", "Accept: application/json", "-H", "Content-Type: application/json",
		"--data-raw", in.jsonBody(),
	}
	if !reflect.DeepEqual(args, want) {
		t.Errorf("args = %q\nwant %q", args, want)
	}
	sameJSON(t, "curl body", args[len(args)-1], devTrickyJSON)

	// The highlighter keeps the text (escaped) and adds only hl- spans.
	html := oaHighlightShell(code)
	if strings.Contains(html, "<script") || !strings.Contains(html, `<span class="hl-kw">-H</span>`) || !strings.Contains(html, `<span class="hl-comment"># Bearer token.</span>`) {
		t.Errorf("highlight = %s", html)
	}
	if plain := devTagRE.ReplaceAllString(html, ""); devUnescape(plain) != code {
		t.Errorf("highlight lost text:\n%s", plain)
	}
}

// TestSamplePHPValue: PHP's json_encode of the literal is the JSON ({} and
// integer-like keys stay objects).
func TestSamplePHPValue(t *testing.T) {
	php, err := exec.LookPath("php")
	if err != nil || testing.Short() {
		t.Skip("no php")
	}
	in := trickyInput(t)
	var lit strings.Builder
	oaPHPValue(&lit, in.JSON, "")
	file := filepath.Join(t.TempDir(), "v.php")
	devWrite(t, file, "<?php\necho json_encode("+lit.String()+");\n")
	// -n: no php.ini (an Xdebug extension would slow it down or hang it).
	out, err := exec.Command(php, "-n", file).CombinedOutput()
	if err != nil {
		t.Fatalf("php: %v\n%s\n%s", err, out, lit.String())
	}
	sameJSON(t, "php", string(out), devTrickyJSON)
	if !strings.Contains(string(out), `"e":{}`) || !strings.Contains(string(out), `{"0":"zero"`) {
		t.Errorf("php objects: %s", out)
	}

	// The whole sample is valid PHP.
	devWrite(t, file, oaSamplePHP(in))
	if out, err := exec.Command(php, "-n", "-l", file).CombinedOutput(); err != nil {
		t.Errorf("php -l: %v\n%s", err, out)
	}
}

// TestSampleTypeScript: the sample is valid JavaScript (it has no types)
// and the body literal evaluates to the JSON.
func TestSampleTypeScript(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil || testing.Short() {
		t.Skip("no node")
	}
	in := trickyInput(t)
	dir := t.TempDir()
	for name, in := range devSampleInputs(t) {
		file := filepath.Join(dir, name+".mjs")
		devWrite(t, file, oaSampleTypeScript(in))
		if out, err := exec.Command(node, "--check", file).CombinedOutput(); err != nil {
			t.Errorf("%s: node --check: %v\n%s", name, err, out)
		}
	}
	code := oaSampleTypeScript(in)
	start := strings.Index(code, "JSON.stringify(") + len("JSON.stringify(")
	end := strings.Index(code, "),\n});")
	file := filepath.Join(dir, "body.mjs")
	devWrite(t, file, "process.stdout.write(JSON.stringify("+code[start:end]+"));\n")
	out, err := exec.Command(node, file).CombinedOutput()
	if err != nil {
		t.Fatalf("node: %v\n%s", err, out)
	}
	sameJSON(t, "typescript body", string(out), devTrickyJSON)
}

// TestSampleJava: the sample compiles, and the text block is the JSON.
func TestSampleJava(t *testing.T) {
	java, err := exec.LookPath("java")
	if err != nil || testing.Short() {
		t.Skip("no java")
	}
	// Every JSON body's text block, printed by Java, is the JSON.
	var names []string
	var prints strings.Builder
	inputs := devSampleInputs(t)
	for name, in := range inputs {
		if in.Kind != oaSampleJSON {
			continue
		}
		code := oaSampleJava(in)
		start := strings.Index(code, `ofString("""`) + len("ofString(")
		end := strings.Index(code, `"""))`) + 3
		names = append(names, name)
		prints.WriteString("System.out.print(\n" + code[start:end] + ");\nSystem.out.print('\\0');\n")
	}
	dir := t.TempDir()
	devWrite(t, filepath.Join(dir, "Body.java"), "public class Body { public static void main(String[] a) {\n"+prints.String()+"} }\n")
	cmd := exec.Command(java, "Body.java")
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("java: %v\n%s", err, out)
	}
	bodies := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if len(bodies) != len(names) {
		t.Fatalf("java printed %d bodies for %d", len(bodies), len(names))
	}
	for i, name := range names {
		sameJSON(t, name+" java body", bodies[i], oaJSON(inputs[name].JSON))
	}

	javac, err := exec.LookPath("javac")
	if err != nil {
		return
	}
	for name, in := range devSampleInputs(t) {
		d := t.TempDir()
		devWrite(t, filepath.Join(d, "Example.java"), oaSampleJava(in))
		if out, err := exec.Command(javac, "-d", d, filepath.Join(d, "Example.java")).CombinedOutput(); err != nil {
			t.Errorf("%s: javac: %v\n%s\n%s", name, err, out, oaSampleJava(in))
		}
	}
}

// TestSamplesFromOperations: what the samples say for the operations of a
// document: the URL with example path and required query parameters, the
// credential each operation asks for, the body.
func TestSamplesFromOperations(t *testing.T) {
	doc := richDoc(t)
	sample := func(anchor, lang string) string {
		t.Helper()
		v := doc.operation(doc.byAnchor[anchor], oaViewCtx{Base: "https://api.test/v1/"})
		for _, s := range v.Samples {
			if s.Lang == lang {
				return s.Code
			}
		}
		t.Fatalf("%s: no %s sample", anchor, lang)
		return ""
	}
	// The global bearer scheme; the path example escaped; the required query parameter only.
	curl := sample("op-updatePet", "curl")
	mustContain(t, curl, "curl -X PUT 'https://api.test/v1/pets/pet%201?dryRun=true'", "-H 'Authorization: Bearer <token>'", "-H 'Accept: application/json'",
		`--data-raw '{`, `"name": "it'\''s \"rex\" \\ <b>"`)
	mustNotContain(t, curl, "verbose", "declares no security scheme")
	// No authentication: no credential.
	del := sample("op-deletePet", "curl")
	mustContain(t, del, "curl -X DELETE 'https://api.test/v1/pets/")
	mustNotContain(t, del, "Authorization", "--data")
	mustContain(t, sample("op-deletePet", "java"), ".DELETE()")
	mustContain(t, sample("op-deletePet", "php"), "Http::delete('https://api.test/v1/pets/")
	// An API key in a header.
	mustContain(t, sample("op-createPet", "curl"), "-H 'X-Api-Key: <api-key>'")
	mustContain(t, sample("op-createPet", "php"), "Http::withHeaders([\n        'X-Api-Key' => '<api-key>',\n    ])")
	// A binary body reads a file.
	mustContain(t, sample("op-upload", "curl"), "--data-binary '@image.png'", "-H 'Content-Type: image/png'")
	mustContain(t, sample("op-upload", "go"), `os.Open("image.png")`)
	mustContain(t, sample("op-upload", "java"), `ofFile(Path.of("image.png"))`)
	mustContain(t, sample("op-upload", "php"), "withBody(file_get_contents('image.png'), 'image/png')")
	mustContain(t, sample("op-upload", "typescript"), `body: await readFile("image.png")`)
	// The request's generated example leaves the read-only id out.
	mustNotContain(t, sample("op-createPet", "curl"), `"id"`)
}

var devTagRE = regexp.MustCompile(`<[^>]+>`)

func devSampleInputs(t *testing.T) map[string]oaSampleInput {
	t.Helper()
	tricky := trickyInput(t)
	scalar, _ := schemacodegen.Parse(`"just text"`)
	list, _ := schemacodegen.Parse(`[1,{"a":[]}]`)
	quotes, _ := schemacodegen.Parse(`"ends in quotes \"\"\"\""`)
	return map[string]oaSampleInput{
		"json":   tricky,
		"scalar": {Method: "PATCH", URL: "https://api.test/s", ContentType: "application/merge-patch+json", Kind: oaSampleJSON, JSON: scalar},
		"list":   {Method: "PUT", URL: "https://api.test/l", Bearer: oaSampleToken, ContentType: "application/json", Kind: oaSampleJSON, JSON: list, Accept: "application/json"},
		"get":    {Method: "GET", URL: "https://api.test/g?a=1", Headers: []oaSampleHeader{{"Authorization", "Basic <base64 of user:password>"}}, Accept: "text/plain"},
		"head":   {Method: "HEAD", URL: "https://api.test/h"},
		"opts":   {Method: "OPTIONS", URL: "https://api.test/o", AuthNote: "x"},
		"form": {
			Method: "POST", URL: "https://api.test/f", ContentType: "application/x-www-form-urlencoded", Kind: oaSampleForm,
			Fields: []oaSampleField{{Name: "a", Value: "1 2"}, {Name: "b'", Value: `"q"`}}, Text: "a=1+2&b%27=%22q%22",
		},
		"multipart": {
			Method: "POST", URL: "https://api.test/m", ContentType: "multipart/form-data", Kind: oaSampleMultipart,
			Fields: []oaSampleField{{Name: "file", File: true}, {Name: "note", Value: "it's"}},
		},
		"quotes": {Method: "PUT", URL: "https://api.test/q", ContentType: "application/json", Kind: oaSampleJSON, JSON: quotes},
		"text":   {Method: "PUT", URL: "https://api.test/t", ContentType: "text/plain", Kind: oaSampleText, Text: "line 1\nit's \"x\" ` \\"},
		"binary": {Method: "POST", URL: "https://api.test/b", ContentType: "application/wasm", Kind: oaSampleBinary, File: "module.wasm"},
	}
}

func devWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func devUnescape(s string) string {
	return strings.NewReplacer("&lt;", "<", "&gt;", ">", "&#34;", `"`, "&#39;", "'", "&amp;", "&").Replace(s)
}

func TestSampleHTMLIsEscaped(t *testing.T) {
	in := trickyInput(t)
	for _, s := range oaBuildSamples(in, "x") {
		if strings.Contains(s.HTML, "</script>") || strings.Contains(s.HTML, "<b>") {
			t.Errorf("%s: unescaped markup in %s", s.Lang, s.HTML)
		}
		if !bytes.Contains([]byte(s.HTML), []byte("&lt;/script&gt;")) {
			t.Errorf("%s: the text is missing: %s", s.Lang, s.HTML)
		}
	}
}
