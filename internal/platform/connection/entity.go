// Package connection stores
// outbound webhook delivery targets (subscriber endpoints).
package connection

import (
	"errors"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// Status is the connection lifecycle state (owner's ruling 2026-12-10).
type Status string

const (
	// StatusActive: its jobs are delivered.
	StatusActive Status = "ACTIVE"
	// StatusPaused holds: its subscriptions still make jobs and a direct job
	// naming it is still created; they wait PENDING until it is activated.
	StatusPaused Status = "PAUSED"
	// StatusDisabled is off: its subscriptions make no jobs and a new direct
	// job naming it is refused (CONNECTION_DISABLED). Jobs already PENDING on
	// it are held, not deleted.
	StatusDisabled Status = "DISABLED"
)

// ErrDisabled refuses activating a DISABLED connection (it is turned back on
// with Enable), and a new direct job naming one.
var ErrDisabled = errors.New("the connection is disabled")

// ErrPaused refuses enabling a PAUSED connection: it is released with
// Activate, not Enable.
var ErrPaused = errors.New("the connection is paused; activate it instead")

// ParseStatus parses a stored/wire status value. Returns ok=false for
// anything other than ACTIVE, PAUSED or DISABLED — callers MUST reject on ok=false
// rather than coerce an unrecognised value to ACTIVE (X-06: a loud read
// error, never a silent default). Follows the (T, bool) shape of
// common.ParseOutboxItemType.
func ParseStatus(s string) (Status, bool) {
	switch Status(s) {
	case StatusActive, StatusPaused, StatusDisabled:
		return Status(s), true
	default:
		return "", false
	}
}

// Source identifies where the connection was authored. Mirrors
// subscription.Source exactly: a later code-first sync (not this package's
// job) needs to tell a code/API-authored row apart from a UI-authored one so
// it can refuse to touch the latter.
type Source string

const (
	SourceCode Source = "CODE"
	SourceAPI  Source = "API"
	SourceUI   Source = "UI"
)

// ParseSource parses a stored source value. Returns ok=false for anything
// other than CODE, API, or UI — callers MUST reject on ok=false rather than
// coerce an unrecognised value to UI (X-06: a loud read error, never a
// silent default). Follows the (T, bool) shape of common.ParseOutboxItemType.
func ParseSource(s string) (Source, bool) {
	switch Source(s) {
	case SourceCode, SourceAPI, SourceUI:
		return Source(s), true
	default:
		return "", false
	}
}

// Connection is the aggregate root.
type Connection struct {
	ID   string `json:"id"`
	Code string `json:"code"`
	// ApplicationCode optionally links this connection to a registered
	// application, exactly like subscription.Subscription.ApplicationCode. A
	// connection with no application is "shared" (not "global" — that word is
	// reserved in this codebase for "no client").
	ApplicationCode  *string       `json:"applicationCode,omitempty"`
	Name             string        `json:"name"`
	Description      *string       `json:"description,omitempty"`
	ExternalID       *string       `json:"externalId,omitempty"`
	Status           Status        `json:"status"`
	ServiceAccountID string        `json:"serviceAccountId"`
	ClientID         *ids.ClientID `json:"clientId,omitempty"`
	ClientIdentifier *string       `json:"clientIdentifier,omitempty"`
	Source           Source        `json:"source"`
	CreatedAt        time.Time     `json:"createdAt"`
	UpdatedAt        time.Time     `json:"updatedAt"`
}

// IDStr satisfies usecase.HasID.
func (c Connection) IDStr() string { return c.ID }

// New constructs a Connection.
func New(code, name, serviceAccountID string) *Connection {
	now := time.Now().UTC()
	return &Connection{
		ID:               tsid.Generate(tsid.Connection),
		Code:             code,
		Name:             name,
		Status:           StatusActive,
		ServiceAccountID: serviceAccountID,
		Source:           SourceUI,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
}

// Pause holds the connection's jobs: status PAUSED, from any status.
func (c *Connection) Pause() {
	c.Status = StatusPaused
	c.UpdatedAt = time.Now().UTC()
}

// Activate releases a hold: PAUSED (or already ACTIVE) becomes ACTIVE. A
// DISABLED connection is refused with ErrDisabled.
func (c *Connection) Activate() error {
	if c.Status == StatusDisabled {
		return ErrDisabled
	}
	c.Status = StatusActive
	c.UpdatedAt = time.Now().UTC()
	return nil
}

// Disable turns the connection off: status DISABLED, from any status.
func (c *Connection) Disable() {
	c.Status = StatusDisabled
	c.UpdatedAt = time.Now().UTC()
}

// Enable turns a DISABLED (or already ACTIVE) connection on. A PAUSED one is
// refused with ErrPaused.
func (c *Connection) Enable() error {
	if c.Status == StatusPaused {
		return ErrPaused
	}
	c.Status = StatusActive
	c.UpdatedAt = time.Now().UTC()
	return nil
}

// AcceptsNewJobs reports whether a new direct dispatch job may name the
// connection: ACTIVE and PAUSED do (PAUSED holds it), DISABLED does not.
func (c *Connection) AcceptsNewJobs() bool {
	switch c.Status {
	case StatusActive, StatusPaused:
		return true
	case StatusDisabled:
		return false
	}
	return false
}

// ScopeProblem reports why the connection may not deliver work of the given
// application and client, or "" when it may (owner ruling 2026-09-21 #5).
// A connection signs deliveries with its service account, so an id must not
// reach across tenants or applications:
//
//   - its client must be absent (a global connection), or equal clientID;
//   - its application must be absent (a shared connection), or equal
//     applicationCode.
//
// Used wherever a connection is named by a bare id (a subscription sync's
// connectionId, an SDK-created dispatch job's connectionId); a lookup by code
// already searches only the caller's own scopes.
func (c *Connection) ScopeProblem(applicationCode string, clientID *string) string {
	if c.ClientID != nil && (clientID == nil || string(*c.ClientID) != *clientID) {
		return "is scoped to a different client"
	}
	if c.ApplicationCode != nil && *c.ApplicationCode != applicationCode {
		return "belongs to a different application"
	}
	return ""
}
