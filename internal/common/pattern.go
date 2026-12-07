package common

import "strings"

// MatchEventTypePattern matches a colon-separated subscription event-type
// pattern against an event type code. Segment counts must agree, and `*`
// matches any single segment (e.g. `fleet:gps:*:recorded` or `fleet:*:*:*`).
func MatchEventTypePattern(pattern, code string) bool {
	pp := strings.Split(pattern, ":")
	cp := strings.Split(code, ":")
	if len(pp) != len(cp) {
		return false
	}
	for i := range pp {
		if pp[i] != "*" && pp[i] != cp[i] {
			return false
		}
	}
	return true
}
