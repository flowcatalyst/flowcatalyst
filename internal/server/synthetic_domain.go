package server

import (
	"context"
	"net"
	"net/url"
	"slices"
	"strings"

	platformauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
)

const defaultSyntheticDomain = "smoke.local.test"

// anchorDomainLister is the narrow slice of platformauth.AnchorDomainRepo
// syntheticDomainResolver needs.
type anchorDomainLister interface {
	FindAll(ctx context.Context) ([]platformauth.AnchorDomain, error)
}

// syntheticDomainResolver returns a resolver for the locked email domain used
// when creating synthetic test users in the Users UI:
//  1. Explicit FC_SYNTHETIC_EMAIL_DOMAIN override, when configured.
//  2. "smoke.<anchor>" derived from the platform's anchor domains (preferring
//     an anchor domain that matches the parent domain of issuerURL, e.g.
//     platform.acme.example -> acme.example -> smoke.acme.example).
//  3. "smoke.<issuer-parent>" when no anchor domains exist and issuerURL is a
//     real non-localhost domain.
//  4. "smoke.local.test" fallback for local development.
func syntheticDomainResolver(override, issuerURL string, anchors anchorDomainLister) func(context.Context) string {
	if clean := normaliseDomain(override); clean != "" {
		return func(context.Context) string { return clean }
	}
	issuerParent := parentDomainOfURL(issuerURL)
	return func(ctx context.Context) string {
		if anchors != nil {
			if ds, err := anchors.FindAll(ctx); err == nil && len(ds) > 0 {
				names := make([]string, 0, len(ds))
				for _, d := range ds {
					if clean := normaliseDomain(d.Domain); clean != "" {
						names = append(names, clean)
					}
				}
				if len(names) > 0 {
					slices.Sort(names)
					if issuerParent != "" && slices.Contains(names, issuerParent) {
						return withSmokeSubdomain(issuerParent)
					}
					return withSmokeSubdomain(names[0])
				}
			}
		}
		if issuerParent != "" {
			return withSmokeSubdomain(issuerParent)
		}
		return defaultSyntheticDomain
	}
}

func normaliseDomain(raw string) string {
	d := strings.ToLower(strings.TrimSpace(raw))
	d = strings.TrimPrefix(d, "@")
	d = strings.TrimSuffix(d, ".")
	return d
}

func withSmokeSubdomain(domain string) string {
	if strings.HasPrefix(domain, "smoke.") {
		return domain
	}
	return "smoke." + domain
}

// parentDomainOfURL extracts the parent domain of a host URL (e.g.
// https://platform.acme.example -> acme.example). Returns "" for localhost,
// bare hostnames, or IP addresses.
func parentDomainOfURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	host := strings.ToLower(u.Hostname())
	if host == "" || host == "localhost" || net.ParseIP(host) != nil {
		return ""
	}
	parts := strings.Split(host, ".")
	if len(parts) < 2 {
		return ""
	}
	if len(parts) == 2 {
		return host
	}
	return strings.Join(parts[1:], ".")
}
