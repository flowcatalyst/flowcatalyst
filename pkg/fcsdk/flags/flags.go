// Package flags is the FlowCatalyst Go SDK client for the platform feature
// flags control plane: syncing code-declared flags, fetching conditional
// ETag/304 snapshots, watching Server-Sent Events revision streams, and
// managing delegated per-client overrides (with X-On-Behalf-Of).
package flags

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"sync/atomic"
	"time"

	"github.com/flowcatalyst/go-sdk/client"
)

// DefaultWatchIdleTimeout is the maximum time Watch waits without receiving any
// SSE line (including keepalive comments) before treating the connection as
// half-open and returning ErrWatchIdleTimeout. Set above 2x the platform's 25s
// keepalive interval.
const DefaultWatchIdleTimeout = 65 * time.Second

// ErrWatchIdleTimeout is returned by Watch when no SSE frame or keepalive line
// arrives within IdleTimeout.
var ErrWatchIdleTimeout = errors.New("flags watch stream idle timeout")

// ValueType is the constrained value kind of a feature flag (BOOL or ENUM).
type ValueType string

const (
	ValueBool ValueType = "BOOL"
	ValueEnum ValueType = "ENUM"
)

// Lifecycle describes a flag's expected lifetime.
type Lifecycle string

const (
	LifecycleRelease    Lifecycle = "RELEASE"
	LifecycleExperiment Lifecycle = "EXPERIMENT"
	LifecycleKillSwitch Lifecycle = "KILL_SWITCH"
	LifecyclePermanent  Lifecycle = "PERMANENT"
)

// Governance controls who may mutate per-client overrides.
type Governance string

const (
	GovernanceOperatorsOnly Governance = "OPERATORS_ONLY"
	GovernanceClientManaged Governance = "CLIENT_MANAGED"
)

// SyncFlagInput is one code-declared flag submitted to POST /api/applications/{appCode}/flags/sync.
type SyncFlagInput struct {
	Key            string     `json:"key"`
	ValueType      ValueType  `json:"valueType"`
	AllowedValues  []string   `json:"allowedValues,omitempty"`
	DefaultValue   any        `json:"defaultValue"`
	Description    string     `json:"description,omitempty"`
	Lifecycle      Lifecycle  `json:"lifecycle,omitempty"`
	Governance     Governance `json:"governance,omitempty"`
	ExposeToClient bool       `json:"exposeToClient,omitempty"`
	ReviewAfter    string     `json:"reviewAfter,omitempty"`
}

// SyncFlagsRequest is the body of POST /api/applications/{appCode}/flags/sync.
type SyncFlagsRequest struct {
	Flags []SyncFlagInput `json:"flags"`
}

// SyncFlagsResponse is returned by POST /api/applications/{appCode}/flags/sync.
type SyncFlagsResponse struct {
	ApplicationCode string   `json:"applicationCode"`
	Created         uint32   `json:"created"`
	Updated         uint32   `json:"updated"`
	Orphaned        uint32   `json:"orphaned"`
	SyncedKeys      []string `json:"syncedKeys"`
	Revision        string   `json:"revision"`
}

// Clause is one targeting condition inside a rule.
type Clause struct {
	Attribute string   `json:"attribute"`
	Op        string   `json:"op"`
	Values    []string `json:"values"`
}

// Rollout enables deterministic percentage bucketing for a rule.
type Rollout struct {
	Percent  int    `json:"percent"`
	BucketBy string `json:"bucketBy,omitempty"`
}

// Rule is one ordered targeting rule.
type Rule struct {
	ID      string   `json:"id"`
	Clauses []Clause `json:"clauses"`
	Rollout *Rollout `json:"rollout,omitempty"`
	Value   any      `json:"value"`
}

// ClientOverride is one active, enabled client's override inside a Snapshot.
type ClientOverride struct {
	ClientIdentifier string `json:"clientIdentifier,omitempty"`
	Locked           bool   `json:"locked,omitempty"`
	Value            any    `json:"value"`
	SubRules         []Rule `json:"subRules,omitempty"`
}

// FlagState is the runtime evaluation state for one flag inside a Snapshot.
type FlagState struct {
	Key             string                    `json:"key"`
	ValueType       ValueType                 `json:"valueType"`
	Killed          bool                      `json:"killed"`
	DefaultValue    any                       `json:"defaultValue"`
	Salt            string                    `json:"salt,omitempty"`
	Rules           []Rule                    `json:"rules,omitempty"`
	ClientOverrides map[string]ClientOverride `json:"clientOverrides,omitempty"`
}

// Snapshot is the compact, revisioned ruleset returned by FetchSnapshot.
type Snapshot struct {
	Application string      `json:"application,omitempty"`
	Revision    string      `json:"revision"`
	Flags       []FlagState `json:"flags"`
}

// SetClientOverrideRequest is the body of PUT /api/applications/{appCode}/flags/{key}/clients/{clientId}.
type SetClientOverrideRequest struct {
	Value      any    `json:"value,omitempty"`
	ClearValue bool   `json:"clearValue,omitempty"`
	SubRules   []Rule `json:"subRules,omitempty"`
	Locked     *bool  `json:"locked,omitempty"`
}

// MarshalJSON ensures an explicit boolean false Value is emitted as "value":false
// (Go's standard omitempty drops interface{}(false) as empty) while still omitting
// "value" when Value is nil.
func (r SetClientOverrideRequest) MarshalJSON() ([]byte, error) {
	m := make(map[string]any, 4)
	if r.Value != nil {
		m["value"] = r.Value
	}
	if r.ClearValue {
		m["clearValue"] = true
	}
	if r.SubRules != nil {
		m["subRules"] = r.SubRules
	}
	if r.Locked != nil {
		m["locked"] = *r.Locked
	}
	return json.Marshal(m)
}

// ClientOverrideResponse is returned by SetClientOverride.
type ClientOverrideResponse struct {
	ID               string `json:"id"`
	FlagID           string `json:"flagId"`
	ClientID         string `json:"clientId"`
	ClientIdentifier string `json:"clientIdentifier,omitempty"`
	ClientName       string `json:"clientName,omitempty"`
	Value            any    `json:"value"`
	SubRules         []Rule `json:"subRules"`
	Locked           bool   `json:"locked"`
	Version          int64  `json:"version"`
	CreatedAt        string `json:"createdAt"`
	UpdatedAt        string `json:"updatedAt"`
}

// Client talks to the FlowCatalyst feature-flags endpoints using an
// authenticated *client.FlowCatalystClient.
type Client struct {
	c *client.FlowCatalystClient
	// IdleTimeout bounds how long Watch waits for any SSE line (including
	// ": keepalive" comments) before closing the stream with ErrWatchIdleTimeout.
	// Zero uses DefaultWatchIdleTimeout (65s).
	IdleTimeout time.Duration
}

// New returns a feature-flags client backed by c.
func New(c *client.FlowCatalystClient) *Client {
	return &Client{c: c}
}

// Sync pushes code-declared feature flags for appCode
// (POST /api/applications/{appCode}/flags/sync). Safe to retry on transient failures.
func (f *Client) Sync(ctx context.Context, appCode string, req *SyncFlagsRequest) (*SyncFlagsResponse, error) {
	if req == nil {
		req = &SyncFlagsRequest{Flags: []SyncFlagInput{}}
	}
	var out SyncFlagsResponse
	path := "/api/applications/" + url.PathEscape(appCode) + "/flags/sync"
	if err := f.c.PostRepeatable(ctx, path, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// FetchSnapshot fetches the current revisioned snapshot for appCode
// (GET /api/applications/{appCode}/flags/snapshot).
//
// Pass sinceRevision (e.g. the previous Snapshot.Revision) to send
// If-None-Match; when the platform answers 304 Not Modified, FetchSnapshot
// returns (nil, false, nil). When updated, it returns (&snapshot, true, nil).
func (f *Client) FetchSnapshot(ctx context.Context, appCode, sinceRevision string) (*Snapshot, bool, error) {
	path := "/api/applications/" + url.PathEscape(appCode) + "/flags/snapshot"
	ifNoneMatch := formatIfNoneMatch(sinceRevision)
	var snap Snapshot
	_, notModified, err := f.c.GetConditional(ctx, path, ifNoneMatch, &snap)
	if err != nil {
		return nil, false, err
	}
	if notModified {
		return nil, false, nil
	}
	return &snap, true, nil
}

// Watch opens the SSE revision stream for appCode
// (GET /api/applications/{appCode}/flags/watch) and invokes onRevision for each
// `event: rev` frame until ctx is cancelled or the stream ends.
//
// Returns nil when ctx is cancelled; otherwise returns an error so callers can
// back off and reconnect.
func (f *Client) Watch(ctx context.Context, appCode string, onRevision func(revision string)) error {
	idleTimeout := f.IdleTimeout
	if idleTimeout <= 0 {
		idleTimeout = DefaultWatchIdleTimeout
	}

	watchCtx, cancelWatch := context.WithCancel(ctx)
	defer cancelWatch()

	path := "/api/applications/" + url.PathEscape(appCode) + "/flags/watch"
	resp, err := f.c.OpenStream(watchCtx, path, "text/event-stream")
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	defer resp.Body.Close()

	var timedOut atomic.Bool
	timer := time.AfterFunc(idleTimeout, func() {
		timedOut.Store(true)
		cancelWatch()
		_ = resp.Body.Close()
	})
	defer timer.Stop()

	err = parseSSEStream(ctx, resp.Body, onRevision, func() {
		timer.Reset(idleTimeout)
	})
	if timedOut.Load() && ctx.Err() == nil {
		return ErrWatchIdleTimeout
	}
	return err
}

// SetClientOverride creates or updates one client's override on a flag
// (PUT /api/applications/{appCode}/flags/{key}/clients/{clientId}).
// Use client.WithOnBehalfOf(ctx, actor) to record the delegated user in audit logs.
func (f *Client) SetClientOverride(ctx context.Context, appCode, key, clientID string, req *SetClientOverrideRequest) (*ClientOverrideResponse, error) {
	if req == nil {
		req = &SetClientOverrideRequest{}
	}
	var out ClientOverrideResponse
	path := clientOverridePath(appCode, key, clientID)
	if err := f.c.Put(ctx, path, req, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// DeleteClientOverride removes one client's override on a flag
// (DELETE /api/applications/{appCode}/flags/{key}/clients/{clientId}).
// Use client.WithOnBehalfOf(ctx, actor) to record the delegated user in audit logs.
func (f *Client) DeleteClientOverride(ctx context.Context, appCode, key, clientID string) error {
	return f.c.Delete(ctx, clientOverridePath(appCode, key, clientID), nil)
}

func clientOverridePath(appCode, key, clientID string) string {
	return "/api/applications/" + url.PathEscape(appCode) +
		"/flags/" + url.PathEscape(key) +
		"/clients/" + url.PathEscape(clientID)
}

func formatIfNoneMatch(sinceRevision string) string {
	s := strings.TrimSpace(sinceRevision)
	if s == "" {
		return ""
	}
	if strings.HasPrefix(s, `"`) || strings.HasPrefix(s, `W/"`) || s == "*" {
		return s
	}
	return `"` + s + `"`
}

func parseSSEStream(ctx context.Context, r io.Reader, onRevision func(string), onActivity func()) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 4096), 64*1024)

	var eventName string
	var dataLines []string

	flushEvent := func() {
		if len(dataLines) == 0 {
			eventName = ""
			return
		}
		if eventName == "" || eventName == "rev" {
			var payload struct {
				Revision string `json:"revision"`
			}
			raw := strings.Join(dataLines, "\n")
			if err := json.Unmarshal([]byte(raw), &payload); err == nil && payload.Revision != "" {
				if onRevision != nil {
					onRevision(payload.Revision)
				}
			}
		}
		eventName = ""
		dataLines = dataLines[:0]
	}

	for scanner.Scan() {
		if onActivity != nil {
			onActivity()
		}
		line := scanner.Text()
		if line == "" {
			flushEvent()
			continue
		}
		if strings.HasPrefix(line, ":") {
			continue // keepalive comment
		}
		field, val, hasColon := strings.Cut(line, ":")
		if !hasColon {
			continue
		}
		val = strings.TrimPrefix(val, " ")
		switch field {
		case "event":
			eventName = val
		case "data":
			dataLines = append(dataLines, val)
		}
	}
	flushEvent()
	if err := scanner.Err(); err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			return nil
		}
		return fmt.Errorf("read flags watch stream: %w", err)
	}
	if ctx.Err() != nil {
		return nil
	}
	return io.EOF
}
