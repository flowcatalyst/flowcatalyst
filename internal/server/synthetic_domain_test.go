package server

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	platformauth "github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
)

type fakeAnchorDomains []platformauth.AnchorDomain

func (f fakeAnchorDomains) FindAll(context.Context) ([]platformauth.AnchorDomain, error) {
	return f, nil
}

func TestSyntheticDomainResolver(t *testing.T) {
	ctx := context.Background()

	// 1. Explicit override always wins.
	r := syntheticDomainResolver("  @SMOKE.Custom.Example. ", "https://platform.acme.example", fakeAnchorDomains{
		{Domain: "acme.example"},
	})
	assert.Equal(t, "smoke.custom.example", r(ctx))

	// 2. Prefers anchor domain matching issuer parent when multiple anchors exist.
	r = syntheticDomainResolver("", "https://platform-np.acme.example", fakeAnchorDomains{
		{Domain: "corp.example"},
		{Domain: "acme.example"},
	})
	assert.Equal(t, "smoke.acme.example", r(ctx))

	// 3. Single anchor domain gets smoke. prefix.
	r = syntheticDomainResolver("", "http://localhost:8080", fakeAnchorDomains{
		{Domain: "acme.example"},
	})
	assert.Equal(t, "smoke.acme.example", r(ctx))

	// 4. Falls back to issuer parent domain when no anchor domains exist.
	r = syntheticDomainResolver("", "https://platform.acme.example", fakeAnchorDomains{})
	assert.Equal(t, "smoke.acme.example", r(ctx))

	// 5. Localhost with no anchors falls back to smoke.local.test.
	r = syntheticDomainResolver("", "http://localhost:8080", nil)
	assert.Equal(t, "smoke.local.test", r(ctx))
}
