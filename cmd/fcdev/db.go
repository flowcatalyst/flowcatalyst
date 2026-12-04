package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/flowcatalyst/flowcatalyst-go/internal/migrate"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/seed"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/database"
)

// newDBCmd groups embedded-database management subcommands.
func newDBCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "db",
		Short: "Manage the embedded dev database",
	}
	cmd.AddCommand(newDBUpgradeCmd())
	return cmd
}

func newDBUpgradeCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "upgrade",
		Short: "Carry the embedded Postgres, every database in it, onto the major version this fcdev embeds",
		Long: `Bring the embedded Postgres data directory onto the major version this fcdev
embeds (PG` + pinnedPGMajor() + `), keeping every database in it: the platform's and each
application's (fcdev init --framework puts an application's database here).

A Postgres major upgrade is NOT in-place, and the bundled distribution ships
neither pg_upgrade nor pg_dump, so:

  1. the existing data dir is moved aside to a timestamped backup,
  2. the old cluster is started from the backup with its own major's binaries
     (downloaded once), and a fresh PG` + pinnedPGMajor() + ` cluster is initialised,
  3. every role (with its stored password) and every database is copied with
     pg_dump and pg_restore from a PostgreSQL installation: on PATH, or in
     --pg-bin-dir; their major must be at least the old cluster's,
  4. the platform's migrations and seed run on the carried database.

If any step fails the new cluster is removed and the old one put back. The
backup is kept unless --no-backup (removed only after success).

Without pg_dump/pg_restore (brew install libpq, apt install postgresql-client)
the command refuses; --reinitialise is the old behaviour instead: a fresh
cluster, the platform's database rebuilt from migrations + seed, every other
database left only in the backup. Stop 'fcdev start' before running this.`,
		Args: cobra.NoArgs,
		RunE: runDBUpgrade,
	}
	cmd.Flags().Int("embedded-db-port", envIntDefault("FC_EMBEDDED_DB_PORT", 15432), "embedded Postgres port")
	cmd.Flags().String("embedded-db-path", envStrDefault("FC_EMBEDDED_DB_PATH", defaultEmbeddedPath()), "embedded Postgres data directory")
	addEmbeddedDBPasswordFlag(cmd)
	cmd.Flags().String("pg-bin-dir", "", "directory holding pg_dump and pg_restore (default: PATH)")
	cmd.Flags().Bool("reinitialise", false, "do not carry the databases: a fresh cluster, the platform's database rebuilt from migrations + seed, every other database only in the backup")
	cmd.Flags().Bool("no-backup", false, "delete the old data dir after a successful upgrade instead of keeping it")
	cmd.Flags().Bool("yes", false, "skip the confirmation prompt")
	return cmd
}

func runDBUpgrade(cmd *cobra.Command, _ []string) error {
	port, _ := cmd.Flags().GetInt("embedded-db-port")
	dataPath, _ := cmd.Flags().GetString("embedded-db-path")
	binDir, _ := cmd.Flags().GetString("pg-bin-dir")
	reinit, _ := cmd.Flags().GetBool("reinitialise")
	noBackup, _ := cmd.Flags().GetBool("no-backup")
	yes, _ := cmd.Flags().GetBool("yes")

	have, err := embeddedDataMajor(dataPath)
	if err != nil {
		return fmt.Errorf("read embedded PG_VERSION: %w", err)
	}
	target := pinnedPGMajor()
	switch have {
	case "":
		slog.Info("no embedded cluster yet — nothing to upgrade; 'fcdev start' will initialise it", "target", "PG"+target)
		return nil
	case target:
		slog.Info("embedded Postgres already on the target major — nothing to do", "version", "PG"+target)
		return nil
	}

	plan := upgradePlan{
		dataPath: dataPath, port: port, password: resolveEmbeddedDBPassword(cmd), have: have,
		noBackup: noBackup, stamp: time.Now().Format("20060102-150405"),
	}
	if !reinit {
		if _, ok := embeddedVersionFor(have); !ok {
			return fmt.Errorf("the embedded cluster is PG%s, which fcdev cannot start to copy from; use --reinitialise (its databases stay only in the backup)", have)
		}
		tools, err := findPGTools(binDir)
		if err != nil {
			return fmt.Errorf("carrying the databases needs pg_dump and pg_restore (PostgreSQL %s or newer), which the embedded distribution does not ship: %w. "+
				"Install them (brew install libpq; apt install postgresql-client-%s), point --pg-bin-dir at them, or use --reinitialise to start empty (every database but the platform's is then only in the backup)",
				have, err, target)
		}
		if want, _ := strconv.Atoi(have); tools.Major < want {
			return fmt.Errorf("pg_dump in %s is PostgreSQL %d, older than the PG%s cluster it must read; use PostgreSQL %s or newer (--pg-bin-dir)",
				filepath.Dir(tools.Dump), tools.Major, have, have)
		}
		plan.tools = &tools
	}

	dataDir := filepath.Join(dataPath, "data")
	out := cmd.OutOrStdout()
	fmt.Fprintf(out, "Embedded Postgres upgrade: PG%s → PG%s\n  data dir: %s\n", have, target, dataDir)
	if plan.tools != nil {
		fmt.Fprintf(out, "  every role and database is carried with %s and %s (PostgreSQL %d)\n", plan.tools.Dump, plan.tools.Restore, plan.tools.Major)
	} else {
		fmt.Fprintln(out, "  --reinitialise: a fresh cluster; migrations + bootstrap seed re-run; other databases are not carried")
	}
	if noBackup {
		fmt.Fprintln(out, "  the old cluster will be DELETED once done (--no-backup)")
	} else {
		fmt.Fprintln(out, "  the old cluster will be moved aside to a timestamped backup")
	}

	if !yes && !confirm(cmd, "Proceed?") {
		return errors.New("aborted")
	}
	if err := upgradeEmbedded(cmd.Context(), out, plan); err != nil {
		return err
	}
	slog.Info("embedded Postgres upgraded", "version", "PG"+target)
	if plan.tools != nil {
		fmt.Fprintf(out, "Done — now on PG%s, every database carried.\n", target)
	} else {
		fmt.Fprintf(out, "Done — now on PG%s. Sign in with the bootstrap admin (admin@flowcatalyst.local).\n", target)
	}
	return nil
}

// initEmbeddedAndSeed boots a fresh embedded cluster, runs migrations, and seeds
// the bootstrap admin — the same first-run sequence `fcdev start` performs.
func initEmbeddedAndSeed(ctx context.Context, dataPath string, port int, password string) error {
	pg, err := newEmbeddedPG(dataPath, port, password)
	if err != nil {
		return err
	}
	if err := pg.Start(); err != nil {
		return fmt.Errorf("embedded postgres start: %w", err)
	}
	defer func() { _ = pg.Stop() }()
	return migrateAndSeed(ctx, embeddedDBURL(password, port))
}

// migrateAndSeed runs the platform's migrations and the bootstrap seed on the
// embedded database at url.
func migrateAndSeed(ctx context.Context, url string) error {
	pool, err := database.NewPool(ctx, database.Config{URL: url})
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer pool.Close()

	if err := migrate.Run(ctx, pool); err != nil {
		return fmt.Errorf("migrations: %w", err)
	}
	applyDevAdminDefaults(true) // always the embedded database
	if err := seed.NewSeeder(pool).Run(ctx); err != nil {
		return fmt.Errorf("seed: %w", err)
	}
	return nil
}

// confirm prompts on stdout and reads a yes/no answer from stdin.
func confirm(cmd *cobra.Command, prompt string) bool {
	fmt.Fprintf(cmd.OutOrStdout(), "%s [y/N]: ", prompt)
	line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	default:
		return false
	}
}
