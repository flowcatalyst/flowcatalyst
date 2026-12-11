package processmanager

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Special From-state tokens on triggers.
const (
	FromStart     = "*"
	FromAnyActive = "ANY_ACTIVE"
)

// Graph limits and defaults.
const (
	CurrentGraphSchemaVersion = 1
	DefaultMaxActivePerClient = 5000
	DefaultMaxTransitions     = 256
	MaxAllowedTransitions     = 10_000
	DefaultDeferMaxWait       = 5 * time.Minute
	MaxAllowedDeferMaxWait    = 1 * time.Hour
	MaxAllowedTimeout         = 365 * 24 * time.Hour
)

// Graph is the canonical, validated static definition of a Process Manager.
type Graph struct {
	SchemaVersion     int                  `json:"schemaVersion"`
	Code              string               `json:"code"`
	Name              string               `json:"name"`
	Description       string               `json:"description,omitempty"`
	ScenarioCode      string               `json:"scenarioCode,omitempty"`
	Availability      Availability         `json:"availability,omitempty"`
	ClientCodes       []string             `json:"clientCodes,omitempty"`
	InitialState      string               `json:"initialState"`
	Limits            GraphLimits          `json:"limits,omitempty"`
	PurgeWhenFinished bool                 `json:"purgeWhenFinished,omitempty"`
	Stages            []StageSpec          `json:"stages,omitempty"`
	States            map[string]StateSpec `json:"states"`
	Triggers          []TriggerSpec        `json:"triggers"`
	Barriers          []BarrierSpec        `json:"barriers,omitempty"`
	DispatchTargets   []DispatchTargetSpec `json:"dispatchTargets,omitempty"`
}

// GraphLimits bounds active instances, transition counts, and default deadlines.
type GraphLimits struct {
	MaxActivePerClient int    `json:"maxActivePerClient,omitempty"`
	MaxTransitions     int    `json:"maxTransitions,omitempty"`
	DefaultTimeout     string `json:"defaultTimeout,omitempty"` // Go duration string e.g. "168h"
}

// StageSpec declares one business-facing progress milestone.
type StageSpec struct {
	Key   string `json:"key"`
	Label string `json:"label"`
}

// StateSpec defines one state in the Process Manager graph.
type StateSpec struct {
	Stage    string           `json:"stage,omitempty"`
	Terminal bool             `json:"terminal,omitempty"`
	Outcome  InstanceStatus   `json:"outcome,omitempty"` // COMPLETED | CANCELLED | FAILED (required if Terminal)
	Timeout  *StateTimeoutRef `json:"timeout,omitempty"`
}

// StateTimeoutRef arms a durable timer when entering a state.
type StateTimeoutRef struct {
	After    string             `json:"after"` // Go duration string e.g. "4h"
	To       string             `json:"to"`
	Label    string             `json:"label,omitempty"`
	Dispatch []DeclarativeJob   `json:"dispatch,omitempty"`
	Mode     TriggerMode        `json:"mode,omitempty"` // defaults to DECLARATIVE
}

// CorrelationExtractor extracts one correlation key from an event payload via JSONPath.
type CorrelationExtractor struct {
	Key  string `json:"key"`
	Path string `json:"path"` // e.g. "$.orderId" or "$.order.id"
}

// TriggerSpec binds an incoming event type to state transitions.
type TriggerSpec struct {
	EventType          string                 `json:"eventType"`
	From               []string               `json:"from"` // state names, "*", or "ANY_ACTIVE"
	WhenMissing        WhenMissing            `json:"whenMissing"`
	DeferMaxWait       string                 `json:"deferMaxWait,omitempty"` // e.g. "10m"
	WhenUnhandled      UnhandledPolicy        `json:"whenUnhandled,omitempty"`
	Correlate          []CorrelationExtractor `json:"correlate"`
	Mode               TriggerMode            `json:"mode"`
	Guards             []GuardSpec            `json:"guards,omitempty"`
	Transition         *DeclarativeTransition `json:"transition,omitempty"`
	AllowedNextStates  []string               `json:"allowedNextStates,omitempty"`
	EmitsDispatchCodes []string               `json:"emitsDispatchCodes,omitempty"`
	Description        string                 `json:"description,omitempty"`
}

// GuardSpec is a minimal, deterministic declarative condition on event/state/keys.
type GuardSpec struct {
	Path  string `json:"path"` // "$.event.totalCents", "$.data.tier", "$.keys.order_id"
	Op    string `json:"op"`   // eq, ne, gt, gte, lt, lte, in, exists
	Value any    `json:"value,omitempty"`
}

// DeclarativeTransition specifies an inline state transition with optional key binding, flags, and dispatches.
type DeclarativeTransition struct {
	To         string                 `json:"to"`
	BindKeys   []CorrelationExtractor `json:"bindKeys,omitempty"`
	SetFlags   []string               `json:"setFlags,omitempty"`
	SetData    map[string]any         `json:"setData,omitempty"`
	Attributes map[string]string      `json:"attributes,omitempty"`
	Dispatch   []DeclarativeJob       `json:"dispatch,omitempty"`
}

// DeclarativeJob emits one DispatchJob from a declarative transition, barrier, or timeout.
type DeclarativeJob struct {
	Code         string `json:"code"`
	Connection   string `json:"connection,omitempty"`
	Pool         string `json:"pool,omitempty"`
	MessageGroup string `json:"messageGroup,omitempty"`
	Delay        string `json:"delay,omitempty"` // optional scheduledFor offset e.g. "15m"
	Payload      any    `json:"payload,omitempty"`
}

// BarrierSpec fires automatically once an active instance in State holds all RequireAll flags.
type BarrierSpec struct {
	State      string           `json:"state"`
	RequireAll []string         `json:"requireAll"`
	To         string           `json:"to"`
	Label      string           `json:"label,omitempty"`
	Dispatch   []DeclarativeJob `json:"dispatch,omitempty"`
}

// DispatchTargetSpec declares one DispatchJob code this Process Manager is authorized to emit.
type DispatchTargetSpec struct {
	Code       string `json:"code"`
	Connection string `json:"connection,omitempty"`
	Pool       string `json:"pool,omitempty"`
	Function   string `json:"function,omitempty"` // optional function address target
	Path       string `json:"path,omitempty"`     // optional webhook path
	TargetURL  string `json:"targetUrl,omitempty"`
}

var eventType4SegPat = regexp.MustCompile(`^[^:\s]+(:[^:\s]+){3}$`)

// Normalize applies defaults without mutating caller slices.
func (g *Graph) Normalize() {
	if g.SchemaVersion == 0 {
		g.SchemaVersion = CurrentGraphSchemaVersion
	}
	if g.Availability == "" {
		if len(g.ClientCodes) > 0 {
			g.Availability = AvailabilityClientScoped
		} else {
			g.Availability = AvailabilityGlobal
		}
	}
	if g.Limits.MaxActivePerClient == 0 {
		g.Limits.MaxActivePerClient = DefaultMaxActivePerClient
	}
	if g.Limits.MaxTransitions == 0 {
		g.Limits.MaxTransitions = DefaultMaxTransitions
	}
	for i := range g.Triggers {
		if g.Triggers[i].WhenUnhandled == "" {
			g.Triggers[i].WhenUnhandled = UnhandledIgnore
		}
	}
}

// Validate enforces every structural, reachability, target, and limit invariant.
func (g Graph) Validate() error {
	var errs []string
	if g.SchemaVersion != 0 && g.SchemaVersion != CurrentGraphSchemaVersion {
		errs = append(errs, fmt.Sprintf("unsupported schemaVersion %d", g.SchemaVersion))
	}
	if _, _, _, err := ValidateThreeSegmentCode(g.Code); err != nil {
		errs = append(errs, "graph.code: "+err.Error())
	}
	if strings.TrimSpace(g.Name) == "" {
		errs = append(errs, "graph.name is required")
	}
	if g.ScenarioCode != "" {
		if _, _, _, err := ValidateThreeSegmentCode(g.ScenarioCode); err != nil {
			errs = append(errs, "graph.scenarioCode: "+err.Error())
		}
	}
	if g.Availability != "" {
		if _, ok := ParseAvailability(string(g.Availability)); !ok {
			errs = append(errs, "invalid availability: "+string(g.Availability))
		}
	}
	if g.Availability == AvailabilityClientScoped && len(g.ClientCodes) == 0 {
		errs = append(errs, "CLIENT_SCOPED availability requires at least one clientCode")
	}
	if g.Limits.MaxTransitions < 0 || g.Limits.MaxTransitions > MaxAllowedTransitions {
		errs = append(errs, fmt.Sprintf("limits.maxTransitions must be between 1 and %d", MaxAllowedTransitions))
	}
	if g.Limits.DefaultTimeout != "" {
		d, err := time.ParseDuration(g.Limits.DefaultTimeout)
		if err != nil || d <= 0 || d > MaxAllowedTimeout {
			errs = append(errs, "limits.defaultTimeout must be a positive duration <= 365d")
		}
	}

	if len(g.States) == 0 {
		errs = append(errs, "graph.states must not be empty")
	}
	initSpec, ok := g.States[g.InitialState]
	if !ok {
		errs = append(errs, fmt.Sprintf("initialState %q not found in states", g.InitialState))
	} else if initSpec.Terminal {
		errs = append(errs, fmt.Sprintf("initialState %q cannot be terminal", g.InitialState))
	}

	stageKeys := make(map[string]bool, len(g.Stages))
	for _, st := range g.Stages {
		if !keyNamePat.MatchString(st.Key) || strings.TrimSpace(st.Label) == "" {
			errs = append(errs, fmt.Sprintf("invalid stage %q", st.Key))
		}
		if stageKeys[st.Key] {
			errs = append(errs, fmt.Sprintf("duplicate stage key %q", st.Key))
		}
		stageKeys[st.Key] = true
	}

	// Index declared dispatch targets.
	declaredDispatches := make(map[string]DispatchTargetSpec, len(g.DispatchTargets))
	for _, dt := range g.DispatchTargets {
		if strings.TrimSpace(dt.Code) == "" {
			errs = append(errs, "dispatchTarget.code is required")
			continue
		}
		if _, dup := declaredDispatches[dt.Code]; dup {
			errs = append(errs, fmt.Sprintf("duplicate dispatchTarget code %q", dt.Code))
		}
		declaredDispatches[dt.Code] = dt
	}

	hasTerminal := false
	adj := make(map[string][]string, len(g.States))
	for name, spec := range g.States {
		if !stateNamePat.MatchString(name) {
			errs = append(errs, fmt.Sprintf("invalid state name %q", name))
		}
		if spec.Stage != "" && len(stageKeys) > 0 && !stageKeys[spec.Stage] {
			errs = append(errs, fmt.Sprintf("state %q references unknown stage %q", name, spec.Stage))
		}
		if spec.Terminal {
			hasTerminal = true
			if spec.Outcome == "" {
				errs = append(errs, fmt.Sprintf("terminal state %q must set outcome (COMPLETED, CANCELLED, or FAILED)", name))
			} else if !spec.Outcome.IsTerminal() {
				errs = append(errs, fmt.Sprintf("terminal state %q has non-terminal outcome %q", name, spec.Outcome))
			}
			if spec.Timeout != nil {
				errs = append(errs, fmt.Sprintf("terminal state %q cannot have a timeout", name))
			}
		} else if spec.Timeout != nil {
			d, err := time.ParseDuration(spec.Timeout.After)
			if err != nil || d <= 0 || d > MaxAllowedTimeout {
				errs = append(errs, fmt.Sprintf("state %q timeout.after invalid: %q", name, spec.Timeout.After))
			}
			if _, ok := g.States[spec.Timeout.To]; !ok {
				errs = append(errs, fmt.Sprintf("state %q timeout.to %q not found", name, spec.Timeout.To))
			} else {
				adj[name] = append(adj[name], spec.Timeout.To)
			}
			for _, job := range spec.Timeout.Dispatch {
				if _, ok := declaredDispatches[job.Code]; !ok && len(declaredDispatches) > 0 {
					errs = append(errs, fmt.Sprintf("state %q timeout dispatch %q not in dispatchTargets", name, job.Code))
				}
			}
		}
	}
	if !hasTerminal {
		errs = append(errs, "graph must declare at least one terminal state")
	}

	if len(g.Triggers) == 0 {
		errs = append(errs, "graph.triggers must not be empty")
	}

	hasStarter := false
	for i, tr := range g.Triggers {
		pfx := fmt.Sprintf("triggers[%d]", i)
		if !eventType4SegPat.MatchString(tr.EventType) {
			errs = append(errs, fmt.Sprintf("%s: eventType %q must be 4 colon-separated segments", pfx, tr.EventType))
		}
		if _, ok := ParseWhenMissing(string(tr.WhenMissing)); !ok {
			errs = append(errs, fmt.Sprintf("%s: invalid whenMissing %q", pfx, tr.WhenMissing))
		}
		if tr.WhenMissing == WhenMissingStart {
			hasStarter = true
		}
		if tr.DeferMaxWait != "" {
			d, err := time.ParseDuration(tr.DeferMaxWait)
			if err != nil || d <= 0 || d > MaxAllowedDeferMaxWait {
				errs = append(errs, fmt.Sprintf("%s: deferMaxWait must be > 0 and <= %s", pfx, MaxAllowedDeferMaxWait))
			}
		}
		if tr.WhenUnhandled != "" {
			if _, ok := ParseUnhandledPolicy(string(tr.WhenUnhandled)); !ok {
				errs = append(errs, fmt.Sprintf("%s: invalid whenUnhandled %q", pfx, tr.WhenUnhandled))
			}
		}
		if len(tr.Correlate) == 0 {
			errs = append(errs, fmt.Sprintf("%s: at least one correlate extractor is required", pfx))
		}
		for _, c := range tr.Correlate {
			if !keyNamePat.MatchString(c.Key) {
				errs = append(errs, fmt.Sprintf("%s: invalid correlate key %q", pfx, c.Key))
			}
			if !strings.HasPrefix(c.Path, "$.") {
				errs = append(errs, fmt.Sprintf("%s: correlate path %q must start with '$.'", pfx, c.Path))
			}
		}
		if len(tr.From) == 0 {
			errs = append(errs, fmt.Sprintf("%s: from states must not be empty", pfx))
		}
		fromStates := make([]string, 0, len(tr.From))
		for _, f := range tr.From {
			switch f {
			case FromStart:
				fromStates = append(fromStates, g.InitialState)
			case FromAnyActive:
				for name, sp := range g.States {
					if !sp.Terminal {
						fromStates = append(fromStates, name)
					}
				}
			default:
				sp, ok := g.States[f]
				if !ok {
					errs = append(errs, fmt.Sprintf("%s: from state %q not found", pfx, f))
				} else if sp.Terminal {
					errs = append(errs, fmt.Sprintf("%s: terminal state %q cannot handle triggers", pfx, f))
				} else {
					fromStates = append(fromStates, f)
				}
			}
		}
		if _, ok := ParseTriggerMode(string(tr.Mode)); !ok {
			errs = append(errs, fmt.Sprintf("%s: invalid mode %q", pfx, tr.Mode))
		}
		switch tr.Mode {
		case TriggerModeDeclarative:
			if tr.Transition == nil {
				errs = append(errs, fmt.Sprintf("%s: DECLARATIVE trigger requires transition", pfx))
			} else {
				if _, ok := g.States[tr.Transition.To]; !ok {
					errs = append(errs, fmt.Sprintf("%s: transition.to %q not found", pfx, tr.Transition.To))
				} else {
					for _, fs := range fromStates {
						adj[fs] = append(adj[fs], tr.Transition.To)
					}
				}
				for _, bk := range tr.Transition.BindKeys {
					if !keyNamePat.MatchString(bk.Key) || !strings.HasPrefix(bk.Path, "$.") {
						errs = append(errs, fmt.Sprintf("%s: invalid bindKey %q", pfx, bk.Key))
					}
				}
				for _, job := range tr.Transition.Dispatch {
					if strings.TrimSpace(job.Code) == "" {
						errs = append(errs, fmt.Sprintf("%s: dispatch job code required", pfx))
					}
					if _, ok := declaredDispatches[job.Code]; !ok && len(declaredDispatches) > 0 {
						errs = append(errs, fmt.Sprintf("%s: dispatch %q not in dispatchTargets", pfx, job.Code))
					}
					if job.Delay != "" {
						if d, err := time.ParseDuration(job.Delay); err != nil || d < 0 || d > MaxAllowedTimeout {
							errs = append(errs, fmt.Sprintf("%s: invalid dispatch delay %q", pfx, job.Delay))
						}
					}
				}
			}
		case TriggerModeFunction, TriggerModeRemoteHTTP:
			if len(tr.AllowedNextStates) == 0 {
				errs = append(errs, fmt.Sprintf("%s: %s trigger must declare allowedNextStates", pfx, tr.Mode))
			}
			for _, ns := range tr.AllowedNextStates {
				if _, ok := g.States[ns]; !ok {
					errs = append(errs, fmt.Sprintf("%s: allowedNextState %q not found", pfx, ns))
				} else {
					for _, fs := range fromStates {
						adj[fs] = append(adj[fs], ns)
					}
				}
			}
			for _, dc := range tr.EmitsDispatchCodes {
				if _, ok := declaredDispatches[dc]; !ok && len(declaredDispatches) > 0 {
					errs = append(errs, fmt.Sprintf("%s: emitsDispatchCode %q not in dispatchTargets", pfx, dc))
				}
			}
		}
		for _, gd := range tr.Guards {
			if err := validateGuard(gd); err != nil {
				errs = append(errs, fmt.Sprintf("%s: %v", pfx, err))
			}
		}
	}
	if !hasStarter {
		errs = append(errs, "at least one trigger must have whenMissing = START_IF_MISSING")
	}

	for i, b := range g.Barriers {
		pfx := fmt.Sprintf("barriers[%d]", i)
		sp, ok := g.States[b.State]
		if !ok || sp.Terminal {
			errs = append(errs, fmt.Sprintf("%s: barrier state %q must be an existing non-terminal state", pfx, b.State))
		}
		if len(b.RequireAll) < 2 {
			errs = append(errs, fmt.Sprintf("%s: barrier requireAll must have at least 2 flags", pfx))
		}
		if _, ok := g.States[b.To]; !ok {
			errs = append(errs, fmt.Sprintf("%s: barrier.to %q not found", pfx, b.To))
		} else {
			adj[b.State] = append(adj[b.State], b.To)
		}
		for _, job := range b.Dispatch {
			if _, ok := declaredDispatches[job.Code]; !ok && len(declaredDispatches) > 0 {
				errs = append(errs, fmt.Sprintf("%s: dispatch %q not in dispatchTargets", pfx, job.Code))
			}
		}
	}

	// Reachability from initialState (and starter allowedNextStates).
	if len(errs) == 0 {
		visited := map[string]bool{g.InitialState: true}
		queue := []string{g.InitialState}
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for _, next := range adj[cur] {
				if !visited[next] {
					visited[next] = true
					queue = append(queue, next)
				}
			}
		}
		var unreachable []string
		for name := range g.States {
			if !visited[name] {
				unreachable = append(unreachable, name)
			}
		}
		slices.Sort(unreachable)
		if len(unreachable) > 0 {
			errs = append(errs, fmt.Sprintf("unreachable states from %q: %s", g.InitialState, strings.Join(unreachable, ", ")))
		}
	}

	if len(errs) > 0 {
		return errors.New("invalid process manager graph: " + strings.Join(errs, "; "))
	}
	return nil
}

// ValidateAgainstScenario checks that the graph's emitted dispatch codes respect
// the Scenario's allowedDispatchCodes or belong to the owning integration app.
func (g Graph) ValidateAgainstScenario(sc Scenario, ownerAppCode string) error {
	if g.ScenarioCode != sc.Code {
		return fmt.Errorf("graph scenarioCode %q does not match scenario %q", g.ScenarioCode, sc.Code)
	}
	allowed := make(map[string]bool, len(sc.AllowedDispatchCodes))
	for _, c := range sc.AllowedDispatchCodes {
		allowed[c] = true
	}
	ownerPrefix := ownerAppCode + ":"
	var bad []string
	for _, dc := range g.AllEmittedDispatchCodes() {
		if allowed[dc] || (ownerAppCode != "" && strings.HasPrefix(dc, ownerPrefix)) {
			continue
		}
		bad = append(bad, dc)
	}
	if len(bad) > 0 {
		slices.Sort(bad)
		return fmt.Errorf("dispatch codes not permitted by scenario %q or owner app %q: %s", sc.Code, ownerAppCode, strings.Join(bad, ", "))
	}
	return nil
}

// SubscribedEventTypes returns the deduplicated, sorted list of event types the graph listens to.
func (g Graph) SubscribedEventTypes() []string {
	set := make(map[string]struct{}, len(g.Triggers))
	for _, tr := range g.Triggers {
		set[tr.EventType] = struct{}{}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// AllEmittedDispatchCodes returns the deduplicated, sorted list of all dispatch job codes declared.
func (g Graph) AllEmittedDispatchCodes() []string {
	set := make(map[string]struct{})
	for _, dt := range g.DispatchTargets {
		if dt.Code != "" {
			set[dt.Code] = struct{}{}
		}
	}
	for _, tr := range g.Triggers {
		for _, dc := range tr.EmitsDispatchCodes {
			set[dc] = struct{}{}
		}
		if tr.Transition != nil {
			for _, j := range tr.Transition.Dispatch {
				set[j.Code] = struct{}{}
			}
		}
	}
	for _, b := range g.Barriers {
		for _, j := range b.Dispatch {
			set[j.Code] = struct{}{}
		}
	}
	for _, sp := range g.States {
		if sp.Timeout != nil {
			for _, j := range sp.Timeout.Dispatch {
				set[j.Code] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// DispatchTargetFor looks up a declared DispatchTargetSpec by code.
func (g Graph) DispatchTargetFor(code string) (DispatchTargetSpec, bool) {
	for _, dt := range g.DispatchTargets {
		if dt.Code == code {
			return dt, true
		}
	}
	return DispatchTargetSpec{}, false
}

// Checksum computes a deterministic SHA-256 hex digest of the canonicalized graph JSON.
func (g Graph) Checksum() (string, error) {
	b, err := json.Marshal(g)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:]), nil
}

// ExtractPath reads a dotted JSONPath ("$.a.b.c") from a parsed JSON map/value.
func ExtractPath(root any, path string) (any, bool) {
	if !strings.HasPrefix(path, "$.") {
		return nil, false
	}
	parts := strings.Split(path[2:], ".")
	cur := root
	for _, seg := range parts {
		if seg == "" {
			return nil, false
		}
		m, ok := cur.(map[string]any)
		if !ok {
			return nil, false
		}
		v, exists := m[seg]
		if !exists || v == nil {
			return nil, false
		}
		cur = v
	}
	return cur, true
}

// ExtractStringPath extracts a JSONPath value formatted as a non-empty string.
func ExtractStringPath(root any, path string) (string, bool) {
	v, ok := ExtractPath(root, path)
	if !ok {
		return "", false
	}
	switch t := v.(type) {
	case string:
		t = strings.TrimSpace(t)
		return t, t != ""
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64), true
	case json.Number:
		return t.String(), t.String() != ""
	case bool:
		return strconv.FormatBool(t), true
	default:
		return "", false
	}
}

func validateGuard(gd GuardSpec) error {
	if !strings.HasPrefix(gd.Path, "$.") {
		return fmt.Errorf("guard path %q must start with '$.'", gd.Path)
	}
	switch gd.Op {
	case "eq", "ne", "gt", "gte", "lt", "lte", "in", "exists":
		return nil
	default:
		return fmt.Errorf("unsupported guard op %q", gd.Op)
	}
}

// EvalGuards evaluates all declarative guards against the evaluation root
// (typically {"event": ..., "data": ..., "keys": ...}).
func EvalGuards(guards []GuardSpec, root map[string]any) bool {
	for _, gd := range guards {
		if !evalGuard(gd, root) {
			return false
		}
	}
	return true
}

func evalGuard(gd GuardSpec, root map[string]any) bool {
	val, exists := ExtractPath(root, gd.Path)
	switch gd.Op {
	case "exists":
		want := true
		if b, ok := gd.Value.(bool); ok {
			want = b
		}
		return exists == want
	case "eq":
		return exists && jsonEqual(val, gd.Value)
	case "ne":
		return !exists || !jsonEqual(val, gd.Value)
	case "gt", "gte", "lt", "lte":
		if !exists {
			return false
		}
		a, okA := toFloat(val)
		b, okB := toFloat(gd.Value)
		if !okA || !okB {
			return false
		}
		switch gd.Op {
		case "gt":
			return a > b
		case "gte":
			return a >= b
		case "lt":
			return a < b
		case "lte":
			return a <= b
		}
	case "in":
		if !exists {
			return false
		}
		arr, ok := gd.Value.([]any)
		if !ok {
			return false
		}
		for _, item := range arr {
			if jsonEqual(val, item) {
				return true
			}
		}
		return false
	}
	return false
}

func toFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		f, err := n.Float64()
		return f, err == nil
	default:
		return 0, false
	}
}

func jsonEqual(a, b any) bool {
	if fa, okA := toFloat(a); okA {
		if fb, okB := toFloat(b); okB {
			return fa == fb
		}
	}
	return fmt.Sprint(a) == fmt.Sprint(b)
}

var templateVarPat = regexp.MustCompile(`\$\{([a-zA-Z0-9_.-]+)\}`)

// RenderTemplate recursively substitutes "${keys.order_id}" / "${event.field}" / "${data.field}"
// tokens in strings, maps, and slices. Exact whole-string "${...}" expressions preserve native JSON types.
func RenderTemplate(tpl any, scope map[string]any) any {
	switch t := tpl.(type) {
	case string:
		// Exact single token preserves native JSON value (number/bool/object).
		if strings.HasPrefix(t, "${") && strings.HasSuffix(t, "}") && strings.Count(t, "${") == 1 {
			expr := t[2 : len(t)-1]
			if v, ok := ExtractPath(scope, "$."+expr); ok {
				return v
			}
			return ""
		}
		return templateVarPat.ReplaceAllStringFunc(t, func(m string) string {
			expr := m[2 : len(m)-1]
			if s, ok := ExtractStringPath(scope, "$."+expr); ok {
				return s
			}
			return ""
		})
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, v := range t {
			out[k] = RenderTemplate(v, scope)
		}
		return out
	case []any:
		out := make([]any, len(t))
		for i, v := range t {
			out[i] = RenderTemplate(v, scope)
		}
		return out
	default:
		return tpl
	}
}

// RenderTemplateString resolves a string template like "${keys.order_id}".
func RenderTemplateString(tpl string, scope map[string]any) string {
	v := RenderTemplate(tpl, scope)
	if v == nil {
		return ""
	}
	return fmt.Sprint(v)
}
