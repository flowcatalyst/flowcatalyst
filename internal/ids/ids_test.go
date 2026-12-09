package ids

import (
	"testing"

	"github.com/flowcatalyst/flowcatalyst-go/internal/tsid"
)

func TestParse(t *testing.T) {
	if id, err := ParseClientID(tsid.Generate(tsid.Client)); err != nil || id == "" {
		t.Fatalf("generated client id rejected: %v", err)
	}
	if _, err := ParseClientID(tsid.Generate(tsid.Principal)); err == nil {
		t.Fatal("principal id accepted as client id")
	}
	for _, bad := range []string{"", "clt_", "clt", "CLT_abc"} {
		if _, err := ParseClientID(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
	if _, err := ParsePrincipalID(tsid.Generate(tsid.Principal)); err != nil {
		t.Fatal(err)
	}
	if _, err := ParseApplicationID(tsid.Generate(tsid.Application)); err != nil {
		t.Fatal(err)
	}
	if id, err := ParseFeatureFlagID(tsid.Generate(tsid.FeatureFlag)); err != nil || id == "" {
		t.Fatalf("generated feature flag id rejected: %v", err)
	}
	if _, err := ParseFeatureFlagID(tsid.Generate(tsid.FeatureFlagOverride)); err == nil {
		t.Fatal("override id accepted as feature flag id")
	}
	if id, err := ParseFeatureFlagOverrideID(tsid.Generate(tsid.FeatureFlagOverride)); err != nil || id == "" {
		t.Fatalf("generated override id rejected: %v", err)
	}
	if _, err := ParseFeatureFlagOverrideID(tsid.Generate(tsid.FeatureFlag)); err == nil {
		t.Fatal("feature flag id accepted as override id")
	}
}

func TestParseSubscriptionReplayID(t *testing.T) {
	if id, err := ParseSubscriptionReplayID(NewSubscriptionReplayID().String()); err != nil || id == "" {
		t.Fatalf("generated replay id rejected: %v", err)
	}
	if _, err := ParseSubscriptionReplayID(tsid.Generate(tsid.Subscription)); err == nil {
		t.Fatal("subscription id accepted as replay id")
	}
}

func TestStrings(t *testing.T) {
	got := Strings([]ClientID{"a", "b"})
	if len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("got %v", got)
	}
}
