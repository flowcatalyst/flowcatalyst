package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.yaml.in/yaml/v3"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	appops "github.com/flowcatalyst/flowcatalyst-go/internal/platform/application/operations"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/platformsink"
	"github.com/flowcatalyst/go-sdk/usecase"
	"github.com/flowcatalyst/go-sdk/usecasepgx"
)

// `fcdev init --framework`: an application built on the FlowCatalyst framework
// reads its settings from config/*.yaml, the environment and, when APP_ENV is
// local or test, config/secrets.local.yaml; never from .env. This file holds
// what init does for it (docs/fcdev-apps-spec.md): the framework's keys in
// that file, a login client for the application's local origin, and a
// database and role of the application's own beside the platform's.

// secretsLocalRel is the framework's local secrets file, relative to the
// application's root.
const secretsLocalRel = "config/secrets.local.yaml"

// The framework's keys init writes (framework repository: go/flowcatalyst/
// settings.go, go/auth/module.go, go/database/database.go).
const (
	fwKeyBaseURL       = "flowcatalyst.base-url"
	fwKeyApplication   = "flowcatalyst.application"
	fwKeyClientID      = "flowcatalyst.client-id"
	fwKeyClientSecret  = "flowcatalyst.client-secret"
	fwKeySigningSecret = "flowcatalyst.receivers.signing-secret"
	fwKeyBearerToken   = "flowcatalyst.receivers.bearer-token"
	fwKeyAuthIssuer    = "auth.issuer"
	fwKeyAuthClientID  = "auth.client-id"
	fwKeyAuthPublicURL = "auth.public-base-url"
	fwKeyDBURL         = "database.instances.main.url"
	fwKeyDBUsername    = "database.instances.main.username"
	fwKeyDBPassword    = "database.instances.main.password"
)

// frameworkLoginCallbackPath is the framework's fixed sign-in callback path:
// its redirect URI is {auth.public-base-url}/auth/callback.
const frameworkLoginCallbackPath = "/auth/callback"

// frameworkCodePattern is the framework's rule for flowcatalyst.application;
// the platform alone also allows '_'.
var frameworkCodePattern = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// appDatabaseNamePattern is a PostgreSQL identifier that needs no quoting.
var appDatabaseNamePattern = regexp.MustCompile(`^[a-z][a-z0-9_]*$`)

// frameworkInit is what `fcdev init --framework` does for one application.
type frameworkInit struct {
	app *application.Application
	// provisioned is the service account just made, with its once-shown
	// secrets; nil for an application that already existed.
	provisioned *appops.ProvisionServiceAccountResult
	// regenerate: --regenerate-signing-secret, for an existing application.
	regenerate     bool
	embeddedDBPath string
	root           string
	apiBaseURL     string
	appOrigin      string // checked by checkAppOrigin
	appDB          bool
}

// initFrameworkApp provisions the login client and the database and writes
// the framework's keys. When a step fails after the service account was made,
// the keys gathered so far (its once-shown secrets) are still written.
func initFrameworkApp(ctx context.Context, out io.Writer, pool *pgxpool.Pool, in frameworkInit) error {
	path := filepath.Join(in.root, secretsLocalRel)
	app := in.app
	keys := []frameworkKey{
		{Path: fwKeyBaseURL, Value: in.apiBaseURL},
		{Path: fwKeyApplication, Value: app.Code},
	}
	if p := in.provisioned; p != nil {
		keys = append(keys,
			frameworkKey{Path: fwKeyClientID, Value: p.OAuthClientID},
			frameworkKey{Path: fwKeyClientSecret, Value: p.OAuthClientSecret, Secret: true},
			frameworkKey{Path: fwKeySigningSecret, Value: p.SigningSecret, Secret: true},
			frameworkKey{Path: fwKeyBearerToken, Value: p.AuthToken, Secret: true})
	} else {
		cid, err := serviceAccountClientID(ctx, pool, app)
		if err != nil {
			return err
		}
		if cid != "" {
			keys = append(keys, frameworkKey{Path: fwKeyClientID, Value: cid})
		}
		if in.regenerate {
			secret, err := regenerateSigningSecret(ctx, out, pool, app, in.embeddedDBPath, path)
			if err != nil {
				return err
			}
			keys = append(keys, frameworkKey{Path: fwKeySigningSecret, Value: secret, Secret: true})
		}
	}
	// failed writes what is gathered before returning err, so a secret shown
	// once is not lost with it.
	failed := func(err error) error {
		if werr := writeFrameworkSecrets(out, path, keys); werr != nil {
			return errors.Join(err, fmt.Errorf("write %s: %w", path, werr))
		}
		return err
	}

	actor, err := bootstrapActor(ctx, pool)
	if err != nil {
		return failed(err)
	}
	redirect := in.appOrigin + frameworkLoginCallbackPath
	loginID, reused, err := ensureLoginClient(ctx, pool, app, redirect, usecase.NewExecutionContext(actor))
	if err != nil {
		return failed(err)
	}
	if reused {
		_, _ = fmt.Fprintf(out, "  → login client %s reused (PUBLIC, redirect URI %s)\n", loginID, redirect)
	} else {
		_, _ = fmt.Fprintf(out, "  → login client %s provisioned (PUBLIC, redirect URI %s)\n", loginID, redirect)
	}
	keys = append(keys,
		frameworkKey{Path: fwKeyAuthIssuer, Value: in.apiBaseURL},
		frameworkKey{Path: fwKeyAuthClientID, Value: loginID},
		frameworkKey{Path: fwKeyAuthPublicURL, Value: in.appOrigin})

	if in.appDB {
		name, err := appDatabaseName(app.Code)
		if err != nil {
			return failed(err)
		}
		db, err := ensureAppDatabase(ctx, pool, name, readFrameworkSecret(path, fwKeyDBPassword))
		if err != nil {
			return failed(err)
		}
		switch {
		case db.RoleCreated:
			_, _ = fmt.Fprintf(out, "  → role %s created\n", name)
		case db.PasswordSet:
			_, _ = fmt.Fprintf(out, "  → role %s exists; its password was set anew (the file's did not log in)\n", name)
		default:
			_, _ = fmt.Fprintf(out, "  → role %s exists and the file's password logs in\n", name)
		}
		if db.DBCreated {
			_, _ = fmt.Fprintf(out, "  → database %s created, owned by %s\n", name, name)
		} else {
			_, _ = fmt.Fprintf(out, "  → database %s exists\n", name)
		}
		if db.Owner != "" {
			_, _ = fmt.Fprintf(out, "warning: database %s is owned by %s, not by role %s: the application may lack the rights it needs there\n", name, db.Owner, name)
		}
		keys = append(keys,
			frameworkKey{Path: fwKeyDBURL, Value: db.URL},
			frameworkKey{Path: fwKeyDBUsername, Value: db.Username},
			frameworkKey{Path: fwKeyDBPassword, Value: db.Password, Secret: true})
	}

	if err := writeFrameworkSecrets(out, path, keys); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}

	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintf(out, "✓ Application %q is ready for the framework.\n", app.Code)
	_, _ = fmt.Fprintf(out, "  Its keys are in %s, read only when APP_ENV is local or test.\n", path)
	_, _ = fmt.Fprintln(out, "  Switch the platform on in the application (flowcatalyst.enabled: true, or FLOWCATALYST_ENABLED=true);")
	_, _ = fmt.Fprintln(out, "  fcdev does not write that key.")
	var missing []string
	for _, k := range []string{fwKeyClientSecret, fwKeySigningSecret, fwKeyBearerToken} {
		if readFrameworkSecret(path, k) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		_, _ = fmt.Fprintf(out, "\n  Still missing: %s.\n", strings.Join(missing, ", "))
		_, _ = fmt.Fprintln(out, "  The platform shows a service account's secrets only when it creates them:")
		_, _ = fmt.Fprintf(out, "    - the signing secret: fcdev init --framework --code %s --app-url %s --regenerate-signing-secret\n", app.Code, in.appOrigin)
		_, _ = fmt.Fprintln(out, "    - the client secret: rotate it on the console's OAuth Clients page and set "+fwKeyClientSecret)
		_, _ = fmt.Fprintln(out, "    - the bearer token: regenerate the service account's token on the console and set "+fwKeyBearerToken)
	}
	return nil
}

// frameworkKey is one key written to secrets.local.yaml.
type frameworkKey struct {
	Path   string // dotted, as the framework names it
	Value  string
	Secret bool
}

// checkFrameworkCode refuses an application code the framework would refuse.
func checkFrameworkCode(code string) error {
	if !frameworkCodePattern.MatchString(code) {
		return fmt.Errorf("application code %q cannot be used with --framework: the framework's flowcatalyst.application must match [a-z][a-z0-9-]*", code)
	}
	return nil
}

// checkAppOrigin accepts what the framework accepts for auth.public-base-url:
// an http or https origin with no path, query or fragment.
func checkAppOrigin(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
		(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return "", fmt.Errorf("--app-url %q must be the application's origin, such as http://localhost:8091 (http or https, no path, query or fragment)", raw)
	}
	return u.Scheme + "://" + u.Host, nil
}

// appDatabaseName is the database and role name of an application: its code
// with '-' as '_' (an identifier that needs no quoting). The platform's
// database and the server's own are refused.
func appDatabaseName(code string) (string, error) {
	name := strings.ReplaceAll(code, "-", "_")
	switch {
	case !appDatabaseNamePattern.MatchString(name):
		return "", fmt.Errorf("application code %q does not make a database name", code)
	case len(name) > 63:
		return "", fmt.Errorf("application code %q is longer than a PostgreSQL name (63 bytes); use --no-app-db and set %s yourself", code, fwKeyDBURL)
	case strings.HasPrefix(name, "pg_"):
		return "", fmt.Errorf("application code %q would make a role starting with pg_, which PostgreSQL reserves; use --no-app-db", code)
	case slices.Contains([]string{"flowcatalyst", "postgres", "template0", "template1"}, name):
		return "", fmt.Errorf("application code %q would use the server's own database %q; the application's database must be its own. Use --no-app-db", code, name)
	}
	return name, nil
}

// checkSecretsIgnored asks git whether root's config/secrets.local.yaml is
// ignored, before anything is created. Not ignored or tracked: an error that
// says what to do. No repository, or no git: a warning (nothing to ask).
func checkSecretsIgnored(root string) (warning string, err error) {
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return "", fmt.Errorf("--root %q is not a directory (the application's repository root)", root)
	}
	gitBin, err := exec.LookPath("git")
	if err != nil {
		return fmt.Sprintf("git not found: could not check that %s is git-ignored; make sure it is never committed", secretsLocalRel), nil
	}
	run := func(args ...string) error {
		c := exec.Command(gitBin, append([]string{"-C", root}, args...)...) //nolint:gosec // G204: git from PATH, fixed arguments and the --root directory
		c.Env = gitEnv()
		return c.Run()
	}
	err = run("check-ignore", "-q", "--", secretsLocalRel)
	if err == nil {
		return "", nil
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return fmt.Sprintf("%s is not in a git repository: could not check that %s is git-ignored; make sure it is never committed", root, secretsLocalRel), nil
	}
	if run("ls-files", "--error-unmatch", "--", secretsLocalRel) == nil {
		return "", fmt.Errorf("%s is tracked by git in %s; init writes secrets to it and refuses. "+
			"Remove it from the index (git rm --cached %s), add it to .gitignore, and run init again; nothing was created",
			secretsLocalRel, root, secretsLocalRel)
	}
	return "", fmt.Errorf("%s is not git-ignored in %s; init writes secrets to it and refuses. "+
		"Add the line %q to .gitignore and run init again; nothing was created", secretsLocalRel, root, secretsLocalRel)
}

// gitEnv is the environment without the variables that would point git at
// another repository than the one --root names (a git hook sets them).
func gitEnv() []string {
	env := make([]string, 0, len(os.Environ()))
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_COMMON_DIR", "GIT_OBJECT_DIRECTORY":
			continue
		}
		env = append(env, kv)
	}
	return env
}

// ─── The login client ──────────────────────────────────────────────────

// ensureLoginClient returns the id of the application's PUBLIC login client
// for redirectURI, made through the same use case as the console when there
// is none. A client id is not secret, so reusing one loses nothing.
func ensureLoginClient(ctx context.Context, pool *pgxpool.Pool, app *application.Application, redirectURI string, ec usecase.ExecutionContext) (clientID string, reused bool, err error) {
	oauth := auth.NewRepository(pool).OAuthClients
	all, err := oauth.FindAll(ctx)
	if err != nil {
		return "", false, fmt.Errorf("list OAuth clients: %w", err)
	}
	for _, c := range all {
		if c.Active && c.ClientType == auth.OAuthClientPublic &&
			slices.Contains(c.ApplicationIDs, string(app.ID)) &&
			slices.Contains(c.GrantTypes, "authorization_code") &&
			slices.Contains(c.RedirectURIs, redirectURI) {
			return c.ClientID, true, nil
		}
	}
	res, err := appops.ProvisionLoginClient(ctx, usecasepgx.New(pool, platformsink.New()), application.NewRepository(pool), oauth,
		appops.ProvisionLoginClientCommand{ApplicationID: string(app.ID), ClientType: "PUBLIC", RedirectURIs: []string{redirectURI}}, ec)
	if err != nil {
		return "", false, fmt.Errorf("provision login client: %w", err)
	}
	return res.ClientID, false, nil
}

// serviceAccountClientID is the OAuth client id (not secret) of the
// application's service account, "" when it has none.
func serviceAccountClientID(ctx context.Context, pool *pgxpool.Pool, app *application.Application) (string, error) {
	if app.ServiceAccountID == nil || *app.ServiceAccountID == "" {
		return "", nil
	}
	clients, err := auth.NewRepository(pool).OAuthClients.FindByPrincipalID(ctx, *app.ServiceAccountID)
	if err != nil {
		return "", fmt.Errorf("find the service account's OAuth client: %w", err)
	}
	for _, c := range clients {
		if c.Active && slices.Contains(c.GrantTypes, "client_credentials") {
			return c.ClientID, nil
		}
	}
	return "", nil
}

// ─── The application's database ────────────────────────────────────────

// appDatabase is the application's database on the platform's server.
type appDatabase struct {
	URL, Username, Password string
	RoleCreated, DBCreated  bool
	// PasswordSet: the role's password was set now (a new role, or one whose
	// password from the file no longer logs in).
	PasswordSet bool
	// Owner is the database's owner when it existed and is not the role.
	Owner string
}

// ensureAppDatabase makes the role and database name on the server pool is
// connected to (as a role that may create roles and databases), when missing.
// filePassword is the one already in the application's file: kept when it
// still logs in as the role, else a new one is set.
func ensureAppDatabase(ctx context.Context, pool *pgxpool.Pool, name, filePassword string) (appDatabase, error) {
	cc := pool.Config().ConnConfig
	res := appDatabase{
		URL:      "jdbc:postgresql://" + net.JoinHostPort(cc.Host, strconv.Itoa(int(cc.Port))) + "/" + name,
		Username: name,
	}
	ident := pgx.Identifier{name}.Sanitize()

	var roleExists bool
	if err := pool.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM pg_roles WHERE rolname = $1)`, name).Scan(&roleExists); err != nil {
		return res, fmt.Errorf("look up role %s: %w", name, err)
	}
	if !roleExists {
		pw, err := generateSecret()
		if err != nil {
			return res, err
		}
		// The password is base64url (no quote can occur in it); a statement
		// cannot take it as a parameter.
		if _, err := pool.Exec(ctx, `CREATE ROLE `+ident+` LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE NOREPLICATION PASSWORD '`+pw+`'`); err != nil {
			return res, fmt.Errorf("create role %s (fcdev connects as a role that may not create roles? use --no-app-db): %w", name, err)
		}
		res.RoleCreated, res.PasswordSet, res.Password = true, true, pw
	}

	var owner string
	err := pool.QueryRow(ctx, `SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = $1`, name).Scan(&owner)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		if _, err := pool.Exec(ctx, `CREATE DATABASE `+ident+` OWNER `+ident); err != nil {
			return res, fmt.Errorf("create database %s: %w", name, err)
		}
		res.DBCreated = true
	case err != nil:
		return res, fmt.Errorf("look up database %s: %w", name, err)
	case owner != name:
		res.Owner = owner
	}

	if res.PasswordSet {
		return res, nil
	}
	if filePassword != "" && canLogIn(ctx, cc, name, filePassword) {
		res.Password = filePassword
		return res, nil
	}
	pw, err := generateSecret()
	if err != nil {
		return res, err
	}
	if _, err := pool.Exec(ctx, `ALTER ROLE `+ident+` WITH LOGIN PASSWORD '`+pw+`'`); err != nil {
		return res, fmt.Errorf("set the password of role %s: %w", name, err)
	}
	res.PasswordSet, res.Password = true, pw
	return res, nil
}

// canLogIn reports whether role logs in to its database with password.
func canLogIn(ctx context.Context, server *pgx.ConnConfig, role, password string) bool {
	cfg := server.Copy()
	cfg.User, cfg.Password, cfg.Database = role, password, role
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return false
	}
	_ = conn.Close(ctx)
	return true
}

// ─── config/secrets.local.yaml ─────────────────────────────────────────

const secretsLocalHeader = "# Local secrets of this application, read by the FlowCatalyst framework only when APP_ENV is\n" +
	"# local or test. Written by `fcdev init --framework`. Never commit this file."

// yamlReplacedPrefix starts the comment that keeps a replaced secret, as the
// .env writer's envReplacedPrefix does.
const yamlReplacedPrefix = "# replaced by fcdev init: "

// readFrameworkSecret is the value of key in the file at path ("" when the
// file or the key is missing, or the file does not parse).
func readFrameworkSecret(path, key string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	var doc yaml.Node
	if yaml.Unmarshal(b, &doc) != nil || doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return ""
	}
	if _, v := lookupYAMLPath(doc.Content[0], strings.Split(key, ".")); v != nil && v.Kind == yaml.ScalarNode && v.Tag != "!!null" {
		return v.Value
	}
	return ""
}

// writeFrameworkSecrets merges keys into the YAML file at path, nested as the
// framework's examples are. Other keys, comments and order stay; a key held
// as one dotted key is rewritten where it is. A secret whose old, non-empty
// value differs keeps it in a comment above the key. The file is mode 0600.
// Only key names are printed, never a secret's value.
func writeFrameworkSecrets(out io.Writer, path string, keys []frameworkKey) error {
	original, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	doc := yaml.Node{Kind: yaml.DocumentNode, HeadComment: secretsLocalHeader}
	if len(bytes.TrimSpace(original)) > 0 {
		doc = yaml.Node{}
		if err := yaml.Unmarshal(original, &doc); err != nil {
			return fmt.Errorf("%s is not valid YAML, nothing was written: %w", path, err)
		}
	}
	if len(doc.Content) == 0 {
		doc.Content = []*yaml.Node{{Kind: yaml.MappingNode, Tag: "!!map"}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return fmt.Errorf("%s: the top level must be a mapping, nothing was written", path)
	}

	var replaced []string
	for _, k := range keys {
		keyNode, valNode, err := ensureYAMLPath(root, strings.Split(k.Path, "."))
		if err != nil {
			return fmt.Errorf("%s: %w; nothing was written", path, err)
		}
		if valNode.Kind == yaml.ScalarNode && valNode.Tag != "!!null" && k.Secret && valNode.Value != "" && valNode.Value != k.Value {
			keyNode.HeadComment = withReplacedComment(keyNode.HeadComment, valNode.Value)
			replaced = append(replaced, k.Path)
		}
		*valNode = yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: k.Value, LineComment: valNode.LineComment}
	}

	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if bytes.Equal(buf.Bytes(), original) {
		_, _ = fmt.Fprintf(out, "  → %s already current, no update needed\n", path)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil { //nolint:gosec // G301: the application's config directory, as git checks it out
		return err
	}
	if err := os.WriteFile(path, buf.Bytes(), 0o600); err != nil { //nolint:gosec // G703: path is <--root>/config/secrets.local.yaml
		return err
	}
	// WriteFile keeps an existing file's mode: a secrets file is the owner's only.
	if err := os.Chmod(path, 0o600); err != nil {
		return err
	}
	action := "updated"
	if len(original) == 0 {
		action = "created"
	}
	_, _ = fmt.Fprintf(out, "  → %s %s:\n", path, action)
	for _, k := range keys {
		if k.Secret {
			_, _ = fmt.Fprintf(out, "      %s (secret, not shown)\n", k.Path)
		} else {
			_, _ = fmt.Fprintf(out, "      %s: %s\n", k.Path, k.Value)
		}
	}
	for _, p := range replaced {
		_, _ = fmt.Fprintf(out, "  → %s replaced; its previous value is kept in the comment line above it\n", p)
	}
	return nil
}

// withReplacedComment is a head comment with old kept on one line of its own,
// in place of an earlier such line.
func withReplacedComment(head, old string) string {
	var lines []string
	for line := range strings.SplitSeq(head, "\n") {
		if line != "" && !strings.HasPrefix(line, yamlReplacedPrefix) {
			lines = append(lines, line)
		}
	}
	return strings.Join(append(lines, yamlReplacedPrefix+old), "\n")
}

// lookupYAMLPath finds the key and value nodes of path under mapping m,
// matching a key written nested, dotted, or partly both.
func lookupYAMLPath(m *yaml.Node, path []string) (key, val *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		k, v := m.Content[i], m.Content[i+1]
		for j := len(path); j >= 1; j-- {
			if k.Value != strings.Join(path[:j], ".") {
				continue
			}
			if j == len(path) {
				return k, v
			}
			if v.Kind == yaml.MappingNode {
				if kk, vv := lookupYAMLPath(v, path[j:]); kk != nil {
					return kk, vv
				}
			}
		}
	}
	return nil, nil
}

// ensureYAMLPath is lookupYAMLPath, creating the missing part of path as
// nested mappings under the first segment that exists.
func ensureYAMLPath(m *yaml.Node, path []string) (key, val *yaml.Node, err error) {
	if k, v := lookupYAMLPath(m, path); k != nil {
		if v.Kind != yaml.ScalarNode {
			return nil, nil, fmt.Errorf("%s is not a single value", strings.Join(path, "."))
		}
		return k, v, nil
	}
	if len(path) > 1 {
		for i := 0; i+1 < len(m.Content); i += 2 {
			k, v := m.Content[i], m.Content[i+1]
			if k.Value != path[0] {
				continue
			}
			if v.Kind == yaml.ScalarNode && (v.Tag == "!!null" || v.Value == "") {
				*v = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map", LineComment: v.LineComment}
			}
			if v.Kind != yaml.MappingNode {
				return nil, nil, fmt.Errorf("%s holds a value where %s needs a mapping", path[0], strings.Join(path, "."))
			}
			return ensureYAMLPath(v, path[1:])
		}
	}
	k := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: path[0]}
	if len(path) == 1 {
		v := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str"}
		m.Content = append(m.Content, k, v)
		return k, v, nil
	}
	v := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	m.Content = append(m.Content, k, v)
	return ensureYAMLPath(v, path[1:])
}
