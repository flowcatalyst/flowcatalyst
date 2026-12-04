package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func writeSecretsForTest(t *testing.T, path string, keys []frameworkKey) string {
	t.Helper()
	var out bytes.Buffer
	require.NoError(t, writeFrameworkSecrets(&out, path, keys))
	return out.String()
}

// flatYAML reads a file the way the framework does: every leaf under its
// dotted path, nested or written dotted.
func flatYAML(t *testing.T, path string) map[string]string {
	t.Helper()
	b, err := os.ReadFile(path)
	require.NoError(t, err)
	var doc yaml.Node
	require.NoError(t, yaml.Unmarshal(b, &doc))
	got := map[string]string{}
	var walk func(prefix string, n *yaml.Node)
	walk = func(prefix string, n *yaml.Node) {
		for i := 0; i+1 < len(n.Content); i += 2 {
			k, v := n.Content[i].Value, n.Content[i+1]
			if prefix != "" {
				k = prefix + "." + k
			}
			if v.Kind == yaml.MappingNode {
				walk(k, v)
				continue
			}
			_, dup := got[k]
			require.False(t, dup, "key %s written twice", k)
			got[k] = v.Value
		}
	}
	walk("", doc.Content[0])
	return got
}

var testFrameworkKeys = []frameworkKey{
	{Path: fwKeyBaseURL, Value: "http://localhost:8080"},
	{Path: fwKeyApplication, Value: "orders"},
	{Path: fwKeyClientID, Value: "oac_testclient"},
	{Path: fwKeyClientSecret, Value: "test-client-value", Secret: true},
	{Path: fwKeySigningSecret, Value: "test-signing-value", Secret: true},
	{Path: fwKeyBearerToken, Value: "test-bearer-value", Secret: true},
	{Path: fwKeyAuthIssuer, Value: "http://localhost:8080"},
	{Path: fwKeyAuthClientID, Value: "oac_testlogin"},
	{Path: fwKeyAuthPublicURL, Value: "http://localhost:8091"},
	{Path: fwKeyDBURL, Value: "jdbc:postgresql://localhost:15432/orders"},
	{Path: fwKeyDBUsername, Value: "orders"},
	{Path: fwKeyDBPassword, Value: "test-db-value", Secret: true},
}

// A new file holds the framework's keys nested, under a header that says
// what it is, mode 0600; the output names the keys and shows no secret.
func TestWriteFrameworkSecrets_NewFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "config", "secrets.local.yaml")

	out := writeSecretsForTest(t, path, testFrameworkKeys)

	content := readFileForTest(t, path)
	assert.True(t, strings.HasPrefix(content, "# Local secrets of this application"), content)
	assert.Contains(t, content, "flowcatalyst:\n  base-url: http://localhost:8080\n  application: orders\n")
	assert.Contains(t, content, "  receivers:\n    signing-secret: test-signing-value\n    bearer-token: test-bearer-value\n")
	assert.Contains(t, content, "database:\n  instances:\n    main:\n      url: jdbc:postgresql://localhost:15432/orders\n")
	want := map[string]string{}
	for _, k := range testFrameworkKeys {
		want[k.Path] = k.Value
	}
	assert.Equal(t, want, flatYAML(t, path))

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	assert.Contains(t, out, "created")
	assert.Contains(t, out, fwKeyClientSecret+" (secret, not shown)")
	assert.Contains(t, out, fwKeyDBURL+": jdbc:postgresql://localhost:15432/orders")
	for _, k := range testFrameworkKeys {
		if k.Secret {
			assert.NotContains(t, out, k.Value, "a secret was printed")
		}
	}

	// The same keys again change nothing.
	assert.Contains(t, writeSecretsForTest(t, path, testFrameworkKeys), "already current")
}

// The developer's keys, comments and order stay; a key written dotted is
// rewritten where it is, never added a second time; a replaced secret keeps
// its old value in a comment above it; the mode becomes 0600.
func TestWriteFrameworkSecrets_MergesIntoExistingFile(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "secrets.local.yaml")
	existing := "# my notes\n" +
		"http-clients:\n  instances:\n    notifier:\n      key: mine # the notifier's\n" +
		"flowcatalyst.receivers.signing-secret: set-by-hand\n" +
		"flowcatalyst:\n  client-secret: \"\"\n" +
		"database:\n  instances:\n    main:\n      pool: { max: 3 }\n"
	require.NoError(t, os.WriteFile(path, []byte(existing), 0o644))

	out := writeSecretsForTest(t, path, testFrameworkKeys)

	content := readFileForTest(t, path)
	assert.True(t, strings.HasPrefix(content, "# my notes\n"), content)
	assert.Contains(t, content, "key: mine # the notifier's")
	assert.Contains(t, content, yamlReplacedPrefix+"set-by-hand\nflowcatalyst.receivers.signing-secret: test-signing-value\n")
	got := flatYAML(t, path)
	assert.Equal(t, "mine", got["http-clients.instances.notifier.key"])
	assert.Equal(t, "3", got["database.instances.main.pool.max"])
	assert.Equal(t, "test-signing-value", got[fwKeySigningSecret])
	assert.Equal(t, "test-client-value", got[fwKeyClientSecret], "an empty value is replaced without a comment")
	assert.NotContains(t, content, yamlReplacedPrefix+"\n")
	assert.Equal(t, "test-db-value", readFrameworkSecret(path, fwKeyDBPassword))
	assert.Equal(t, "test-signing-value", readFrameworkSecret(path, fwKeySigningSecret))
	assert.Contains(t, out, fwKeySigningSecret+" replaced")
	assert.NotContains(t, out, "set-by-hand")

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())

	// A second replacement keeps only the latest old value.
	keys := append([]frameworkKey(nil), testFrameworkKeys...)
	keys[4].Value = "test-signing-value-2"
	writeSecretsForTest(t, path, keys)
	content = readFileForTest(t, path)
	assert.Equal(t, 1, strings.Count(content, yamlReplacedPrefix))
	assert.Contains(t, content, yamlReplacedPrefix+"test-signing-value\n")
}

func TestWriteFrameworkSecrets_RefusesWhatItCannotMerge(t *testing.T) {
	t.Parallel()
	for name, content := range map[string]string{
		"not YAML":           "flowcatalyst: [\n",
		"not a mapping":      "- a\n- b\n",
		"a value in the way": "flowcatalyst: on\n",
		"a mapping as leaf":  "auth:\n  issuer:\n    x: y\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			path := filepath.Join(t.TempDir(), "secrets.local.yaml")
			require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
			var out bytes.Buffer
			err := writeFrameworkSecrets(&out, path, testFrameworkKeys)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "nothing was written")
			assert.Equal(t, content, readFileForTest(t, path))
		})
	}
}

func TestReadFrameworkSecret_MissingIsEmpty(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	assert.Empty(t, readFrameworkSecret(filepath.Join(dir, "none.yaml"), fwKeyDBPassword))
	path := filepath.Join(dir, "s.yaml")
	require.NoError(t, os.WriteFile(path, []byte("database:\n  instances:\n    main:\n      password:\n"), 0o600))
	assert.Empty(t, readFrameworkSecret(path, fwKeyDBPassword))
}

func TestAppDatabaseName(t *testing.T) {
	t.Parallel()
	for code, want := range map[string]string{"orders": "orders", "order-intake": "order_intake", "a1-b2": "a1_b2"} {
		got, err := appDatabaseName(code)
		require.NoError(t, err, code)
		assert.Equal(t, want, got)
	}
	for _, code := range []string{"flowcatalyst", "postgres", "template0", "template1", "pg-stat", "1abc", "", strings.Repeat("a", 64)} {
		_, err := appDatabaseName(code)
		assert.Error(t, err, code)
	}
}

func TestCheckFrameworkCode(t *testing.T) {
	t.Parallel()
	require.NoError(t, checkFrameworkCode("order-intake"))
	for _, code := range []string{"order_intake", "Orders", "1orders", ""} {
		assert.Error(t, checkFrameworkCode(code), code)
	}
}

func TestCheckAppOrigin(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]string{
		"http://localhost:8091":    "http://localhost:8091",
		"http://localhost:8091/":   "http://localhost:8091",
		"https://app.example.test": "https://app.example.test",
	} {
		got, err := checkAppOrigin(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, got)
	}
	for _, raw := range []string{"localhost:8091", "ftp://localhost", "http://localhost:8091/app", "http://localhost?x=1", "http://localhost#f", "http://u:p@localhost", ""} {
		_, err := checkAppOrigin(raw)
		assert.Error(t, err, raw)
	}
}

// The ignore check against real repositories: ignored passes, not ignored
// and tracked are refused (naming the fix), no repository is a warning.
func TestCheckSecretsIgnored(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git not on PATH")
	}
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE"} {
		t.Setenv(k, "") // gitEnv drops them; make sure a hook's value cannot leak in
	}
	git := func(dir string, args ...string) {
		t.Helper()
		c := exec.Command(gitBin, append([]string{"-C", dir}, args...)...)
		c.Env = append(gitEnv(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null")
		b, err := c.CombinedOutput()
		require.NoError(t, err, string(b))
	}
	repo := func(t *testing.T, gitignore string) string {
		dir := t.TempDir()
		git(dir, "init", "-q")
		if gitignore != "" {
			require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(gitignore), 0o600))
		}
		return dir
	}

	t.Run("ignored", func(t *testing.T) {
		warning, err := checkSecretsIgnored(repo(t, "config/secrets.local.yaml\n"))
		require.NoError(t, err)
		assert.Empty(t, warning)
	})
	t.Run("not ignored", func(t *testing.T) {
		_, err := checkSecretsIgnored(repo(t, "bin/\n"))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not git-ignored")
		assert.Contains(t, err.Error(), "nothing was created")
	})
	t.Run("tracked", func(t *testing.T) {
		dir := repo(t, "")
		require.NoError(t, os.MkdirAll(filepath.Join(dir, "config"), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "config", "secrets.local.yaml"), []byte("a: b\n"), 0o600))
		git(dir, "add", "config/secrets.local.yaml")
		require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("config/secrets.local.yaml\n"), 0o600))
		_, err := checkSecretsIgnored(dir)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "is tracked by git")
	})
	t.Run("no repository", func(t *testing.T) {
		dir := t.TempDir()
		t.Setenv("GIT_CEILING_DIRECTORIES", filepath.Dir(dir))
		warning, err := checkSecretsIgnored(dir)
		require.NoError(t, err)
		assert.Contains(t, warning, "not in a git repository")
	})
	t.Run("no directory", func(t *testing.T) {
		_, err := checkSecretsIgnored(filepath.Join(t.TempDir(), "missing"))
		require.Error(t, err)
	})
}
