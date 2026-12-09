package server

import (
	"strings"
	"testing"
)

func TestLoadEnvCfg_ExportSigningVars(t *testing.T) {
	t.Setenv("FC_EXPORT_SIGNING_KEY_PATH", "/etc/fc/export-ed25519.pem")
	t.Setenv("FC_EXPORT_SIGNING_KEY_ID", "exp-ed-2026")
	t.Setenv("FC_EXPORT_SIGNING_MLDSA_KEY_PATH", "/etc/fc/export-mldsa65.pem")
	t.Setenv("FC_EXPORT_SIGNING_MLDSA_KEY_ID", "exp-pq-2026")
	t.Setenv("FC_EXPORT_SIGNING_PREVIOUS_JWKS_PATH", "/etc/fc/export-prev.jwks.json")

	cfg := LoadEnv()
	if cfg.ExportSigningKeyPath != "/etc/fc/export-ed25519.pem" {
		t.Fatalf("ExportSigningKeyPath = %q", cfg.ExportSigningKeyPath)
	}
	if cfg.ExportSigningKeyID != "exp-ed-2026" {
		t.Fatalf("ExportSigningKeyID = %q", cfg.ExportSigningKeyID)
	}
	if cfg.ExportSigningMLDSAKeyPath != "/etc/fc/export-mldsa65.pem" {
		t.Fatalf("ExportSigningMLDSAKeyPath = %q", cfg.ExportSigningMLDSAKeyPath)
	}
	if cfg.ExportSigningMLDSAKeyID != "exp-pq-2026" {
		t.Fatalf("ExportSigningMLDSAKeyID = %q", cfg.ExportSigningMLDSAKeyID)
	}
	if cfg.ExportSigningPreviousJWKSPath != "/etc/fc/export-prev.jwks.json" {
		t.Fatalf("ExportSigningPreviousJWKSPath = %q", cfg.ExportSigningPreviousJWKSPath)
	}
}

func TestWellKnownFileSigningKeysMountedOutsideAuthGroup(t *testing.T) {
	publicSrc := string(readServerFile(t, "wire_public.go"))
	authSrc := string(readServerFile(t, "wire_routes.go"))
	if !strings.Contains(publicSrc, "WellKnownKeysPath") {
		t.Fatalf("expected wire_public.go to mount WellKnownKeysPath outside bearer auth")
	}
	if strings.Contains(authSrc, "WellKnownKeysPath") {
		t.Fatalf("WellKnownKeysPath must not be mounted inside authenticated wire_routes.go")
	}
}
