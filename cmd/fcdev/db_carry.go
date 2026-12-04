package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"
)

// `fcdev db upgrade` carries every database and role of the old cluster onto
// the new major (docs/fcdev-apps-spec.md section 2): the platform's own and
// the applications' (`fcdev init --framework` puts each application's
// database on this server). A major upgrade is not in-place and the embedded
// distribution ships neither pg_upgrade nor pg_dump, so the old cluster is
// started from its backup with the old major's binaries and each database is
// copied with pg_dump and pg_restore from a PostgreSQL installation.

// pgTools are pg_dump and pg_restore of one PostgreSQL installation.
type pgTools struct {
	Dump, Restore string
	Major         int
}

// toolVersionPattern reads the major of `pg_dump --version`, e.g.
// "pg_dump (PostgreSQL) 18.1 (Homebrew)" or "pg_restore (PostgreSQL) 19beta1".
var toolVersionPattern = regexp.MustCompile(`\(PostgreSQL\) (\d+)`)

func parseToolMajor(versionOutput string) (int, error) {
	m := toolVersionPattern.FindStringSubmatch(versionOutput)
	if m == nil {
		return 0, fmt.Errorf("not a PostgreSQL tool's version: %q", strings.TrimSpace(versionOutput))
	}
	return strconv.Atoi(m[1])
}

// findPGTools finds pg_dump and pg_restore in dir, or on PATH when dir is
// empty, and reads their major.
func findPGTools(dir string) (pgTools, error) {
	look := func(name string) (string, error) {
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		if dir == "" {
			return exec.LookPath(name)
		}
		p := filepath.Join(dir, name)
		if st, err := os.Stat(p); err != nil || st.IsDir() {
			return "", fmt.Errorf("%s not found in %s", name, dir)
		}
		return p, nil
	}
	major := func(path string) (int, error) {
		b, err := exec.Command(path, "--version").Output() //nolint:gosec // G204: a PostgreSQL tool found on PATH or in --pg-bin-dir
		if err != nil {
			return 0, fmt.Errorf("%s --version: %w", path, err)
		}
		return parseToolMajor(string(b))
	}
	var t pgTools
	var err error
	if t.Dump, err = look("pg_dump"); err != nil {
		return t, err
	}
	if t.Restore, err = look("pg_restore"); err != nil {
		return t, err
	}
	if t.Major, err = major(t.Dump); err != nil {
		return t, err
	}
	restoreMajor, err := major(t.Restore)
	if err != nil {
		return t, err
	}
	if restoreMajor != t.Major {
		return t, fmt.Errorf("pg_dump (%s) is PostgreSQL %d but pg_restore (%s) is %d: use one installation's tools (--pg-bin-dir)",
			t.Dump, t.Major, t.Restore, restoreMajor)
	}
	return t, nil
}

// embeddedVersionFor is the embedded-postgres release of an old cluster's
// major, the binaries that can start it.
func embeddedVersionFor(major string) (embeddedpostgres.PostgresVersion, bool) {
	v, ok := map[string]embeddedpostgres.PostgresVersion{
		"10": embeddedpostgres.V10, "11": embeddedpostgres.V11, "12": embeddedpostgres.V12,
		"13": embeddedpostgres.V13, "14": embeddedpostgres.V14, "15": embeddedpostgres.V15,
		"16": embeddedpostgres.V16, "17": embeddedpostgres.V17, "18": embeddedpostgres.V18,
	}[major]
	return v, ok
}

// upgradePlan is one `fcdev db upgrade` of the cluster in dataPath/data.
type upgradePlan struct {
	dataPath string
	port     int
	password string
	have     string // the old cluster's major
	// tools copy the databases; nil re-initialises (--reinitialise).
	tools    *pgTools
	noBackup bool
	stamp    string // the backup's suffix
}

// upgradeEmbedded moves the old cluster aside and builds the new one from it.
// When carrying fails, the new data directory is removed and the old one put
// back, so the cluster is as it was.
func upgradeEmbedded(ctx context.Context, out io.Writer, p upgradePlan) error {
	dataDir := filepath.Join(p.dataPath, "data")
	backup := fmt.Sprintf("%s.bak-pg%s-%s", dataDir, p.have, p.stamp)
	// The start-time version guard guarantees no server runs on it (a
	// mismatch blocks `start`).
	if err := os.Rename(dataDir, backup); err != nil {
		return fmt.Errorf("move the old data dir aside: %w", err)
	}

	if p.tools == nil {
		if err := initEmbeddedAndSeed(ctx, p.dataPath, p.port, p.password); err != nil {
			return fmt.Errorf("%w (the old cluster is in %s)", err, backup)
		}
	} else if err := carryCluster(ctx, out, p, backup); err != nil {
		if rerr := restoreOldCluster(dataDir, backup); rerr != nil {
			return fmt.Errorf("%w; putting the old cluster back failed too: %w (it is in %s)", err, rerr, backup)
		}
		return fmt.Errorf("%w\nnothing changed: the PG%s cluster is back in %s", err, p.have, dataDir)
	}

	if p.noBackup {
		if err := os.RemoveAll(backup); err != nil {
			return fmt.Errorf("remove the old cluster (--no-backup): %w", err)
		}
		return nil
	}
	_, _ = fmt.Fprintf(out, "  the old cluster is kept in %s\n", backup)
	return nil
}

func restoreOldCluster(dataDir, backup string) error {
	if err := os.RemoveAll(dataDir); err != nil {
		return err
	}
	return os.Rename(backup, dataDir)
}

// carryCluster starts the old cluster from backup on a free port and a fresh
// one of the pinned major in p.dataPath, copies every role and database, then
// runs the platform's migrations and seed on the carried flowcatalyst
// database.
func carryCluster(ctx context.Context, out io.Writer, p upgradePlan, backup string) error {
	version, ok := embeddedVersionFor(p.have)
	if !ok {
		return fmt.Errorf("fcdev has no PostgreSQL %s binaries to start the old cluster with", p.have)
	}
	// The library re-initialises (wipes) a data directory whose PG_VERSION
	// does not match the version it is given: never risk the backup.
	if b, err := os.ReadFile(filepath.Join(backup, "PG_VERSION")); err != nil || strings.TrimSpace(string(b)) != p.have ||
		!strings.HasPrefix(string(version), p.have+".") {
		return fmt.Errorf("the old cluster in %s is not PostgreSQL %s", backup, p.have)
	}
	oldPort, err := freeLocalPort()
	if err != nil {
		return err
	}
	cache := embeddedPGCacheDir()
	oldPG := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Version(version).
		Port(uint32(oldPort)). //nolint:gosec // G115: a port from the OS
		DataPath(backup).
		RuntimePath(filepath.Join(cache, "runtime-pg"+p.have)).
		BinariesPath(filepath.Join(cache, "bin-pg"+p.have)).
		Username(embeddedDBUser).
		Password(p.password).
		Database("flowcatalyst").
		StartParameters(embeddedPGStartParameters).
		StartTimeout(60 * time.Second))
	_, _ = fmt.Fprintf(out, "  starting the old PG%s cluster (its binaries are downloaded once)\n", p.have)
	if err := oldPG.Start(); err != nil {
		return fmt.Errorf("start the old PG%s cluster: %w", p.have, err)
	}
	oldRunning := true
	defer func() {
		if oldRunning {
			_ = oldPG.Stop()
		}
	}()

	newPG, err := newEmbeddedPG(p.dataPath, p.port, p.password)
	if err != nil {
		return err
	}
	if err := newPG.Start(); err != nil {
		return fmt.Errorf("start the new PG%s cluster: %w", pinnedPGMajor(), err)
	}
	defer func() { _ = newPG.Stop() }()

	oldConn, err := pgx.Connect(ctx, embeddedURL(p.password, oldPort, "postgres"))
	if err != nil {
		return fmt.Errorf("connect to the old cluster: %w", err)
	}
	defer func() { _ = oldConn.Close(ctx) }()
	newConn, err := pgx.Connect(ctx, embeddedURL(p.password, p.port, "postgres"))
	if err != nil {
		return fmt.Errorf("connect to the new cluster: %w", err)
	}
	defer func() { _ = newConn.Close(ctx) }()

	roles, err := copyRoles(ctx, oldConn, newConn)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "  → %d role(s) carried\n", roles)

	databases, err := stringColumn(ctx, oldConn, `SELECT datname FROM pg_database WHERE datallowconn AND NOT datistemplate ORDER BY datname`)
	if err != nil {
		return fmt.Errorf("list the old cluster's databases: %w", err)
	}
	existing, err := stringColumn(ctx, newConn, `SELECT datname FROM pg_database`)
	if err != nil {
		return fmt.Errorf("list the new cluster's databases: %w", err)
	}
	dumps, err := os.MkdirTemp(p.dataPath, "upgrade-dumps-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(dumps) }()
	for i, db := range databases {
		file := filepath.Join(dumps, strconv.Itoa(i)+".dump")
		if err := runPGTool(ctx, p.tools.Dump, p.password,
			"--format=custom", "--file="+file, "--no-password", "--dbname="+conninfo(oldPort, db)); err != nil {
			return fmt.Errorf("pg_dump of database %s: %w", db, err)
		}
		args := []string{"--exit-on-error", "--no-password"}
		if slices.Contains(existing, db) {
			args = append(args, "--dbname="+conninfo(p.port, db))
		} else {
			// --create brings the database's owner, settings and grants.
			args = append(args, "--create", "--dbname="+conninfo(p.port, "postgres"))
		}
		if err := runPGTool(ctx, p.tools.Restore, p.password, append(args, file)...); err != nil {
			return fmt.Errorf("pg_restore of database %s: %w", db, err)
		}
		_, _ = fmt.Fprintf(out, "  → database %s carried\n", db)
	}

	_ = oldConn.Close(ctx)
	if err := oldPG.Stop(); err != nil {
		slog.Warn("stopping the old cluster", "err", err)
	}
	oldRunning = false

	// The newer fcdev may have newer migrations; the seed is idempotent.
	if err := migrateAndSeed(ctx, embeddedDBURL(p.password, p.port)); err != nil {
		return err
	}
	return nil
}

// copyRoles creates on to every role of from but the connected superuser and
// the pg_ roles, with its attributes, its stored password verifier (so a
// password written in an application's file still works) and memberships.
func copyRoles(ctx context.Context, from, to *pgx.Conn) (int, error) {
	rows, err := from.Query(ctx, `
		SELECT rolname, rolsuper, rolinherit, rolcreaterole, rolcreatedb, rolcanlogin,
		       rolreplication, rolbypassrls, rolconnlimit, rolpassword, rolvaliduntil
		  FROM pg_authid
		 WHERE rolname !~ '^pg_' AND rolname <> current_user
		 ORDER BY rolname`)
	if err != nil {
		return 0, fmt.Errorf("read the old cluster's roles: %w", err)
	}
	type role struct {
		name                                                      string
		super, inherit, createRole, createDB, login, repl, bypass bool
		connLimit                                                 int32
		password                                                  *string
		validUntil                                                *time.Time
	}
	var roles []role
	for rows.Next() {
		var r role
		if err := rows.Scan(&r.name, &r.super, &r.inherit, &r.createRole, &r.createDB, &r.login,
			&r.repl, &r.bypass, &r.connLimit, &r.password, &r.validUntil); err != nil {
			rows.Close()
			return 0, err
		}
		roles = append(roles, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	flag := func(on bool, yes, no string) string {
		if on {
			return yes
		}
		return no
	}
	for _, r := range roles {
		stmt := "CREATE ROLE " + pgx.Identifier{r.name}.Sanitize() + " WITH " + strings.Join([]string{
			flag(r.super, "SUPERUSER", "NOSUPERUSER"), flag(r.inherit, "INHERIT", "NOINHERIT"),
			flag(r.createRole, "CREATEROLE", "NOCREATEROLE"), flag(r.createDB, "CREATEDB", "NOCREATEDB"),
			flag(r.login, "LOGIN", "NOLOGIN"), flag(r.repl, "REPLICATION", "NOREPLICATION"),
			flag(r.bypass, "BYPASSRLS", "NOBYPASSRLS"), "CONNECTION LIMIT " + strconv.Itoa(int(r.connLimit)),
		}, " ")
		if r.password != nil {
			stmt += " PASSWORD " + sqlLiteral(*r.password)
		}
		if r.validUntil != nil {
			stmt += " VALID UNTIL " + sqlLiteral(r.validUntil.UTC().Format(time.RFC3339Nano))
		}
		if _, err := to.Exec(ctx, stmt); err != nil {
			return 0, fmt.Errorf("create role %s: %w", r.name, err)
		}
	}

	grants, err := from.Query(ctx, `
		SELECT g.rolname, m.rolname, a.admin_option
		  FROM pg_auth_members a
		  JOIN pg_roles g ON g.oid = a.roleid
		  JOIN pg_roles m ON m.oid = a.member
		 WHERE m.rolname !~ '^pg_' AND m.rolname <> current_user AND g.rolname <> current_user`)
	if err != nil {
		return 0, fmt.Errorf("read the old cluster's role memberships: %w", err)
	}
	var stmts []string
	for grants.Next() {
		var group, member string
		var admin bool
		if err := grants.Scan(&group, &member, &admin); err != nil {
			grants.Close()
			return 0, err
		}
		s := "GRANT " + pgx.Identifier{group}.Sanitize() + " TO " + pgx.Identifier{member}.Sanitize()
		if admin {
			s += " WITH ADMIN OPTION"
		}
		stmts = append(stmts, s)
	}
	grants.Close()
	if err := grants.Err(); err != nil {
		return 0, err
	}
	for _, s := range stmts {
		if _, err := to.Exec(ctx, s); err != nil {
			return 0, fmt.Errorf("%s: %w", s, err)
		}
	}
	return len(roles), nil
}

func stringColumn(ctx context.Context, conn *pgx.Conn, query string) ([]string, error) {
	rows, err := conn.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

// sqlLiteral quotes s as an SQL string literal (standard_conforming_strings
// is on in every supported major).
func sqlLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// conninfo is a libpq connection string for the embedded superuser on
// localhost; the password travels in PGPASSWORD, never on a command line.
func conninfo(port int, db string) string {
	quote := func(v string) string {
		return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(v) + "'"
	}
	return fmt.Sprintf("host=localhost port=%d user=%s sslmode=disable dbname=%s", port, quote(embeddedDBUser), quote(db))
}

// runPGTool runs pg_dump or pg_restore with the superuser's password in its
// environment; its output is returned in the error.
func runPGTool(ctx context.Context, tool, password string, args ...string) error {
	c := exec.CommandContext(ctx, tool, args...) //nolint:gosec // G204: a PostgreSQL tool found on PATH or in --pg-bin-dir; fixed arguments
	c.Env = append(os.Environ(), "PGPASSWORD="+password)
	if b, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(b)))
	}
	return nil
}

// freeLocalPort asks the OS for a free loopback port.
func freeLocalPort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("find a free port: %w", err)
	}
	defer func() { _ = l.Close() }()
	addr, ok := l.Addr().(*net.TCPAddr)
	if !ok {
		return 0, errors.New("find a free port: not a TCP address")
	}
	return addr.Port, nil
}
