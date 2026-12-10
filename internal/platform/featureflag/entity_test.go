package featureflag

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/ids"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
)

func TestKeyAndEnumValidation(t *testing.T) {
	validKeys := []string{"locating.enabled", "a", "orders-api.auto_dispatch-2", strings.Repeat("a", 100)}
	for _, k := range validKeys {
		assert.True(t, IsValidKey(k), "expected valid key %q", k)
	}
	invalidKeys := []string{
		"", "UpperCase", "1starts-with-digit", "_starts-with-underscore",
		"has space", "has/slash", strings.Repeat("a", 101),
	}
	for _, k := range invalidKeys {
		assert.False(t, IsValidKey(k), "expected invalid key %q", k)
	}

	validVals := []string{"standard", "v2.0-beta_1", "VROOM", "0", strings.Repeat("a", 64)}
	for _, v := range validVals {
		assert.True(t, IsValidEnumValue(v), "expected valid enum value %q", v)
	}
	invalidVals := []string{"", "-leading-dash", "has space", "has:colon", strings.Repeat("a", 65)}
	for _, v := range invalidVals {
		assert.False(t, IsValidEnumValue(v), "expected invalid enum value %q", v)
	}
}

func TestFlagInvariants(t *testing.T) {
	appID := ids.NewApplicationID()

	// Valid BOOL flag.
	f, err := NewFlag(appID, "locating.enabled", ValueBool, nil, false)
	require.NoError(t, err)
	assert.NotEmpty(t, f.ID)
	assert.NotEmpty(t, f.Salt)
	assert.Equal(t, LifecycleRelease, f.Lifecycle)
	assert.Equal(t, GovernanceOperatorsOnly, f.Governance)
	assert.True(t, f.InCode)

	// BOOL with allowedValues rejected.
	_, err = NewFlag(appID, "bad.bool", ValueBool, []string{"yes"}, false)
	require.Error(t, err)

	// BOOL with non-bool default rejected.
	_, err = NewFlag(appID, "bad.bool.default", ValueBool, nil, "true")
	require.Error(t, err)

	// Non-BOOL / non-ENUM valueType rejected (strict BOOL & closed ENUM only).
	_, err = NewFlag(appID, "bad.type", ValueType("STRING"), nil, "hello")
	require.Error(t, err)
	_, err = NewFlag(appID, "bad.int", ValueType("INT"), nil, 42)
	require.Error(t, err)

	// Valid ENUM flag.
	ef, err := NewFlag(appID, "routing.solver", ValueEnum, []string{"standard", "vroom"}, "standard")
	require.NoError(t, err)
	assert.Equal(t, "standard", ef.OffValue())

	// ENUM with default not in allowedValues rejected.
	_, err = NewFlag(appID, "routing.solver", ValueEnum, []string{"standard", "vroom"}, "other")
	require.Error(t, err)

	// ENUM with duplicate allowedValues rejected.
	_, err = NewFlag(appID, "routing.solver", ValueEnum, []string{"standard", "standard"}, "standard")
	require.Error(t, err)

	// ENUM with empty allowedValues rejected.
	_, err = NewFlag(appID, "routing.solver", ValueEnum, nil, "standard")
	require.Error(t, err)

	// Description > 500 runes rejected.
	ef.Description = strings.Repeat("x", MaxDescriptionLength+1)
	require.Error(t, ef.Validate())
	ef.Description = strings.Repeat("x", MaxDescriptionLength)
	require.NoError(t, ef.Validate())

	// ReviewAfter validation & IsPastReview.
	ef.ReviewAfter = "not-a-date"
	require.Error(t, ef.Validate())
	ef.ReviewAfter = "2026-06-01"
	require.NoError(t, ef.Validate())
	assert.True(t, ef.IsPastReview(time.Date(2026, 6, 2, 0, 0, 0, 0, time.UTC)))
	assert.False(t, ef.IsPastReview(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)))

	// Invalid rule value rejected.
	ef.Rules = []Rule{{
		ID:      "r1",
		Clauses: []Clause{{Attribute: "tier", Op: OpEq, Values: []string{"ANCHOR"}}},
		Value:   "invalid-variant",
	}}
	require.Error(t, ef.Validate())

	// Invalid semver in clause rejected.
	ef.Rules = []Rule{{
		ID:      "r1",
		Clauses: []Clause{{Attribute: "attr.ver", Op: OpSemverGte, Values: []string{"bad-ver"}}},
		Value:   "vroom",
	}}
	require.Error(t, ef.Validate())

	// Duplicate rule IDs rejected.
	ef.Rules = []Rule{
		{ID: "dup", Clauses: []Clause{}, Value: "vroom"},
		{ID: "dup", Clauses: []Clause{}, Value: "standard"},
	}
	require.Error(t, ef.Validate())

	// Invalid rollout percent & bucketBy rejected.
	ef.Rules = []Rule{{ID: "r1", Rollout: &Rollout{Percent: 101}, Value: "vroom"}}
	require.Error(t, ef.Validate())
	ef.Rules = []Rule{{ID: "r1", Rollout: &Rollout{Percent: 50, BucketBy: "role"}, Value: "vroom"}}
	require.Error(t, ef.Validate())

	// Valid rule accepted.
	ef.Rules = []Rule{{
		ID:      "r1",
		Clauses: []Clause{{Attribute: "attr.appVersion", Op: OpSemverGte, Values: []string{"1.2.0"}}},
		Rollout: &Rollout{Percent: 25, BucketBy: "attr.site"},
		Value:   "vroom",
	}}
	require.NoError(t, ef.Validate())
}

func TestStrictEnumParsers(t *testing.T) {
	_, ok := ParseValueType("BOOL")
	assert.True(t, ok)
	_, ok = ParseValueType("ENUM")
	assert.True(t, ok)
	_, ok = ParseValueType("STRING")
	assert.False(t, ok)

	for _, lc := range []string{"RELEASE", "EXPERIMENT", "KILL_SWITCH", "PERMANENT"} {
		_, ok := ParseLifecycle(lc)
		assert.True(t, ok)
	}
	_, ok = ParseLifecycle("TEMPORARY")
	assert.False(t, ok)

	_, ok = ParseGovernance("OPERATORS_ONLY")
	assert.True(t, ok)
	_, ok = ParseGovernance("CLIENT_MANAGED")
	assert.True(t, ok)
	_, ok = ParseGovernance("OPEN")
	assert.False(t, ok)
}

func TestOnBehalfOf(t *testing.T) {
	sa := &auth.AuthContext{PrincipalType: auth.PrincipalTypeService}
	got, err := OnBehalfOf(sa, "  alice@example.com ")
	require.NoError(t, err)
	assert.Equal(t, "alice@example.com", got)

	user := &auth.AuthContext{PrincipalType: auth.PrincipalTypeUser}
	got, err = OnBehalfOf(user, "spoofed")
	require.NoError(t, err)
	assert.Empty(t, got)

	_, err = OnBehalfOf(sa, "bad\nline")
	require.Error(t, err)

	_, err = OnBehalfOf(sa, strings.Repeat("a", MaxOnBehalfOf+1))
	require.Error(t, err)
}

func TestEvaluationConformance(t *testing.T) {
	// Test core 4-step precedence, operators, semver, SHA-256 rollout, and fallback.
	appID := ids.NewApplicationID()
	f, err := NewFlag(appID, "rollout.test", ValueBool, nil, false)
	require.NoError(t, err)
	f.Salt = "salt1"
	f.Rules = []Rule{
		{ID: "pct7", Clauses: []Clause{}, Rollout: &Rollout{Percent: 7, BucketBy: "client"}, Value: true},
		{ID: "pct8", Clauses: []Clause{}, Rollout: &Rollout{Percent: 8, BucketBy: "client"}, Value: true},
	}
	res := Evaluate(f, nil, EvalContext{Client: "acme"})
	assert.Equal(t, true, res.Value)
	assert.Equal(t, ReasonGlobalRule, res.Reason)
	assert.Equal(t, "pct8", res.RuleID)

	// Load committed conformance vectors and fail loudly if missing or malformed.
	raw, err := os.ReadFile("testdata/evaluation.json")
	require.NoError(t, err)
	var suite struct {
		KeyCases []struct {
			Key   string `json:"key"`
			Valid bool   `json:"valid"`
		} `json:"keyCases"`
		EnumValueCases []struct {
			Value string `json:"value"`
			Valid bool   `json:"valid"`
		} `json:"enumValueCases"`
		EvalCases []struct {
			Name string `json:"name"`
			Flag struct {
				Key           string   `json:"key"`
				ValueType     string   `json:"valueType"`
				AllowedValues []string `json:"allowedValues"`
				DefaultValue  any      `json:"defaultValue"`
			} `json:"flag"`
			State   *SnapshotFlagState `json:"state"`
			EvalCtx EvalContext        `json:"evalCtx"`
			Expect  struct {
				Value  any        `json:"value"`
				Reason EvalReason `json:"reason"`
				RuleID string     `json:"ruleId"`
			} `json:"expect"`
		} `json:"evalCases"`
	}
	require.NoError(t, json.Unmarshal(raw, &suite))
	for _, kc := range suite.KeyCases {
		assert.Equal(t, kc.Valid, IsValidKey(kc.Key), "keyCase %q", kc.Key)
	}
	for _, ec := range suite.EnumValueCases {
		assert.Equal(t, ec.Valid, IsValidEnumValue(ec.Value), "enumValueCase %q", ec.Value)
	}
	for _, tc := range suite.EvalCases {
		t.Run(tc.Name, func(t *testing.T) {
			fl := &Flag{
				Key:           tc.Flag.Key,
				ValueType:     ValueType(tc.Flag.ValueType),
				AllowedValues: tc.Flag.AllowedValues,
				CodeDefault:   tc.Flag.DefaultValue,
			}
			got := EvaluateState(fl, tc.State, tc.EvalCtx)
			assert.Equal(t, tc.Expect.Value, got.Value)
			assert.Equal(t, tc.Expect.Reason, got.Reason)
			assert.Equal(t, tc.Expect.RuleID, got.RuleID)
		})
	}
}

func TestStrictSemverParsing(t *testing.T) {
	valid := []string{
		"0.0.0", "1.2.3", "v1.2.3", "1.0.0-0", "1.0.0-alpha.1",
		"1.0.0-01a", "1.0.0-x-y-z.--", "1.0.0+build.1", "v1.4.0-rc.1+build.9",
	}
	for _, s := range valid {
		_, ok := parseSemver(s)
		assert.True(t, ok, "expected valid semver %q", s)
	}

	invalid := []string{
		"", "v", "1.2", "1.2.3.4", "vv1.2.3",
		"01.2.3", "1.02.3", "1.2.03",
		"1.0.0-", "1.0.0+", "1.0.0-01", "1.0.0-alpha.01",
		"1.0.0-alpha..1", "1.0.0+build..1", "1.0.0-alpha_1", "1.0.0+build_1",
		"1.0.0-alpha!1", "1.0.0+a+b",
	}
	for _, s := range invalid {
		_, ok := parseSemver(s)
		assert.False(t, ok, "expected invalid semver %q", s)
	}
}

func TestWatcherTrySubscribeLimitsAndRelease(t *testing.T) {
	w := NewWatcher(nil, nil)
	w.SetLimits(3, 2)

	appA := ids.NewApplicationID()
	appB := ids.NewApplicationID()

	_, unsubA1, ok := w.TrySubscribe(appA)
	require.True(t, ok)
	_, unsubA2, ok := w.TrySubscribe(appA)
	require.True(t, ok)
	// Per-app cap (2) rejects 3rd subscriber for appA.
	_, _, ok = w.TrySubscribe(appA)
	assert.False(t, ok)

	// Another app still fits under global cap (3).
	_, unsubB1, ok := w.TrySubscribe(appB)
	require.True(t, ok)
	// Global cap (3) rejects 4th subscriber even for a fresh app.
	_, _, ok = w.TrySubscribe(ids.NewApplicationID())
	assert.False(t, ok)

	// Releasing a slot frees capacity for both per-app and global caps.
	unsubA1()
	_, unsubA3, ok := w.TrySubscribe(appA)
	require.True(t, ok)
	unsubA2()
	unsubA3()
	unsubB1()
}
