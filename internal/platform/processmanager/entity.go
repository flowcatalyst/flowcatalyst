// Package processmanager implements event-driven Process Managers, Scenarios,
// and per-client flow selection/overrides (docs/process-managers-spec.md).
package processmanager

import (
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

// Availability controls which clients can see and bind a Process Manager.
type Availability string

const (
	AvailabilityGlobal       Availability = "GLOBAL"
	AvailabilityClientScoped Availability = "CLIENT_SCOPED"
)

func ParseAvailability(s string) (Availability, bool) {
	switch Availability(s) {
	case AvailabilityGlobal, AvailabilityClientScoped:
		return Availability(s), true
	default:
		return "", false
	}
}

// ExecutorKind identifies how a Process Manager executes transitions.
type ExecutorKind string

const (
	ExecutorDeclarative ExecutorKind = "DECLARATIVE"
	ExecutorFunction    ExecutorKind = "FUNCTION"
	ExecutorRemoteHTTP  ExecutorKind = "REMOTE_HTTP"
	ExecutorSelfHosted  ExecutorKind = "SELF_HOSTED"
)

func ParseExecutorKind(s string) (ExecutorKind, bool) {
	switch ExecutorKind(s) {
	case ExecutorDeclarative, ExecutorFunction, ExecutorRemoteHTTP, ExecutorSelfHosted:
		return ExecutorKind(s), true
	default:
		return "", false
	}
}

// ManagerStatus is the lifecycle status of a Process Manager definition.
type ManagerStatus string

const (
	ManagerActive   ManagerStatus = "ACTIVE"
	ManagerPaused   ManagerStatus = "PAUSED"
	ManagerArchived ManagerStatus = "ARCHIVED"
)

func ParseManagerStatus(s string) (ManagerStatus, bool) {
	switch ManagerStatus(s) {
	case ManagerActive, ManagerPaused, ManagerArchived:
		return ManagerStatus(s), true
	default:
		return "", false
	}
}

// InstanceStatus is the runtime lifecycle status of a Process Instance.
type InstanceStatus string

const (
	InstanceActive    InstanceStatus = "ACTIVE"
	InstanceCompleted InstanceStatus = "COMPLETED"
	InstanceCancelled InstanceStatus = "CANCELLED"
	InstanceFailed    InstanceStatus = "FAILED"
)

func ParseInstanceStatus(s string) (InstanceStatus, bool) {
	switch InstanceStatus(s) {
	case InstanceActive, InstanceCompleted, InstanceCancelled, InstanceFailed:
		return InstanceStatus(s), true
	default:
		return "", false
	}
}

// IsTerminal reports whether the instance has reached an end state.
func (s InstanceStatus) IsTerminal() bool {
	return s == InstanceCompleted || s == InstanceCancelled || s == InstanceFailed
}

// TriggerKind classifies what caused a transition.
type TriggerKind string

const (
	TriggerEvent    TriggerKind = "EVENT"
	TriggerTimeout  TriggerKind = "TIMEOUT"
	TriggerBarrier  TriggerKind = "BARRIER"
	TriggerOperator TriggerKind = "OPERATOR"
)

func ParseTriggerKind(s string) (TriggerKind, bool) {
	switch TriggerKind(s) {
	case TriggerEvent, TriggerTimeout, TriggerBarrier, TriggerOperator:
		return TriggerKind(s), true
	default:
		return "", false
	}
}

// WhenMissing controls what happens when an event's correlation keys do not match any active instance.
type WhenMissing string

const (
	WhenMissingStart  WhenMissing = "START_IF_MISSING"
	WhenMissingDefer  WhenMissing = "DEFER_IF_MISSING"
	WhenMissingIgnore WhenMissing = "IGNORE_IF_MISSING"
)

func ParseWhenMissing(s string) (WhenMissing, bool) {
	switch WhenMissing(s) {
	case WhenMissingStart, WhenMissingDefer, WhenMissingIgnore:
		return WhenMissing(s), true
	default:
		return "", false
	}
}

// UnhandledPolicy controls what happens when an event matches an active instance
// whose current state does not handle that event type.
type UnhandledPolicy string

const (
	UnhandledIgnore UnhandledPolicy = "IGNORE"
	UnhandledDefer  UnhandledPolicy = "DEFER"
	UnhandledFail   UnhandledPolicy = "FAIL"
)

func ParseUnhandledPolicy(s string) (UnhandledPolicy, bool) {
	switch UnhandledPolicy(s) {
	case UnhandledIgnore, UnhandledDefer, UnhandledFail:
		return UnhandledPolicy(s), true
	default:
		return "", false
	}
}

// TriggerMode identifies whether one trigger runs inline declaratively or calls an executor.
type TriggerMode string

const (
	TriggerModeDeclarative TriggerMode = "DECLARATIVE"
	TriggerModeFunction    TriggerMode = "FUNCTION"
	TriggerModeRemoteHTTP  TriggerMode = "REMOTE_HTTP"
)

func ParseTriggerMode(s string) (TriggerMode, bool) {
	switch TriggerMode(s) {
	case TriggerModeDeclarative, TriggerModeFunction, TriggerModeRemoteHTTP:
		return TriggerMode(s), true
	default:
		return "", false
	}
}

// Source identifies where a Scenario was authored.
type Source string

const (
	SourceCode Source = "CODE"
	SourceAPI  Source = "API"
	SourceUI   Source = "UI"
)

func ParseSource(s string) (Source, bool) {
	switch Source(s) {
	case SourceCode, SourceAPI, SourceUI:
		return Source(s), true
	default:
		return "", false
	}
}

var (
	codeSegmentPat = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,99}$`)
	stateNamePat   = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,62}$`)
	keyNamePat     = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,62}$`)
)

// ValidateThreeSegmentCode checks `{app}:{subdomain}:{name}` codes.
func ValidateThreeSegmentCode(code string) (app, sub, name string, err error) {
	parts := strings.Split(code, ":")
	if len(parts) != 3 {
		return "", "", "", errors.New("code must have 3 colon-separated segments (application:subdomain:name)")
	}
	for _, p := range parts {
		if !codeSegmentPat.MatchString(p) {
			return "", "", "", errors.New("code segments must match [a-z0-9][a-z0-9_-]{0,99}")
		}
	}
	return parts[0], parts[1], parts[2], nil
}

// Scenario is a named orchestration slot declared by an application.
type Scenario struct {
	ID                   string    `json:"id"`
	Code                 string    `json:"code"`
	ApplicationID        string    `json:"applicationId"`
	ApplicationCode      string    `json:"applicationCode"`
	Name                 string    `json:"name"`
	Description          *string   `json:"description,omitempty"`
	InputEventTypes      []string  `json:"inputEventTypes"`
	AllowedDispatchCodes []string  `json:"allowedDispatchCodes"`
	DefaultManagerCode   *string   `json:"defaultManagerCode,omitempty"`
	Source               Source    `json:"source"`
	CreatedAt            time.Time `json:"createdAt"`
	UpdatedAt            time.Time `json:"updatedAt"`
}

func NewScenario(code, appID, appCode, name string) (*Scenario, error) {
	segApp, _, _, err := ValidateThreeSegmentCode(code)
	if err != nil {
		return nil, err
	}
	if appCode != "" && segApp != appCode {
		return nil, errors.New("scenario code prefix must match owning application code")
	}
	if strings.TrimSpace(name) == "" {
		return nil, errors.New("scenario name is required")
	}
	now := time.Now().UTC()
	return &Scenario{
		ID:                   tsid.Generate(tsid.ProcessScenario),
		Code:                 code,
		ApplicationID:        appID,
		ApplicationCode:      segApp,
		Name:                 strings.TrimSpace(name),
		InputEventTypes:      []string{},
		AllowedDispatchCodes: []string{},
		Source:               SourceCode,
		CreatedAt:            now,
		UpdatedAt:            now,
	}, nil
}

// Manager is an executable Process Manager definition owned by an APPLICATION or INTEGRATION.
type Manager struct {
	ID              string        `json:"id"`
	Code            string        `json:"code"`
	ApplicationID   string        `json:"applicationId"`
	ApplicationCode string        `json:"applicationCode"`
	ApplicationType string        `json:"applicationType"` // APPLICATION | INTEGRATION
	ScenarioCode    *string       `json:"scenarioCode,omitempty"`
	Availability    Availability  `json:"availability"`
	ScopedClientIDs []string      `json:"scopedClientIds"`
	ExecutorKind    ExecutorKind  `json:"executorKind"`
	FunctionID      *string       `json:"functionId,omitempty"`
	FunctionAddress *string       `json:"functionAddress,omitempty"`
	EndpointPath    *string       `json:"endpointPath,omitempty"`
	ConnectionCode  *string       `json:"connectionCode,omitempty"`
	LiveVersion     int           `json:"liveVersion"`
	Status          ManagerStatus `json:"status"`
	Name            string        `json:"name"`
	Description     *string       `json:"description,omitempty"`
	CreatedAt       time.Time     `json:"createdAt"`
	UpdatedAt       time.Time     `json:"updatedAt"`
}

// VisibleToClient reports whether clientID is allowed to see and bind this manager.
func (m Manager) VisibleToClient(clientID string) bool {
	if m.Status == ManagerArchived {
		return false
	}
	if m.Availability == AvailabilityGlobal {
		return true
	}
	for _, cid := range m.ScopedClientIDs {
		if cid == clientID {
			return true
		}
	}
	return false
}

// Version is an immutable snapshot of a Process Manager's graph and Mermaid diagram.
type Version struct {
	ID              string          `json:"id"`
	ManagerID       string          `json:"managerId"`
	Version         int             `json:"version"`
	FunctionVersion *int            `json:"functionVersion,omitempty"`
	GraphRaw        json.RawMessage `json:"graph"`
	Graph           Graph           `json:"-"`
	Mermaid         string          `json:"mermaid"`
	Checksum        string          `json:"checksum"`
	CreatedAt       time.Time       `json:"createdAt"`
}

// ScenarioBinding records the active Process Manager selected for one (client, scenario).
type ScenarioBinding struct {
	ClientID   string    `json:"clientId"`
	ScenarioID string    `json:"scenarioId"`
	ManagerID  string    `json:"managerId"`
	BoundBy    *string   `json:"boundBy,omitempty"`
	BoundAt    time.Time `json:"boundAt"`
	UpdatedAt  time.Time `json:"updatedAt"`
}

// CandidateScope distinguishes how a candidate relates to the Scenario & Client.
type CandidateScope string

const (
	ScopeDefault      CandidateScope = "DEFAULT"
	ScopeShared       CandidateScope = "SHARED"
	ScopeClientCustom CandidateScope = "CLIENT_CUSTOM"
)

// Candidate describes one selectable Process Manager for a (Scenario, Client) pair.
type Candidate struct {
	ManagerID        string         `json:"managerId"`
	ManagerCode      string         `json:"managerCode"`
	Name             string         `json:"name"`
	Description      *string        `json:"description,omitempty"`
	OwnerApplication string         `json:"ownerApplication"`
	OwnerAppType     string         `json:"ownerApplicationType"`
	ExecutorKind     ExecutorKind   `json:"executorKind"`
	Scope            CandidateScope `json:"scope"`
	LiveVersion      int            `json:"liveVersion"`
	Active           bool           `json:"active"`
	Mermaid          string         `json:"mermaid"`
}

// DrainingCount reports how many in-flight instances are still running on a manager for a client.
type DrainingCount struct {
	ManagerID       string `json:"managerId"`
	ManagerCode     string `json:"managerCode"`
	ActiveInstances int64  `json:"activeInstances"`
}

// ScenarioCandidatesResponse is returned by GET /api/process-managers/scenarios/{code}/candidates.
type ScenarioCandidatesResponse struct {
	Scenario         Scenario        `json:"scenario"`
	ClientID         string          `json:"clientId"`
	ActiveManagerID  string          `json:"activeManagerId,omitempty"`
	ActiveCode       string          `json:"activeManagerCode,omitempty"`
	IsDefault        bool            `json:"isDefault"`
	BoundBy          *string         `json:"boundBy,omitempty"`
	BoundAt          *time.Time      `json:"boundAt,omitempty"`
	Draining         []DrainingCount `json:"draining"`
	Candidates       []Candidate     `json:"candidates"`
}

// Instance is one runtime execution of a Process Manager version for one client.
type Instance struct {
	ID                string          `json:"id"`
	CreatedAt         time.Time       `json:"createdAt"`
	ClientID          string          `json:"clientId"`
	ManagerID         string          `json:"managerId"`
	ManagerCode       string          `json:"managerCode"`
	ManagerVersion    int             `json:"managerVersion"`
	ScenarioCode      *string         `json:"scenarioCode,omitempty"`
	Status            InstanceStatus  `json:"status"`
	CurrentState      string          `json:"currentState"`
	Stage             *string         `json:"stage,omitempty"`
	StateVersion      int             `json:"stateVersion"`
	Transitions       int             `json:"transitions"`
	CorrelationID     string          `json:"correlationId"`
	StartTraceparent  *string         `json:"startTraceparent,omitempty"`
	Flags             []string        `json:"flags"`
	Data              json.RawMessage `json:"data,omitempty"`
	Attributes        json.RawMessage `json:"attributes,omitempty"`
	WakeAt            *time.Time      `json:"wakeAt,omitempty"`
	DeadlineAt        *time.Time      `json:"deadlineAt,omitempty"`
	ErrorCode         *string         `json:"errorCode,omitempty"`
	ErrorMessage      *string         `json:"errorMessage,omitempty"`
	PurgeWhenFinished bool            `json:"purgeWhenFinished"`
	PurgedAt          *time.Time      `json:"purgedAt,omitempty"`
	UpdatedAt         time.Time       `json:"updatedAt"`
	FinishedAt        *time.Time      `json:"finishedAt,omitempty"`
}

// Redacted returns a copy of Instance with Data removed for default read APIs.
func (i Instance) Redacted() Instance {
	out := i
	out.Data = nil
	return out
}

// Transition is one immutable step in a Process Instance's audit log.
type Transition struct {
	InstanceID           string          `json:"instanceId"`
	Seq                  int             `json:"seq"`
	CreatedAt            time.Time       `json:"createdAt"`
	ClientID             string          `json:"clientId"`
	TriggerKind          TriggerKind     `json:"triggerKind"`
	TriggerEventID       *string         `json:"triggerEventId,omitempty"`
	TriggerEventType     *string         `json:"triggerEventType,omitempty"`
	FromState            *string         `json:"fromState,omitempty"`
	ToState              string          `json:"toState"`
	Outcome              string          `json:"outcome"`
	IssuedDispatchJobIDs []string        `json:"issuedDispatchJobIds"`
	IssuedEventIDs       []string        `json:"issuedEventIds"`
	BoundKeys            json.RawMessage `json:"boundKeys,omitempty"`
	ErrorCode            *string         `json:"errorCode,omitempty"`
	ErrorMessage         *string         `json:"errorMessage,omitempty"`
	ActorID              *string         `json:"actorId,omitempty"`
	StartedAt            time.Time       `json:"startedAt"`
	FinishedAt           time.Time       `json:"finishedAt"`
	DurationMs           int64           `json:"durationMs"`
}

// Correlation maps one active business key to a running Process Instance.
type Correlation struct {
	ClientID          string    `json:"clientId"`
	ManagerID         string    `json:"managerId"`
	KeyName           string    `json:"keyName"`
	KeyValue          string    `json:"keyValue"`
	InstanceID        string    `json:"instanceId"`
	InstanceCreatedAt time.Time `json:"instanceCreatedAt"`
	CreatedAt         time.Time `json:"createdAt"`
}
