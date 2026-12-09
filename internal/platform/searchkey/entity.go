// Package searchkey is the set of keys an application declares searchable:
// the key names of an event's context_data (and of a dispatch job's metadata)
// the stream projectors index so an event or job can be found by "key = value"
// (migration 180). The declared keys are cached in every node (Cache) and read
// by the projectors from that cache.
package searchkey

import (
	"strings"
	"time"
	"unicode/utf8"
)

// Limits of the feature. The column widths are migration 180's.
const (
	// MaxKeyLen is the longest declarable key (msg_searchable_keys.key).
	MaxKeyLen = 100
	// MaxValueLen is the longest value indexed (msg_event_search_keys.value); a longer
	// value on a record is not indexed.
	MaxValueLen = 200
	// MaxKeysPerApplication bounds the keys one application may declare.
	MaxKeysPerApplication = 20
	// MaxMatches caps the records one key search returns.
	MaxMatches = 1000
)

// NotifyChannel is the Postgres notification the declare and remove writes send
// inside their committing transaction; every node's Cache reloads on it.
const NotifyChannel = "fc_searchable_keys_changed"

// Where a key came from (msg_searchable_keys.source). The console declares UI
// keys; an application's sync creates API keys and may remove only those.
const (
	SourceUI  = "UI"
	SourceAPI = "API"
)

// SearchableKey is one declared key of an application. application_code is the
// first segment of an event type. An empty Source is stored as SourceUI.
type SearchableKey struct {
	ApplicationCode string
	Key             string
	CreatedAt       time.Time
	CreatedBy       *string
	Source          string
}

// IDStr satisfies usecase.HasID: the pair is the key's identity.
func (k SearchableKey) IDStr() string { return k.ApplicationCode + "/" + k.Key }

// ValidKey reports whether key may be declared: 1 to MaxKeyLen characters with
// no leading or trailing space.
func ValidKey(key string) bool {
	n := utf8.RuneCountInString(key)
	return n >= 1 && n <= MaxKeyLen && strings.TrimSpace(key) == key
}

// ValidValue reports whether a record's value is indexed: 1 to MaxValueLen
// characters.
func ValidValue(value string) bool {
	n := utf8.RuneCountInString(value)
	return n >= 1 && n <= MaxValueLen
}
