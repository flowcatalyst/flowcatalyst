// Package featureflag implements the platform's feature flags control plane
// (docs/contracts/flags.md): code-declared BOOL and closed-ENUM flags,
// deterministic 4-step evaluation, per-client overrides with operator locks,
// revisioned snapshots, and Postgres LISTEN/NOTIFY fan-out.
package featureflag

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// MaxDescriptionLength is the maximum rune count allowed for a flag description.
const MaxDescriptionLength = 500

// MaxOnBehalfOf is the maximum rune count allowed for X-On-Behalf-Of.
const MaxOnBehalfOf = 256

var (
	keyPattern       = regexp.MustCompile(`^[a-z][a-z0-9._-]{0,99}$`)
	enumValuePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)
)

// IsValidKey reports whether key matches ^[a-z][a-z0-9._-]{0,99}$.
func IsValidKey(key string) bool { return keyPattern.MatchString(key) }

// IsValidEnumValue reports whether v matches ^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$.
func IsValidEnumValue(v string) bool { return enumValuePattern.MatchString(v) }

// ValueType is the strict value kind of a feature flag (BOOL or closed ENUM only).
type ValueType string

const (
	ValueBool ValueType = "BOOL"
	ValueEnum ValueType = "ENUM"
)

// ParseValueType strictly parses a value type (X-06).
func ParseValueType(raw string) (ValueType, bool) {
	switch ValueType(raw) {
	case ValueBool:
		return ValueBool, true
	case ValueEnum:
		return ValueEnum, true
	}
	return "", false
}

// Lifecycle describes a flag's expected lifetime.
type Lifecycle string

const (
	LifecycleRelease    Lifecycle = "RELEASE"
	LifecycleExperiment Lifecycle = "EXPERIMENT"
	LifecycleKillSwitch Lifecycle = "KILL_SWITCH"
	LifecyclePermanent  Lifecycle = "PERMANENT"
)

// ParseLifecycle strictly parses a lifecycle (X-06).
func ParseLifecycle(raw string) (Lifecycle, bool) {
	switch Lifecycle(raw) {
	case LifecycleRelease:
		return LifecycleRelease, true
	case LifecycleExperiment:
		return LifecycleExperiment, true
	case LifecycleKillSwitch:
		return LifecycleKillSwitch, true
	case LifecyclePermanent:
		return LifecyclePermanent, true
	}
	return "", false
}

// Governance controls who may mutate per-client overrides.
type Governance string

const (
	GovernanceOperatorsOnly Governance = "OPERATORS_ONLY"
	GovernanceClientManaged Governance = "CLIENT_MANAGED"
)

// ParseGovernance strictly parses a governance value (X-06).
func ParseGovernance(raw string) (Governance, bool) {
	switch Governance(raw) {
	case GovernanceOperatorsOnly:
		return GovernanceOperatorsOnly, true
	case GovernanceClientManaged:
		return GovernanceClientManaged, true
	}
	return "", false
}

// Op is one of the 7 fixed clause operators.
type Op string

const (
	OpEq        Op = "eq"
	OpNeq       Op = "neq"
	OpIn        Op = "in"
	OpNotIn     Op = "not_in"
	OpPrefix    Op = "prefix"
	OpSemverGte Op = "semver_gte"
	OpSemverLt  Op = "semver_lt"
)

// ParseOp strictly parses a clause operator.
func ParseOp(raw string) (Op, bool) {
	switch Op(raw) {
	case OpEq:
		return OpEq, true
	case OpNeq:
		return OpNeq, true
	case OpIn:
		return OpIn, true
	case OpNotIn:
		return OpNotIn, true
	case OpPrefix:
		return OpPrefix, true
	case OpSemverGte:
		return OpSemverGte, true
	case OpSemverLt:
		return OpSemverLt, true
	}
	return "", false
}

// EvalReason explains which step of the deterministic evaluation order matched.
type EvalReason string

const (
	ReasonCodeDefault    EvalReason = "CODE_DEFAULT"
	ReasonKilled         EvalReason = "KILLED"
	ReasonClientRule     EvalReason = "CLIENT_RULE"
	ReasonClientOverride EvalReason = "CLIENT_OVERRIDE"
	ReasonGlobalRule     EvalReason = "GLOBAL_RULE"
	ReasonGlobalDefault  EvalReason = "GLOBAL_DEFAULT"
	ReasonFallbackError  EvalReason = "FALLBACK_ERROR"
)

// Clause matches one EvalContext attribute with a fixed operator.
type Clause struct {
	Attribute string   `json:"attribute"`
	Op        Op       `json:"op"`
	Values    []string `json:"values"`
}

// Validate checks a clause's attribute, operator, and values.
func (c Clause) Validate() error {
	if !isValidAttribute(c.Attribute) {
		return fmt.Errorf("invalid clause attribute %q", c.Attribute)
	}
	if _, ok := ParseOp(string(c.Op)); !ok {
		return fmt.Errorf("invalid clause operator %q", c.Op)
	}
	if len(c.Values) == 0 {
		return fmt.Errorf("clause on %q requires at least one value", c.Attribute)
	}
	if c.Op == OpSemverGte || c.Op == OpSemverLt {
		if _, ok := parseSemver(c.Values[0]); !ok {
			return fmt.Errorf("clause on %q has invalid semver %q", c.Attribute, c.Values[0])
		}
	}
	return nil
}

func isValidAttribute(attr string) bool {
	switch attr {
	case "client", "principal", "principalKind", "tier", "role":
		return true
	}
	if name, ok := strings.CutPrefix(attr, "attr."); ok {
		return len(name) > 0 && len(name) <= 64
	}
	return false
}

// Rollout enables deterministic SHA-256 percentage bucketing for a rule.
type Rollout struct {
	Percent  int    `json:"percent"`
	BucketBy string `json:"bucketBy,omitempty"`
}

// Validate checks rollout percentage bounds and bucketBy attribute.
func (r Rollout) Validate() error {
	if r.Percent < 0 || r.Percent > 100 {
		return fmt.Errorf("rollout percent %d must be between 0 and 100", r.Percent)
	}
	by := r.BucketBy
	if by == "" || by == "client" || by == "principal" {
		return nil
	}
	if name, ok := strings.CutPrefix(by, "attr."); ok && len(name) > 0 && len(name) <= 64 {
		return nil
	}
	return fmt.Errorf("invalid rollout bucketBy %q", by)
}

// Rule is one ordered targeting rule (clauses are ANDed; optional rollout percentage).
type Rule struct {
	ID      string   `json:"id"`
	Clauses []Clause `json:"clauses"`
	Rollout *Rollout `json:"rollout,omitempty"`
	Value   any      `json:"value"`
}

// Validate checks a rule against a flag's value type and allowed values.
func (r Rule) Validate(vt ValueType, allowed []string) error {
	if strings.TrimSpace(r.ID) == "" {
		return fmt.Errorf("rule id is required")
	}
	for _, c := range r.Clauses {
		if err := c.Validate(); err != nil {
			return fmt.Errorf("rule %q: %w", r.ID, err)
		}
	}
	if r.Rollout != nil {
		if err := r.Rollout.Validate(); err != nil {
			return fmt.Errorf("rule %q: %w", r.ID, err)
		}
	}
	if !IsValidValue(vt, allowed, r.Value) {
		return fmt.Errorf("rule %q: value %v is invalid for valueType %s", r.ID, r.Value, vt)
	}
	return nil
}

// ValidateRules validates an ordered slice of rules and ensures non-empty unique rule IDs.
func ValidateRules(rules []Rule, vt ValueType, allowed []string) error {
	seen := make(map[string]bool, len(rules))
	for _, r := range rules {
		if err := r.Validate(vt, allowed); err != nil {
			return err
		}
		if seen[r.ID] {
			return fmt.Errorf("duplicate rule id %q", r.ID)
		}
		seen[r.ID] = true
	}
	return nil
}

// IsValidValue reports whether v is valid for the given valueType and allowedValues.
func IsValidValue(vt ValueType, allowed []string, v any) bool {
	switch vt {
	case ValueBool:
		_, ok := v.(bool)
		return ok
	case ValueEnum:
		s, ok := v.(string)
		return ok && slices.Contains(allowed, s)
	}
	return false
}

// Flag is the aggregate root for one feature flag belonging to an application.
type Flag struct {
	ID              ids.FeatureFlagID
	ApplicationID   ids.ApplicationID
	Key             string
	ValueType       ValueType
	AllowedValues   []string
	CodeDefault     any
	Description     string
	Lifecycle       Lifecycle
	Governance      Governance
	ExposeToClient  bool
	ReviewAfter     string // optional YYYY-MM-DD
	InCode          bool
	Killed          bool
	DefaultOverride any // nil when unset
	Rules           []Rule
	Salt            string
	Version         int64
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// IDStr implements usecase.HasID.
func (f Flag) IDStr() string { return string(f.ID) }

// NewFlag builds a validated new Flag with a freshly minted ID and rollout salt.
func NewFlag(appID ids.ApplicationID, key string, vt ValueType, allowed []string, codeDefault any) (*Flag, error) {
	now := time.Now().UTC()
	f := &Flag{
		ID:            ids.NewFeatureFlagID(),
		ApplicationID: appID,
		Key:           key,
		ValueType:     vt,
		AllowedValues: nonNilStrings(allowed),
		CodeDefault:   codeDefault,
		Lifecycle:     LifecycleRelease,
		Governance:    GovernanceOperatorsOnly,
		InCode:        true,
		Rules:         []Rule{},
		Salt:          NewSalt(),
		Version:       1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
	if err := f.Validate(); err != nil {
		return nil, err
	}
	return f, nil
}

// NewSalt generates a 16-byte random hex rollout salt.
func NewSalt() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// OffValue returns the value produced when the master kill switch is active:
// false for BOOL, codeDefault for ENUM.
func (f *Flag) OffValue() any {
	if f.ValueType == ValueBool {
		return false
	}
	return f.CodeDefault
}

// IsPastReview reports whether ReviewAfter is set and strictly before now (UTC date).
func (f *Flag) IsPastReview(now time.Time) bool {
	if f.ReviewAfter == "" {
		return false
	}
	d, err := time.Parse(time.DateOnly, f.ReviewAfter)
	if err != nil {
		return false
	}
	today := time.Date(now.UTC().Year(), now.UTC().Month(), now.UTC().Day(), 0, 0, 0, 0, time.UTC)
	return d.Before(today)
}

// Validate checks every static and runtime invariant on f.
func (f *Flag) Validate() error {
	if f.ApplicationID == "" {
		return fmt.Errorf("applicationId is required")
	}
	if !IsValidKey(f.Key) {
		return fmt.Errorf("flag key %q must match ^[a-z][a-z0-9._-]{0,99}$", f.Key)
	}
	if utf8.RuneCountInString(f.Description) > MaxDescriptionLength {
		return fmt.Errorf("flag %q description exceeds %d characters", f.Key, MaxDescriptionLength)
	}
	if _, ok := ParseLifecycle(string(f.Lifecycle)); !ok {
		return fmt.Errorf("flag %q has invalid lifecycle %q", f.Key, f.Lifecycle)
	}
	if _, ok := ParseGovernance(string(f.Governance)); !ok {
		return fmt.Errorf("flag %q has invalid governance %q", f.Key, f.Governance)
	}
	if f.ReviewAfter != "" {
		if _, err := time.Parse(time.DateOnly, f.ReviewAfter); err != nil {
			return fmt.Errorf("flag %q reviewAfter %q must be YYYY-MM-DD", f.Key, f.ReviewAfter)
		}
	}
	switch f.ValueType {
	case ValueBool:
		if len(f.AllowedValues) > 0 {
			return fmt.Errorf("bool flag %q must not declare allowedValues", f.Key)
		}
		if _, ok := f.CodeDefault.(bool); !ok {
			return fmt.Errorf("bool flag %q defaultValue must be a boolean", f.Key)
		}
	case ValueEnum:
		if len(f.AllowedValues) == 0 {
			return fmt.Errorf("enum flag %q must declare at least one allowed value", f.Key)
		}
		seen := make(map[string]bool, len(f.AllowedValues))
		for _, v := range f.AllowedValues {
			if !IsValidEnumValue(v) {
				return fmt.Errorf("enum flag %q has invalid allowed value %q", f.Key, v)
			}
			if seen[v] {
				return fmt.Errorf("enum flag %q duplicates allowed value %q", f.Key, v)
			}
			seen[v] = true
		}
		s, ok := f.CodeDefault.(string)
		if !ok || !seen[s] {
			return fmt.Errorf("enum flag %q defaultValue %v must be in allowedValues", f.Key, f.CodeDefault)
		}
	default:
		return fmt.Errorf("flag %q has invalid valueType %q (must be BOOL or ENUM)", f.Key, f.ValueType)
	}
	if f.DefaultOverride != nil && !IsValidValue(f.ValueType, f.AllowedValues, f.DefaultOverride) {
		return fmt.Errorf("flag %q defaultOverride %v is invalid for valueType %s", f.Key, f.DefaultOverride, f.ValueType)
	}
	if err := ValidateRules(f.Rules, f.ValueType, f.AllowedValues); err != nil {
		return fmt.Errorf("flag %q: %w", f.Key, err)
	}
	return nil
}

// ClientOverride is one client's override for one feature flag.
type ClientOverride struct {
	ID               ids.FeatureFlagOverrideID
	FlagID           ids.FeatureFlagID
	ApplicationID    ids.ApplicationID
	ClientID         ids.ClientID
	ClientIdentifier string // populated from tnt_clients on snapshot/list reads
	ClientName       string // populated from tnt_clients on joined list reads
	Value            any    // nil when only locked/subRules are set
	SubRules         []Rule
	Locked           bool
	Version          int64
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// IDStr implements usecase.HasID.
func (o ClientOverride) IDStr() string { return string(o.ID) }

// NewClientOverride builds a new ClientOverride with a freshly minted ID.
func NewClientOverride(flag *Flag, clientID ids.ClientID) *ClientOverride {
	now := time.Now().UTC()
	return &ClientOverride{
		ID:            ids.NewFeatureFlagOverrideID(),
		FlagID:        flag.ID,
		ApplicationID: flag.ApplicationID,
		ClientID:      clientID,
		SubRules:      []Rule{},
		Version:       1,
		CreatedAt:     now,
		UpdatedAt:     now,
	}
}

// ValidateFor checks the override's value and sub-rules against flag.
func (o *ClientOverride) ValidateFor(flag *Flag) error {
	if o.ClientID == "" {
		return fmt.Errorf("clientId is required")
	}
	if o.Value != nil && !IsValidValue(flag.ValueType, flag.AllowedValues, o.Value) {
		return fmt.Errorf("override value %v is invalid for flag %q (%s)", o.Value, flag.Key, flag.ValueType)
	}
	if err := ValidateRules(o.SubRules, flag.ValueType, flag.AllowedValues); err != nil {
		return fmt.Errorf("override subRules: %w", err)
	}
	return nil
}

// OnBehalfOf reads and validates X-On-Behalf-Of. Honored only from service
// accounts; ignored from human users (same rule as platformconfig.OnBehalfOf).
func OnBehalfOf(ac *auth.AuthContext, raw string) (string, error) {
	v := strings.TrimSpace(raw)
	if v == "" || ac == nil || ac.PrincipalType != auth.PrincipalTypeService {
		return "", nil
	}
	if utf8.RuneCountInString(v) > MaxOnBehalfOf || !utf8.ValidString(v) || strings.ContainsFunc(v, unicode.IsControl) {
		return "", usecase.Validation("INVALID_ON_BEHALF_OF", "X-On-Behalf-Of is at most 256 printable characters")
	}
	return v, nil
}

// ── Deterministic 4-step evaluation (docs/contracts/flags.md §4) ───────────

// EvalContext is the explicit input to flag evaluation.
type EvalContext struct {
	Client        string            `json:"client"`
	Principal     string            `json:"principal,omitempty"`
	PrincipalKind string            `json:"principalKind,omitempty"`
	Tier          string            `json:"tier,omitempty"`
	Roles         []string          `json:"roles,omitempty"`
	Attrs         map[string]string `json:"attrs,omitempty"`
}

// EvalResult is the deterministic output of evaluating one flag.
type EvalResult struct {
	Value  any        `json:"value"`
	Reason EvalReason `json:"reason"`
	RuleID string     `json:"ruleId,omitempty"`
}

// Evaluate runs the deterministic 4-step evaluation algorithm for flag + overrides
// against evalCtx. Used by the Console UI Evaluate Simulator and tests.
func Evaluate(flag *Flag, overrides []ClientOverride, evalCtx EvalContext) EvalResult {
	ovMap := make(map[string]SnapshotClientOverride, len(overrides))
	for _, o := range overrides {
		ovMap[string(o.ClientID)] = SnapshotClientOverride{
			ClientIdentifier: o.ClientIdentifier,
			Locked:           o.Locked,
			Value:            o.Value,
			SubRules:         o.SubRules,
		}
	}
	state := &SnapshotFlagState{
		Key:             flag.Key,
		ValueType:       flag.ValueType,
		Killed:          flag.Killed,
		DefaultValue:    flag.DefaultOverride,
		Salt:            flag.Salt,
		Rules:           flag.Rules,
		ClientOverrides: ovMap,
	}
	return EvaluateState(flag, state, evalCtx)
}

// EvaluateState evaluates flag against a SnapshotFlagState (may be nil when absent
// from snapshot). Invalid runtime values never panic: they fall back to
// flag.CodeDefault with ReasonFallbackError.
func EvaluateState(flag *Flag, state *SnapshotFlagState, evalCtx EvalContext) EvalResult {
	if state == nil {
		return EvalResult{Value: flag.CodeDefault, Reason: ReasonCodeDefault}
	}
	if state.Killed {
		return EvalResult{Value: flag.OffValue(), Reason: ReasonKilled}
	}

	// Step 3: per-client override (canonical clientId OR clientIdentifier alias).
	if evalCtx.Client != "" && len(state.ClientOverrides) > 0 {
		ov, ok := lookupClientOverride(state.ClientOverrides, evalCtx.Client)
		if ok {
			for i := range ov.SubRules {
				r := &ov.SubRules[i]
				if matchRule(r, state.Salt, flag.Key, evalCtx) {
					return checkedResult(flag, r.Value, ReasonClientRule, r.ID)
				}
			}
			if ov.Value != nil {
				return checkedResult(flag, ov.Value, ReasonClientOverride, "")
			}
		}
	}

	// Step 4: global targeting rules in order.
	for i := range state.Rules {
		r := &state.Rules[i]
		if matchRule(r, state.Salt, flag.Key, evalCtx) {
			return checkedResult(flag, r.Value, ReasonGlobalRule, r.ID)
		}
	}

	// Step 5: global default override or code default.
	if state.DefaultValue != nil {
		return checkedResult(flag, state.DefaultValue, ReasonGlobalDefault, "")
	}
	return EvalResult{Value: flag.CodeDefault, Reason: ReasonCodeDefault}
}

func lookupClientOverride(m map[string]SnapshotClientOverride, clientRef string) (SnapshotClientOverride, bool) {
	if ov, ok := m[clientRef]; ok {
		return ov, true
	}
	for _, ov := range m {
		if ov.ClientIdentifier != "" && ov.ClientIdentifier == clientRef {
			return ov, true
		}
	}
	return SnapshotClientOverride{}, false
}

func checkedResult(flag *Flag, value any, reason EvalReason, ruleID string) EvalResult {
	if !IsValidValue(flag.ValueType, flag.AllowedValues, value) {
		return EvalResult{Value: flag.CodeDefault, Reason: ReasonFallbackError}
	}
	return EvalResult{Value: value, Reason: reason, RuleID: ruleID}
}

func matchRule(r *Rule, salt, flagKey string, evalCtx EvalContext) bool {
	for i := range r.Clauses {
		if !matchClause(&r.Clauses[i], evalCtx) {
			return false
		}
	}
	if r.Rollout != nil {
		return matchRollout(r.Rollout, salt, flagKey, evalCtx)
	}
	return true
}

func matchClause(c *Clause, evalCtx EvalContext) bool {
	if len(c.Values) == 0 {
		return false
	}
	if c.Attribute == "role" {
		if len(evalCtx.Roles) == 0 {
			return false
		}
		return matchSet(c.Op, evalCtx.Roles, c.Values)
	}
	v, ok := resolveSingleAttr(c.Attribute, evalCtx)
	if !ok || v == "" {
		return false // missing-attribute fail-closed rule
	}
	return matchSingle(c.Op, v, c.Values)
}

func resolveSingleAttr(attr string, evalCtx EvalContext) (string, bool) {
	switch attr {
	case "client":
		return evalCtx.Client, evalCtx.Client != ""
	case "principal":
		return evalCtx.Principal, evalCtx.Principal != ""
	case "principalKind":
		return evalCtx.PrincipalKind, evalCtx.PrincipalKind != ""
	case "tier":
		return evalCtx.Tier, evalCtx.Tier != ""
	}
	if name, ok := strings.CutPrefix(attr, "attr."); ok {
		v, exists := evalCtx.Attrs[name]
		return v, exists && v != ""
	}
	return "", false
}

func matchSingle(op Op, v string, values []string) bool {
	switch op {
	case OpEq, OpIn:
		return slices.Contains(values, v)
	case OpNeq, OpNotIn:
		return !slices.Contains(values, v)
	case OpPrefix:
		for _, p := range values {
			if p != "" && strings.HasPrefix(v, p) {
				return true
			}
		}
		return false
	case OpSemverGte:
		a, okA := parseSemver(v)
		b, okB := parseSemver(values[0])
		return okA && okB && compareSemver(a, b) >= 0
	case OpSemverLt:
		a, okA := parseSemver(v)
		b, okB := parseSemver(values[0])
		return okA && okB && compareSemver(a, b) < 0
	}
	return false
}

func matchSet(op Op, set []string, values []string) bool {
	switch op {
	case OpEq, OpIn:
		for _, r := range set {
			if slices.Contains(values, r) {
				return true
			}
		}
		return false
	case OpNeq, OpNotIn:
		for _, r := range set {
			if slices.Contains(values, r) {
				return false
			}
		}
		return true
	case OpPrefix:
		for _, r := range set {
			for _, p := range values {
				if p != "" && strings.HasPrefix(r, p) {
					return true
				}
			}
		}
		return false
	case OpSemverGte, OpSemverLt:
		return false
	}
	return false
}

func matchRollout(r *Rollout, salt, flagKey string, evalCtx EvalContext) bool {
	if r.Percent <= 0 {
		return false
	}
	if r.Percent >= 100 {
		return true
	}
	by := r.BucketBy
	if by == "" {
		by = "client"
	}
	bucketVal := ""
	switch by {
	case "client":
		bucketVal = evalCtx.Client
	case "principal":
		bucketVal = evalCtx.Principal
	default:
		if name, ok := strings.CutPrefix(by, "attr."); ok {
			bucketVal = evalCtx.Attrs[name]
		}
	}
	if bucketVal == "" {
		return false
	}
	digest := sha256.Sum256([]byte(salt + ":" + flagKey + ":" + bucketVal))
	u := binary.BigEndian.Uint64(digest[:8])
	return int(u%100) < r.Percent
}

// ── SemVer 2.0.0 §11 parser & comparator ───────────────────────────────────

type semver struct {
	major, minor, patch uint64
	prerelease          []string
}

func parseSemver(raw string) (semver, bool) {
	s := strings.TrimPrefix(raw, "v")
	if s == "" {
		return semver{}, false
	}
	if idx := strings.IndexByte(s, '+'); idx >= 0 {
		buildStr := s[idx+1:]
		if !isValidSemverIdentifiers(buildStr, false) {
			return semver{}, false
		}
		s = s[:idx]
	}
	var pre []string
	if idx := strings.IndexByte(s, '-'); idx >= 0 {
		preStr := s[idx+1:]
		if !isValidSemverIdentifiers(preStr, true) {
			return semver{}, false
		}
		pre = strings.Split(preStr, ".")
		s = s[:idx]
	}
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return semver{}, false
	}
	maj, ok1 := parseUintPart(parts[0])
	min, ok2 := parseUintPart(parts[1])
	pat, ok3 := parseUintPart(parts[2])
	if !ok1 || !ok2 || !ok3 {
		return semver{}, false
	}
	return semver{major: maj, minor: min, patch: pat, prerelease: pre}, true
}

func isValidSemverIdentifiers(raw string, rejectLeadingZeroNumeric bool) bool {
	if raw == "" {
		return false
	}
	for id := range strings.SplitSeq(raw, ".") {
		if id == "" {
			return false
		}
		allDigits := true
		for i := 0; i < len(id); i++ {
			c := id[i]
			isDigit := c >= '0' && c <= '9'
			isAlpha := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z')
			if !isDigit && !isAlpha && c != '-' {
				return false
			}
			if !isDigit {
				allDigits = false
			}
		}
		if rejectLeadingZeroNumeric && allDigits && len(id) > 1 && id[0] == '0' {
			return false
		}
	}
	return true
}

func parseUintPart(p string) (uint64, bool) {
	if p == "" {
		return 0, false
	}
	if len(p) > 1 && p[0] == '0' {
		return 0, false
	}
	for i := 0; i < len(p); i++ {
		if p[i] < '0' || p[i] > '9' {
			return 0, false
		}
	}
	v, err := strconv.ParseUint(p, 10, 64)
	return v, err == nil
}

func compareSemver(a, b semver) int {
	if a.major != b.major {
		return cmpUint(a.major, b.major)
	}
	if a.minor != b.minor {
		return cmpUint(a.minor, b.minor)
	}
	if a.patch != b.patch {
		return cmpUint(a.patch, b.patch)
	}
	aPre, bPre := len(a.prerelease) > 0, len(b.prerelease) > 0
	switch {
	case !aPre && !bPre:
		return 0
	case aPre && !bPre:
		return -1
	case !aPre && bPre:
		return 1
	}
	n := min(len(a.prerelease), len(b.prerelease))
	for i := range n {
		if a.prerelease[i] == b.prerelease[i] {
			continue
		}
		ai, aNum := parseUintPart(a.prerelease[i])
		bi, bNum := parseUintPart(b.prerelease[i])
		switch {
		case aNum && bNum:
			return cmpUint(ai, bi)
		case aNum && !bNum:
			return -1
		case !aNum && bNum:
			return 1
		default:
			if a.prerelease[i] < b.prerelease[i] {
				return -1
			}
			return 1
		}
	}
	return cmpUint(uint64(len(a.prerelease)), uint64(len(b.prerelease)))
}

func cmpUint(a, b uint64) int {
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func nonNilStrings(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return slices.Clone(in)
}
