package signingkeys

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
)

func TestPolicyWithout(t *testing.T) {
	p := DefaultPolicy(time.Hour)
	q := p.Without(jwtkeys.MLDSA65)
	assert.Equal(t, []string{jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.HS256}, q.Algs)
	assert.Contains(t, p.Algs, jwtkeys.MLDSA65, "the default policy and DefaultAlgs are unchanged")
	assert.Contains(t, DefaultAlgs, jwtkeys.MLDSA65)
}
