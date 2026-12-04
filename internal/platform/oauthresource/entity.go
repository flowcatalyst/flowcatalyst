// Package oauthresource is the protected-resource aggregate (docs/mcp-auth-spec.md section 2):
// a URI an application serves as an OAuth resource server, such as its MCP endpoint, declared in
// its code and synced. The platform issues a token bound to a resource (RFC 8707: aud is the
// resource) only for a URI registered here, and narrows it to the owning application's roles.
package oauthresource

import (
	"errors"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// The bounds of a resource's fields.
const (
	MaxURILength  = 500
	MaxNameLength = 100
	// MaxPerApplication is the most resources one application declares.
	MaxPerApplication = 20
)

// Resource is one declared protected resource.
type Resource struct {
	ID              string
	URI             string // canonical (Canonical)
	ApplicationID   string
	ApplicationCode string
	Name            string
	CreatedAt       time.Time
	UpdatedAt       time.Time
	// Removed marks a resource the sync deletes (Repository.Persist deletes it).
	Removed bool
}

// IDStr implements usecase.HasID.
func (r Resource) IDStr() string { return r.ID }

// New builds a resource of an application from a canonical URI.
func New(applicationID, applicationCode, uri, name string, now time.Time) *Resource {
	return &Resource{
		ID: tsid.Generate(tsid.OAuthResource), URI: uri, ApplicationID: applicationID,
		ApplicationCode: applicationCode, Name: name, CreatedAt: now, UpdatedAt: now,
	}
}

// Canonical returns the canonical form of a resource URI (spec section 2.2), or an error saying
// why raw is not acceptable as a resource. Acceptable: an absolute https URI (or http with a
// loopback host, for development) with a host, no user information, no query and no fragment.
// The canonical form lower-cases the scheme and the host, drops the default port and a path that
// is exactly "/"; the rest of the path is kept as given, because RFC 8707 and MCP compare
// resources as strings.
func Canonical(raw string) (string, error) {
	if raw == "" {
		return "", errors.New("is empty")
	}
	if len(raw) > 2*MaxURILength {
		return "", errors.New("is too long")
	}
	for _, r := range raw {
		if r <= 0x20 || r == 0x7f || r == '\\' {
			return "", errors.New("contains a space, a control character or a backslash")
		}
	}
	if strings.Contains(raw, "#") {
		return "", errors.New("has a fragment")
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "", errors.New("is not a URI")
	}
	if u.Opaque != "" || u.Host == "" {
		return "", errors.New("is not an absolute URI with a host")
	}
	if u.User != nil {
		return "", errors.New("has user information")
	}
	if u.RawQuery != "" || u.ForceQuery {
		return "", errors.New("has a query")
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	if host == "" || strings.Contains(host, "%") {
		return "", errors.New("has no usable host")
	}
	switch scheme {
	case "https":
	case "http":
		if !IsLoopbackHost(host) {
			return "", errors.New("must use https (http only on localhost, 127.0.0.1 or [::1])")
		}
	default:
		return "", errors.New("must use https")
	}
	port := u.Port()
	if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
		port = ""
	}
	hostPart := host
	if strings.Contains(host, ":") {
		hostPart = "[" + host + "]"
	}
	if port != "" {
		hostPart += ":" + port
	}
	path := u.EscapedPath()
	if path == "/" {
		path = ""
	}
	out := scheme + "://" + hostPart + path
	if len(out) > MaxURILength {
		return "", errors.New("is longer than 500 characters")
	}
	return out, nil
}

// IsLoopbackHost reports whether host (lower-cased, without brackets) names this machine:
// localhost, 127.0.0.0/8 or ::1.
func IsLoopbackHost(host string) bool {
	host = strings.Trim(host, "[]")
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Origin is the scheme://host[:port] of a canonical URI.
func Origin(canonical string) string {
	scheme, rest, ok := strings.Cut(canonical, "://")
	if !ok {
		return ""
	}
	host, _, _ := strings.Cut(rest, "/")
	return scheme + "://" + host
}

// ValidName reports whether name is a resource's display name: 1 to MaxNameLength characters
// after trimming, valid UTF-8, no control characters.
func ValidName(name string) bool {
	t := strings.TrimSpace(name)
	if t == "" || !utf8.ValidString(t) || utf8.RuneCountInString(t) > MaxNameLength {
		return false
	}
	for _, r := range t {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}
