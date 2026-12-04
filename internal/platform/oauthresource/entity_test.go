package oauthresource

import "testing"

func TestCanonical(t *testing.T) {
	ok := map[string]string{
		"https://orders.example.com/mcp":         "https://orders.example.com/mcp",
		"HTTPS://Orders.Example.COM:443/mcp":     "https://orders.example.com/mcp",
		"https://orders.example.com/":            "https://orders.example.com",
		"https://orders.example.com":             "https://orders.example.com",
		"https://orders.example.com:8443/a/b/":   "https://orders.example.com:8443/a/b/",
		"http://localhost:8080/mcp":              "http://localhost:8080/mcp",
		"http://127.0.0.1:80/mcp":                "http://127.0.0.1/mcp",
		"http://[::1]:9000/mcp":                  "http://[::1]:9000/mcp",
		"https://orders.example.com/Case/Kept":   "https://orders.example.com/Case/Kept",
		"https://orders.example.com/a%2Fb/tools": "https://orders.example.com/a%2Fb/tools",
	}
	for in, want := range ok {
		got, err := Canonical(in)
		if err != nil || got != want {
			t.Errorf("Canonical(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	bad := []string{
		"",
		"orders.example.com/mcp",
		"/mcp",
		"http://orders.example.com/mcp",      // http beyond loopback
		"ftp://orders.example.com/mcp",       // scheme
		"https://orders.example.com/mcp#x",   // fragment
		"https://orders.example.com/mcp?x=1", // query
		"https://orders.example.com/mcp?",    // empty query
		"https://user@orders.example.com/mcp",
		"https://orders.example.com/m cp",
		"https://orders.example.com/m\\cp",
		"https://[fe80::1%25eth0]/mcp",
		"urn:example:mcp",
	}
	for _, in := range bad {
		if got, err := Canonical(in); err == nil {
			t.Errorf("Canonical(%q) = %q, want a refusal", in, got)
		}
	}
}

func TestOrigin(t *testing.T) {
	for in, want := range map[string]string{
		"https://a.example/mcp":     "https://a.example",
		"https://a.example:8443":    "https://a.example:8443",
		"http://[::1]:9000/x/y":     "http://[::1]:9000",
		"https://a.example/x/y/z/w": "https://a.example",
	} {
		if got := Origin(in); got != want {
			t.Errorf("Origin(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestValidName(t *testing.T) {
	for name, want := range map[string]bool{
		"Orders tools": true, "": false, "   ": false, "a\nb": false,
		string(make([]byte, 101)): false,
	} {
		if got := ValidName(name); got != want {
			t.Errorf("ValidName(%q) = %v, want %v", name, got, want)
		}
	}
}
