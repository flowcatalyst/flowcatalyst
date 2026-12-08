package router

import (
	"fmt"
	"net/url"
	"strings"
	"sync"
)

// maxTargetCacheEntries bounds the per-target parse cache. Targets are few
// (one per subscription endpoint); past the cap new targets are computed
// each time and not stored, so growth is bounded.
const maxTargetCacheEntries = 4096

// parsedTarget caches every URL-derived value HTTPMediator needs for a target
// string: the pre-parsed URL (cloned per request so url.Parse doesn't run on
// every delivery), the circuit-breaker key, and the HostKey.
type parsedTarget struct {
	reqURL     *url.URL // nil when url.Parse failed; never mutated after creation
	parseErr   error    // exact error from url.Parse
	host       HostKey
	hostErr    error
	breakerKey string
}

var (
	targetCache      sync.Map // string -> *parsedTarget
	targetCacheCount counterBox
)

type counterBox struct {
	mu sync.Mutex
	n  int
}

// reserve reports whether another entry may be stored, counting it if so.
func (c *counterBox) reserve() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.n >= maxTargetCacheEntries {
		return false
	}
	c.n++
	return true
}

func parseTarget(target string) *parsedTarget {
	u, err := url.Parse(target)
	if err != nil {
		return &parsedTarget{
			parseErr:   err,
			hostErr:    fmt.Errorf("parse: %w", err),
			breakerKey: target,
		}
	}
	hk, herr := hostKeyFromParsedURL(u)

	bu := *u
	bu.RawQuery = ""
	bu.Fragment = ""
	bu.RawFragment = ""

	reqURL := *u
	if strings.LastIndex(reqURL.Host, ":") > strings.LastIndex(reqURL.Host, "]") {
		reqURL.Host = strings.TrimSuffix(reqURL.Host, ":")
	}

	return &parsedTarget{
		reqURL:     &reqURL,
		host:       hk,
		hostErr:    herr,
		breakerKey: bu.String(),
	}
}

// cachedTarget returns the parsedTarget memoised for target (including parse
// and HostKey errors).
func cachedTarget(target string) *parsedTarget {
	if v, ok := targetCache.Load(target); ok {
		return v.(*parsedTarget)
	}
	pt := parseTarget(target)
	if targetCacheCount.reserve() {
		targetCache.Store(target, pt)
	}
	return pt
}

// cachedBreakerKey is breakerKey memoised per target string.
func cachedBreakerKey(target string) string {
	return cachedTarget(target).breakerKey
}

// cachedHostKey is HostKeyFromURL memoised per target string (errors too).
func cachedHostKey(target string) (HostKey, error) {
	pt := cachedTarget(target)
	return pt.host, pt.hostErr
}
