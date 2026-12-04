package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseToolMajor(t *testing.T) {
	t.Parallel()
	for out, want := range map[string]int{
		"pg_dump (PostgreSQL) 18.1\n":             18,
		"pg_dump (PostgreSQL) 16.4 (Homebrew)\n":  16,
		"pg_restore (PostgreSQL) 19beta1\n":       19,
		"pg_dump (PostgreSQL) 17.2 (Debian 17.2)": 17,
	} {
		got, err := parseToolMajor(out)
		require.NoError(t, err, out)
		assert.Equal(t, want, got, out)
	}
	_, err := parseToolMajor("pg_dump 1.0")
	assert.Error(t, err)
}

// fakePGTool writes an executable that answers --version with version and
// fails otherwise.
func fakePGTool(t *testing.T, dir, name, version string) {
	t.Helper()
	script := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo \"" + name + " (PostgreSQL) " + version + "\"; exit 0; fi\n" +
		"echo \"" + name + ": failing on purpose\" >&2\nexit 1\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(script), 0o755)) //nolint:gosec // G306: an executable test script
}

func TestFindPGTools(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell scripts stand in for the tools")
	}
	t.Parallel()

	dir := t.TempDir()
	fakePGTool(t, dir, "pg_dump", "18.1")
	fakePGTool(t, dir, "pg_restore", "18.1")
	tools, err := findPGTools(dir)
	require.NoError(t, err)
	assert.Equal(t, 18, tools.Major)
	assert.Equal(t, filepath.Join(dir, "pg_dump"), tools.Dump)
	assert.Equal(t, filepath.Join(dir, "pg_restore"), tools.Restore)

	mixed := t.TempDir()
	fakePGTool(t, mixed, "pg_dump", "18.1")
	fakePGTool(t, mixed, "pg_restore", "17.4")
	_, err = findPGTools(mixed)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "one installation's tools")

	missing := t.TempDir()
	fakePGTool(t, missing, "pg_dump", "18.1")
	_, err = findPGTools(missing)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "pg_restore not found")
}

func TestEmbeddedVersionFor(t *testing.T) {
	t.Parallel()
	for _, major := range []string{"10", "14", "17", pinnedPGMajor()} {
		v, ok := embeddedVersionFor(major)
		require.True(t, ok, major)
		assert.Equal(t, major, majorOf(string(v)))
	}
	for _, major := range []string{"9", "99", ""} {
		_, ok := embeddedVersionFor(major)
		assert.False(t, ok, major)
	}
}

func TestConninfoAndLiteralQuoting(t *testing.T) {
	t.Parallel()
	assert.Equal(t, `host=localhost port=15432 user='postgres' sslmode=disable dbname='it\'s \\ odd'`, conninfo(15432, `it's \ odd`))
	assert.Equal(t, `'it''s'`, sqlLiteral("it's"))
}
