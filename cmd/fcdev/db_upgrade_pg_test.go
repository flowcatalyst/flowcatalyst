//go:build integration

package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	embeddedpostgres "github.com/fergusstrange/embedded-postgres"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/seed"
)

// cachedArchive reports whether the embedded-postgres archive of version is
// already in the (real) download cache: the test never downloads.
func cachedArchive(t *testing.T, version embeddedpostgres.PostgresVersion) bool {
	t.Helper()
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	m, _ := filepath.Glob(filepath.Join(home, ".embedded-postgres-go", "embedded-postgres-binaries-*-"+string(version)+".txz"))
	return len(m) > 0
}

// `fcdev db upgrade` from a real PostgreSQL 17 cluster to the pinned major:
// an application's role (with its password) and database, its rows, and a
// row in the platform's database are all carried; the platform's migrations
// then run on the carried database. A failing copy first leaves the 17
// cluster exactly where it was.
func TestDBUpgrade_CarriesEveryDatabase(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the failing tool is a shell script")
	}
	const oldMajor = "17"
	oldVersion, _ := embeddedVersionFor(oldMajor)
	if oldMajor == pinnedPGMajor() {
		t.Skip("the pinned major is the old one")
	}
	if !cachedArchive(t, oldVersion) || !cachedArchive(t, embeddedPGVersion) {
		t.Skip("embedded-postgres archives for PG" + oldMajor + " and PG" + pinnedPGMajor() + " are not cached; not downloading in a test")
	}
	tools, err := findPGTools("")
	if err != nil || tools.Major < 17 {
		t.Skipf("no pg_dump/pg_restore of PostgreSQL 17 or newer on PATH (%v)", err)
	}
	isolatedPGHome(t)
	for _, k := range []string{seed.EnvBootstrapEmail, seed.EnvBootstrapPassword, seed.EnvBootstrapName} {
		t.Setenv(k, "") // the seed's defaults are set with os.Setenv; restored after the test
	}
	ctx := context.Background()
	const password = defaultEmbeddedDBPassword
	dataPath := filepath.Join(t.TempDir(), "embedded-pg")
	dataDir := filepath.Join(dataPath, "data")

	// The old cluster, as an older fcdev left it, with an application's
	// database beside the platform's.
	oldPort := freeTCPPort(t)
	old := embeddedpostgres.NewDatabase(embeddedpostgres.DefaultConfig().
		Version(oldVersion).Port(uint32(oldPort)). //nolint:gosec // G115: a test port
		DataPath(dataDir).RuntimePath(filepath.Join(t.TempDir(), "rt")).
		// Where the upgrade looks for the old major's binaries: unpacked once.
		BinariesPath(filepath.Join(embeddedPGCacheDir(), "bin-pg"+oldMajor)).
		Username(embeddedDBUser).Password(password).Database("flowcatalyst").StartTimeout(60 * time.Second))
	require.NoError(t, old.Start())
	exec := func(url string, stmts ...string) {
		t.Helper()
		conn, err := pgx.Connect(ctx, url)
		require.NoError(t, err)
		defer func() { _ = conn.Close(ctx) }()
		for _, s := range stmts {
			_, err := conn.Exec(ctx, s)
			require.NoError(t, err, s)
		}
	}
	const appPassword = "test-app-role-value"
	exec(embeddedURL(password, oldPort, "postgres"),
		`CREATE ROLE upg_app LOGIN PASSWORD '`+appPassword+`'`,
		`CREATE ROLE upg_readers NOLOGIN`,
		`GRANT upg_readers TO upg_app`,
		`CREATE DATABASE upg_app OWNER upg_app`)
	appURL := func(port int) string {
		return "postgresql://upg_app:" + appPassword + "@localhost:" + strconv.Itoa(port) + "/upg_app?sslmode=disable"
	}
	exec(appURL(oldPort),
		`CREATE TABLE orders (id int PRIMARY KEY, name text NOT NULL)`,
		`INSERT INTO orders VALUES (1, 'first'), (2, 'second')`)
	exec(embeddedURL(password, oldPort, "flowcatalyst"),
		`CREATE TABLE carried_marker (note text)`,
		`INSERT INTO carried_marker VALUES ('kept')`)
	require.NoError(t, old.Stop())

	port := freeTCPPort(t)

	// A copy that fails: nothing changes.
	broken := t.TempDir()
	fakePGTool(t, broken, "pg_dump", "18.1")
	fakePGTool(t, broken, "pg_restore", "18.1")
	brokenTools, err := findPGTools(broken)
	require.NoError(t, err)
	var out bytes.Buffer
	err = upgradeEmbedded(ctx, &out, upgradePlan{dataPath: dataPath, port: port, password: password, have: oldMajor, tools: &brokenTools, stamp: "broken"})
	require.Error(t, err, out.String())
	assert.Contains(t, err.Error(), "failing on purpose")
	assert.Contains(t, err.Error(), "nothing changed")
	major, err := embeddedDataMajor(dataPath)
	require.NoError(t, err)
	assert.Equal(t, oldMajor, major, "the old cluster is back in place")
	assert.NoDirExists(t, dataDir+".bak-pg"+oldMajor+"-broken")

	// The real copy.
	out.Reset()
	err = upgradeEmbedded(ctx, &out, upgradePlan{dataPath: dataPath, port: port, password: password, have: oldMajor, tools: &tools, stamp: "test"})
	require.NoError(t, err, out.String())
	major, err = embeddedDataMajor(dataPath)
	require.NoError(t, err)
	assert.Equal(t, pinnedPGMajor(), major)
	assert.Contains(t, out.String(), "database upg_app carried")
	assert.Contains(t, out.String(), "database flowcatalyst carried")
	backup := dataDir + ".bak-pg" + oldMajor + "-test"
	assert.FileExists(t, filepath.Join(backup, "PG_VERSION"), "the old cluster is kept")

	pg, err := newEmbeddedPG(dataPath, port, password)
	require.NoError(t, err)
	require.NoError(t, pg.Start())
	defer func() { _ = pg.Stop() }()

	// The application logs in with the password in its file and finds its rows.
	conn, err := pgx.Connect(ctx, appURL(port))
	require.NoError(t, err, "the role and its password were carried")
	var names []string
	rows, err := conn.Query(ctx, `SELECT name FROM orders ORDER BY id`)
	require.NoError(t, err)
	names, err = pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Equal(t, []string{"first", "second"}, names)
	var member bool
	require.NoError(t, conn.QueryRow(ctx, `SELECT pg_has_role('upg_app', 'upg_readers', 'MEMBER')`).Scan(&member))
	assert.True(t, member, "memberships carried")
	var owner string
	require.NoError(t, conn.QueryRow(ctx, `SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = 'upg_app'`).Scan(&owner))
	assert.Equal(t, "upg_app", owner)
	_ = conn.Close(ctx)

	// The platform's database: carried, then migrated.
	conn, err = pgx.Connect(ctx, embeddedDBURL(password, port))
	require.NoError(t, err)
	defer func() { _ = conn.Close(ctx) }()
	var note string
	require.NoError(t, conn.QueryRow(ctx, `SELECT note FROM carried_marker`).Scan(&note))
	assert.Equal(t, "kept", note)
	var migrated bool
	require.NoError(t, conn.QueryRow(ctx, `SELECT to_regclass('public.iam_principals') IS NOT NULL`).Scan(&migrated))
	assert.True(t, migrated, "the platform's migrations ran on the carried database")
}
