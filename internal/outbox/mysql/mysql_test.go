//go:build integration

package mysql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	gomysql "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	sdkoutbox "github.com/flowcatalyst/go-sdk/outbox"
	"github.com/flowcatalyst/go-sdk/outboxsql"

	"github.com/flowcatalyst/flowcatalyst-go/internal/common"
	"github.com/flowcatalyst/flowcatalyst-go/internal/outbox"
	outboxmysql "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/mysql"
)

// db gives the test a database of its own with outbox_messages, created by the SDK's MySQL DDL,
// on the server FC_TEST_MYSQL_DSN names (a Go MySQL DSN; its database, if any, is ignored). It
// skips without it. It returns the repository and the database's DSN.
func db(t *testing.T) (*outboxmysql.Repository, string) {
	t.Helper()
	return dbNamed(t, "")
}

// dbNamed is db for a second (third, ...) database of one test: suffix tells them apart.
func dbNamed(t *testing.T, suffix string) (*outboxmysql.Repository, string) {
	t.Helper()
	repo, dsn := emptyDBNamed(t, suffix)
	require.NoError(t, repo.InitSchema(t.Context()))
	return repo, dsn
}

// emptyDB is db without the table.
func emptyDB(t *testing.T) (*outboxmysql.Repository, string) {
	t.Helper()
	return emptyDBNamed(t, "")
}

func emptyDBNamed(t *testing.T, suffix string) (*outboxmysql.Repository, string) {
	t.Helper()
	server := os.Getenv("FC_TEST_MYSQL_DSN")
	if server == "" {
		t.Skip("FC_TEST_MYSQL_DSN not set")
	}
	cfg, err := gomysql.ParseDSN(server)
	require.NoError(t, err)
	cfg.DBName = ""
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = admin.Close() })
	name := "ob_" + strings.ToLower(strings.NewReplacer("/", "_", "=", "_", "-", "_").Replace(t.Name()))
	name = name[:min(len(name), 56)] + suffix
	_, err = admin.ExecContext(t.Context(), "DROP DATABASE IF EXISTS `"+name+"`")
	require.NoError(t, err)
	_, err = admin.ExecContext(t.Context(), "CREATE DATABASE `"+name+"` CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci")
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = admin.ExecContext(context.Background(), "DROP DATABASE IF EXISTS `"+name+"`") })
	cfg.DBName = name
	dsn := cfg.FormatDSN()
	repo, err := outboxmysql.Open(t.Context(), dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	return repo, dsn
}

// raw opens a plain connection to the test's database, as the application would (UTC, so the
// times the tests write line up with the processor's).
func raw(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	cfg, err := outboxmysql.ParseDSN(dsn)
	require.NoError(t, err)
	d, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	t.Cleanup(func() { _ = d.Close() })
	return d
}

// insert writes an outbox row as the SDK does, with a payload carrying its id (as pushId).
func insert(t *testing.T, d *sql.DB, id, group string, created time.Time, status, retries int, msg string) {
	t.Helper()
	var g, m any
	if group != "" {
		g = group
	}
	if msg != "" {
		m = msg
	}
	_, err := d.ExecContext(t.Context(), `
INSERT INTO outbox_messages (id, type, message_group, payload, status, retry_count, error_message, created_at, updated_at)
VALUES (?, 'PUSH', ?, ?, ?, ?, ?, ?, ?)`,
		id, g, fmt.Sprintf(`{"topic":"shop:a","type":"x","data":{},"pushId":%q}`, id), status, retries, m, created.UTC(), created.UTC())
	require.NoError(t, err)
}

type stored struct {
	status  int
	retries int
	msg     string
}

func row(t *testing.T, d *sql.DB, id string) (stored, bool) {
	t.Helper()
	var r stored
	var msg sql.NullString
	err := d.QueryRowContext(t.Context(), `SELECT status, retry_count, error_message FROM outbox_messages WHERE id = ?`, id).
		Scan(&r.status, &r.retries, &msg)
	if err != nil {
		return stored{}, false
	}
	r.msg = msg.String
	return r, true
}

func count(t *testing.T, d *sql.DB) int {
	t.Helper()
	var n int
	require.NoError(t, d.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM outbox_messages`).Scan(&n))
	return n
}

// platform is a stand-in for the batch ingest endpoint: answer decides each request (nil: every
// item SUCCESS); it records every delivered id in order and every attempt per id.
type platform struct {
	mu        sync.Mutex
	answer    func(ids []string) (status int, results []string)
	delivered []string
	attempts  map[string]int
	srv       *httptest.Server
}

func newPlatform(t *testing.T) *platform {
	p := &platform{attempts: map[string]int{}}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Items []struct {
				PushID string `json:"pushId"`
			} `json:"items"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		ids := make([]string, len(body.Items))
		for i, it := range body.Items {
			ids[i] = it.PushID
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		for _, id := range ids {
			p.attempts[id]++
		}
		status, results := http.StatusOK, []string(nil)
		if p.answer != nil {
			status, results = p.answer(ids)
		}
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		if results == nil {
			results = make([]string, len(ids))
			for i := range results {
				results[i] = "SUCCESS"
			}
		}
		out := make([]map[string]string, len(ids))
		for i, id := range ids {
			out[i] = map[string]string{"status": results[i]}
			if results[i] == "SUCCESS" {
				p.delivered = append(p.delivered, id)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *platform) setAnswer(f func(ids []string) (int, []string)) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.answer = f
}

func (p *platform) deliveredIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.delivered)
}

func (p *platform) attemptsOf(id string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.attempts[id]
}

// run starts a processor against repo and plat; the returned stop ends it and waits.
func run(t *testing.T, repo outbox.Repository, plat *platform, tune func(*outbox.Config)) (*outbox.Processor, func()) {
	t.Helper()
	cfg := outbox.DefaultConfig()
	cfg.PlatformURL = plat.srv.URL
	cfg.PollInterval = 20 * time.Millisecond
	cfg.RetryBackoffBase = 50 * time.Millisecond
	cfg.RetryBackoffMax = 400 * time.Millisecond
	if tune != nil {
		tune(&cfg)
	}
	p := outbox.NewProcessor(cfg, repo)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { p.Run(ctx); close(done) }()
	var once sync.Once
	stop := func() { once.Do(func() { cancel(); <-done }) }
	t.Cleanup(stop)
	return p, stop
}

func eventually(t *testing.T, d time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out after %v waiting for %s", d, what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestParseDSN(t *testing.T) {
	cfg, err := outboxmysql.ParseDSN("mysql://app:p%40ss@db.example:3307/shop?tls=skip-verify&timeout=3s")
	require.NoError(t, err)
	assert.Equal(t, "app", cfg.User)
	assert.Equal(t, "p@ss", cfg.Passwd)
	assert.Equal(t, "db.example:3307", cfg.Addr)
	assert.Equal(t, "shop", cfg.DBName)
	assert.Equal(t, "skip-verify", cfg.TLSConfig)
	assert.Equal(t, 3*time.Second, cfg.Timeout)
	assert.True(t, cfg.ParseTime)
	assert.Equal(t, time.UTC, cfg.Loc)
	assert.Equal(t, "'+00:00'", cfg.Params["time_zone"])

	cfg, err = outboxmysql.ParseDSN("mariadb://app@db.example/shop")
	require.NoError(t, err)
	assert.Equal(t, "db.example:3306", cfg.Addr)

	cfg, err = outboxmysql.ParseDSN("app:secret@tcp(db.example:3306)/shop?loc=Local&time_zone=%27SYSTEM%27")
	require.NoError(t, err)
	assert.Equal(t, time.UTC, cfg.Loc, "UTC whatever the DSN says")
	assert.Equal(t, "'+00:00'", cfg.Params["time_zone"])

	t.Setenv("MYSQL_PWD", "from-env")
	cfg, err = outboxmysql.ParseDSN("mysql://app@db.example/shop")
	require.NoError(t, err)
	assert.Equal(t, "from-env", cfg.Passwd, "no password in the URL: MYSQL_PWD")
	cfg, err = outboxmysql.ParseDSN("mysql://app:in-url@db.example/shop")
	require.NoError(t, err)
	assert.Equal(t, "in-url", cfg.Passwd, "the URL's password wins")

	_, err = outboxmysql.ParseDSN("mysql://app@db.example/")
	require.ErrorContains(t, err, "names no database")
	_, err = outboxmysql.ParseDSN("postgres://app@db.example/shop")
	require.Error(t, err)
}

// The platform answers 503 for a few seconds, then 200: every row is delivered, each group in the
// order written.
func TestOutageThenRecoveryDeliversEveryRowInOrder(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	at := time.Now().UTC().Add(-time.Minute)
	written := map[string][]string{}
	total := 0
	for _, g := range []string{"a", "b", "c", "d"} {
		for i := range 12 {
			id := fmt.Sprintf("%s-%02d", g, i+1)
			insert(t, d, id, "grp-"+g, at.Add(time.Duration(i)*time.Millisecond), 0, 0, "")
			written["grp-"+g] = append(written["grp-"+g], id)
			total++
		}
	}
	for i := range 9 {
		insert(t, d, fmt.Sprintf("u-%02d", i+1), "", at.Add(time.Duration(i)*time.Millisecond), 0, 0, "")
		total++
	}

	plat := newPlatform(t)
	outageEnds := time.Now().Add(3 * time.Second)
	failuresLeft := map[string]int{"b-05": 3, "c-01": 2, "d-11": 2, "u-04": 2}
	plat.setAnswer(func(ids []string) (int, []string) {
		if time.Now().Before(outageEnds) {
			return http.StatusServiceUnavailable, nil
		}
		res := make([]string, len(ids))
		for i, id := range ids {
			res[i] = "SUCCESS"
			if failuresLeft[id] > 0 {
				failuresLeft[id]--
				if id == "c-01" {
					return http.StatusBadGateway, nil
				}
				res[i] = "INTERNAL_ERROR"
			}
		}
		return http.StatusOK, res
	})
	p, stop := run(t, repo, plat, func(c *outbox.Config) { c.BatchSize = 10 })

	eventually(t, 5*time.Second, "an attempt recorded during the outage", func() bool {
		r, ok := row(t, d, "a-01")
		return ok && r.retries > 0
	})
	var terminal int
	require.NoError(t, d.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM outbox_messages WHERE status NOT IN (0, 9)`).Scan(&terminal))
	assert.Zero(t, terminal, "no row is left in a failure status during the outage")

	eventually(t, 20*time.Second, "every row delivered", func() bool { return count(t, d) == 0 })
	stop()

	got := plat.deliveredIDs()
	require.Len(t, got, total, "each row delivered exactly once")
	for g, want := range written {
		var seq []string
		for _, id := range got {
			if "grp-"+id[:1] == g {
				seq = append(seq, id)
			}
		}
		assert.Equal(t, want, seq, "group %s in written order", g)
	}
	assert.Greater(t, p.Retried(), uint64(0))
	_, failed := p.Totals()
	assert.Zero(t, failed)
}

// A non-retryable failure blocks its group across a restart; the operator's skip is stored, so
// the next restart does not block on the row again.
func TestNonRetryableFailureBlocksItsGroupAcrossARestart(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	at := time.Now().UTC().Add(-time.Minute)
	for i := range 4 {
		insert(t, d, fmt.Sprintf("p-%02d", i+1), "grp-p", at.Add(time.Duration(i)*time.Millisecond), 0, 0, "")
		insert(t, d, fmt.Sprintf("q-%02d", i+1), "grp-q", at.Add(time.Duration(i)*time.Millisecond), 0, 0, "")
	}
	plat := newPlatform(t)
	plat.setAnswer(func(ids []string) (int, []string) {
		res := make([]string, len(ids))
		for i, id := range ids {
			res[i] = "SUCCESS"
			if id == "p-02" {
				res[i] = "BAD_REQUEST"
			}
		}
		return http.StatusOK, res
	})

	first, stop := run(t, repo, plat, nil)
	eventually(t, 10*time.Second, "grp-q delivered and p-02 failed", func() bool {
		r, ok := row(t, d, "p-02")
		_, q4 := row(t, d, "q-04")
		return !q4 && ok && r.status == common.OutboxBadRequest.Code()
	})
	require.Len(t, first.BlockedGroups(), 1)
	stop()
	r, _ := row(t, d, "p-02")
	assert.Equal(t, outbox.BlockingMarker, r.msg)

	second, stop := run(t, repo, plat, nil)
	eventually(t, 5*time.Second, "the restarted processor blocking grp-p", func() bool {
		return len(second.BlockedGroups()) == 1
	})
	time.Sleep(300 * time.Millisecond)
	b := second.BlockedGroups()
	require.Len(t, b, 1)
	assert.Equal(t, "grp-p", b[0].Group)
	assert.Equal(t, "p-02", b[0].BlockedItemID)
	for _, id := range []string{"p-03", "p-04"} {
		r, ok := row(t, d, id)
		require.True(t, ok, "%s was delivered past the blocked row", id)
		assert.Equal(t, 0, r.status)
		assert.Zero(t, plat.attemptsOf(id))
	}

	ok, err := second.SkipGroup(t.Context(), "grp-p")
	require.NoError(t, err)
	require.True(t, ok)
	eventually(t, 5*time.Second, "grp-p's later rows delivered", func() bool {
		_, p3 := row(t, d, "p-03")
		_, p4 := row(t, d, "p-04")
		return !p3 && !p4
	})
	stop()
	r, ok = row(t, d, "p-02")
	require.True(t, ok)
	assert.Equal(t, common.OutboxBadRequest.Code(), r.status)
	assert.Equal(t, outbox.SkippedMarker, r.msg, "the skip marker replaces the blocking marker")

	insert(t, d, "p-05", "grp-p", time.Now().UTC(), 0, 0, "")
	third, stop := run(t, repo, plat, nil)
	eventually(t, 5*time.Second, "p-05 delivered", func() bool { _, ok := row(t, d, "p-05"); return !ok })
	assert.Empty(t, third.BlockedGroups())
	stop()
}

// An unblock re-queues the stored poison row, and the group runs again in order from it.
func TestUnblockAfterARestartRetriesTheRowFirst(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	at := time.Now().UTC().Add(-time.Minute)
	insert(t, d, "r-01", "grp-r", at, int(common.OutboxForbidden), 1, outbox.BlockingMarker+"403")
	insert(t, d, "r-02", "grp-r", at.Add(time.Millisecond), 0, 0, "")
	plat := newPlatform(t)
	p, stop := run(t, repo, plat, nil)
	eventually(t, 5*time.Second, "grp-r blocked from the stored row", func() bool { return len(p.BlockedGroups()) == 1 })
	ok, err := p.UnblockGroup(t.Context(), "grp-r")
	require.NoError(t, err)
	require.True(t, ok)
	eventually(t, 5*time.Second, "grp-r delivered", func() bool { return count(t, d) == 0 })
	stop()
	assert.Equal(t, []string{"r-01", "r-02"}, plat.deliveredIDs())
}

// Rows an older version left in a retryable failure status are returned to PENDING at start and
// delivered; a non-retryable failure stays as it was, marked skipped before upgrade.
func TestLegacyRetryableFailedRowsAreSweptBack(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	at := time.Now().UTC().Add(-time.Hour)
	insert(t, d, "l-01", "grp-l", at, int(common.OutboxInternalError), 3, "500")
	insert(t, d, "l-02", "grp-l", at.Add(time.Millisecond), int(common.OutboxGatewayError), 3, "503")
	insert(t, d, "l-03", "", at, int(common.OutboxUnauthorized), 3, "401")
	insert(t, d, "l-04", "", at, int(common.OutboxBadRequest), 1, "400")

	n, err := repo.RequeueRetryableFailures(t.Context())
	require.NoError(t, err)
	assert.Equal(t, 3, n)
	for _, id := range []string{"l-01", "l-02", "l-03"} {
		r, _ := row(t, d, id)
		assert.Equal(t, stored{status: 0, retries: 3, msg: r.msg}, r, "%s back to PENDING, its attempts kept", id)
	}

	plat := newPlatform(t)
	_, stop := run(t, repo, plat, nil)
	eventually(t, 5*time.Second, "the swept rows delivered", func() bool { return count(t, d) == 1 })
	stop()
	got := plat.deliveredIDs()
	assert.ElementsMatch(t, []string{"l-01", "l-02", "l-03"}, got)
	assert.Less(t, slices.Index(got, "l-01"), slices.Index(got, "l-02"), "grp-l in order")
	r, ok := row(t, d, "l-04")
	require.True(t, ok)
	assert.Equal(t, int(common.OutboxBadRequest), r.status)
	assert.Equal(t, outbox.SkippedBeforeUpgradeMarker+"400", r.msg)
}

// A row an earlier version refused (no marker) is marked skipped before upgrade, once; a row this
// version refused still blocks its group. Markers are matched with their case: the SDK table's
// collation ignores it.
func TestLegacyRefusalIsSkippedBeforeUpgrade(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	at := time.Now().UTC().Add(-time.Hour)
	insert(t, d, "o-01", "grp-o", at, int(common.OutboxBadRequest), 1, "400 old")
	insert(t, d, "o-02", "grp-o", at.Add(time.Millisecond), 0, 0, "")
	insert(t, d, "f-01", "grp-f", at, int(common.OutboxForbidden), 1, "")
	insert(t, d, "f-02", "grp-f", at.Add(time.Millisecond), 0, 0, "")
	insert(t, d, "c-01", "grp-c", at, int(common.OutboxBadRequest), 1, strings.ToUpper(outbox.BlockingMarker)+"shouty")
	insert(t, d, "c-02", "grp-c", at.Add(time.Millisecond), 0, 0, "")
	insert(t, d, "n-01", "grp-n", at, int(common.OutboxBadRequest), 1, outbox.BlockingMarker+"400 new")
	insert(t, d, "n-02", "grp-n", at.Add(time.Millisecond), 0, 0, "")
	insert(t, d, "s-01", "grp-s", at, int(common.OutboxBadRequest), 1, outbox.SkippedMarker+"400")

	plat := newPlatform(t)
	p, stop := run(t, repo, plat, nil)
	eventually(t, 5*time.Second, "the legacy groups' later rows delivered", func() bool {
		_, o2 := row(t, d, "o-02")
		_, f2 := row(t, d, "f-02")
		_, c2 := row(t, d, "c-02")
		return !o2 && !f2 && !c2
	})
	time.Sleep(200 * time.Millisecond)
	stop()

	r, _ := row(t, d, "o-01")
	assert.Equal(t, stored{status: int(common.OutboxBadRequest), retries: 1, msg: outbox.SkippedBeforeUpgradeMarker + "400 old"}, r)
	r, _ = row(t, d, "f-01")
	assert.Equal(t, outbox.SkippedBeforeUpgradeMarker, r.msg)
	r, _ = row(t, d, "c-01")
	assert.Equal(t, outbox.SkippedBeforeUpgradeMarker+strings.ToUpper(outbox.BlockingMarker)+"shouty", r.msg,
		"an upper-case look-alike is not the marker")
	r, _ = row(t, d, "s-01")
	assert.Equal(t, outbox.SkippedMarker+"400", r.msg)
	b := p.BlockedGroups()
	require.Len(t, b, 1)
	assert.Equal(t, "grp-n", b[0].Group)
	assert.Equal(t, "400 new", b[0].Error)
	_, n2 := row(t, d, "n-02")
	assert.True(t, n2, "grp-n waits behind this version's refusal")

	n, err := repo.MarkLegacyRefusals(t.Context())
	require.NoError(t, err)
	assert.Zero(t, n, "marked once")
}

// The claim passes over held and blocked groups, the ungrouped rows of a held type, and held rows.
func TestClaimPassesOverTheFilter(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	at := time.Now().UTC().Add(-time.Minute)
	for i := range 5 {
		insert(t, d, fmt.Sprintf("a-%02d", i+1), "aaa", at.Add(time.Duration(i)*time.Millisecond), 0, 0, "")
	}
	insert(t, d, "b-01", "bbb", at, 0, 0, "")
	insert(t, d, "u-01", "", at, 0, 0, "")
	insert(t, d, "u-02", "", at.Add(time.Millisecond), 0, 0, "")

	ids := func(items []outbox.Item) []string {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.ID
		}
		slices.Sort(out)
		return out
	}
	release := func(items []outbox.Item) {
		out := make([]string, len(items))
		for i, it := range items {
			out[i] = it.ID
		}
		require.NoError(t, repo.Release(t.Context(), out))
	}

	got, err := repo.ClaimPending(t.Context(), 7, outbox.ClaimFilter{Groups: []string{"bbb"}, IDs: []string{"u-01", "u-02"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"a-01", "a-02", "a-03", "a-04", "a-05"}, ids(got))
	for _, it := range got {
		assert.Equal(t, common.OutboxInProgress, it.Status)
		assert.JSONEq(t, fmt.Sprintf(`{"topic":"shop:a","type":"x","data":{},"pushId":%q}`, it.ID), string(it.Payload))
	}
	release(got)

	_, err = d.ExecContext(t.Context(), `INSERT INTO outbox_messages (id, type, message_group, payload) VALUES ('e-01', 'EVENT', '', '{}')`)
	require.NoError(t, err)
	got, err = repo.ClaimPending(t.Context(), 5, outbox.ClaimFilter{
		Groups: []string{"aaa"}, Types: []common.OutboxItemType{common.OutboxItemPush}, IDs: []string{"e-01"},
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"b-01"}, ids(got), "aaa held, ungrouped PUSH held, e-01 held")
	release(got)

	got, err = repo.ClaimPending(t.Context(), 10, outbox.ClaimFilter{Groups: []string{"aaa", "bbb"}, IDs: []string{"u-01"}})
	require.NoError(t, err)
	assert.Equal(t, []string{"e-01", "u-02"}, ids(got), "an empty-string group counts as ungrouped")
}

// Two claims at once never take the same row (SKIP LOCKED), and an application insert is not
// held up by an open claim (READ COMMITTED takes no gap locks).
func TestConcurrentClaimsAndInsertsDoNotWait(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	at := time.Now().UTC().Add(-time.Minute)
	for i := range 200 {
		insert(t, d, fmt.Sprintf("u-%03d", i), "", at.Add(time.Duration(i)*time.Millisecond), 0, 0, "")
	}
	var mu sync.Mutex
	seen := map[string]int{}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for {
				got, err := repo.ClaimPending(context.Background(), 7, outbox.ClaimFilter{})
				if !assert.NoError(t, err) || len(got) == 0 {
					return
				}
				mu.Lock()
				for _, it := range got {
					seen[it.ID]++
				}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	assert.Len(t, seen, 200)
	for id, n := range seen {
		assert.Equal(t, 1, n, "row %s claimed %d times", id, n)
	}

	// a claim transaction held open does not block an insert
	cfg, err := outboxmysql.ParseDSN(dsn)
	require.NoError(t, err)
	holder, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	defer holder.Close()
	insert(t, d, "v-001", "", at, 0, 0, "")
	tx, err := holder.BeginTx(t.Context(), &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(t.Context(), `SELECT id FROM outbox_messages WHERE status = 0 ORDER BY message_group, created_at, id LIMIT 5 FOR UPDATE SKIP LOCKED`)
	require.NoError(t, err)
	_ = rows.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	_, err = d.ExecContext(ctx, `INSERT INTO outbox_messages (id, type, payload) VALUES ('v-002', 'EVENT', '{}')`)
	require.NoError(t, err, "an insert waited for an open claim")
}

// The blocking failure of a group is its oldest row carrying the blocking marker; the skip marker
// replaces the blocking marker, once.
func TestBlockingFailuresAndSkipMarker(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	at := time.Now().UTC().Add(-time.Minute)
	insert(t, d, "x-01", "gx", at, int(common.OutboxBadRequest), 1, outbox.BlockingMarker+"first")
	insert(t, d, "x-02", "gx", at.Add(time.Millisecond), int(common.OutboxForbidden), 1, outbox.BlockingMarker+"second")
	insert(t, d, "y-01", "gy", at, int(common.OutboxBadRequest), 1, outbox.BlockingMarker)
	insert(t, d, "v-01", "gv", at, int(common.OutboxBadRequest), 1, "unmarked: an earlier version's")
	insert(t, d, "z-01", "", at, int(common.OutboxBadRequest), 1, outbox.BlockingMarker+"ungrouped")
	insert(t, d, "w-01", "gw", at, int(common.OutboxInternalError), 1, "retryable")

	heads, err := repo.BlockingFailures(t.Context())
	require.NoError(t, err)
	got := map[string]string{}
	for _, h := range heads {
		got[*h.MessageGroup] = h.ID
	}
	assert.Equal(t, map[string]string{"gx": "x-01", "gy": "y-01"}, got)

	require.NoError(t, repo.MarkSkipped(t.Context(), []string{"x-01", "y-01"}))
	require.NoError(t, repo.MarkSkipped(t.Context(), []string{"x-01"}))
	r, _ := row(t, d, "x-01")
	assert.Equal(t, outbox.SkippedMarker+"first", r.msg, "marked once, in place of the blocking marker")
	assert.Equal(t, int(common.OutboxBadRequest), r.status)
	r, _ = row(t, d, "y-01")
	assert.Equal(t, outbox.SkippedMarker, r.msg)

	heads, err = repo.BlockingFailures(t.Context())
	require.NoError(t, err)
	require.Len(t, heads, 1)
	assert.Equal(t, "x-02", heads[0].ID, "gx now blocks on its next refusal")
}

// retry_count stops at the SDK column's SMALLINT ceiling; an error message longer than TEXT holds,
// or not valid UTF-8, is stored cut and cleaned rather than failing the update.
func TestMarkFailedFitsTheColumns(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	insert(t, d, "c-01", "g", time.Now().UTC(), 9, 32767, "")
	require.NoError(t, repo.MarkFailed(t.Context(), []string{"c-01"}, common.OutboxGatewayError, "503", true))
	r, _ := row(t, d, "c-01")
	assert.Equal(t, stored{status: 0, retries: 32767, msg: "503"}, r)

	long := strings.Repeat("é", 40000) + "\xff"
	require.NoError(t, repo.MarkFailed(t.Context(), []string{"c-01"}, common.OutboxBadRequest, long, false))
	r, _ = row(t, d, "c-01")
	assert.LessOrEqual(t, len(r.msg), 65000)
	assert.True(t, strings.HasPrefix(long, r.msg[:100]))
	require.NoError(t, repo.MarkSkipped(t.Context(), []string{"c-01"}))
}

// After a relay dies mid-send, its claimed rows stay IN_PROGRESS until crash recovery; meanwhile
// the group is passed over whole, ungrouped rows are not.
func TestClaimPassesOverAGroupWithRowsInProgress(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	at := time.Now().UTC().Add(-time.Hour)
	insert(t, d, "a-01", "aaa", at, 9, 0, "")
	insert(t, d, "a-02", "aaa", at.Add(time.Second), 0, 0, "")
	insert(t, d, "a-03", "aaa", at.Add(2*time.Second), 0, 0, "")
	insert(t, d, "b-01", "bbb", at, 0, 0, "")
	insert(t, d, "u-01", "", at, 0, 0, "")
	_, err := d.ExecContext(t.Context(), `INSERT INTO outbox_messages (id, type, message_group, payload) VALUES ('e-01', 'EVENT', '', '{}')`)
	require.NoError(t, err)

	got, err := repo.ClaimPending(t.Context(), 10, outbox.ClaimFilter{})
	require.NoError(t, err)
	var gotIDs []string
	for _, it := range got {
		gotIDs = append(gotIDs, it.ID)
	}
	slices.Sort(gotIDs)
	assert.Equal(t, []string{"b-01", "e-01", "u-01"}, gotIDs)

	// the claim of b-01 is recent: not recovered; a-01's is an hour old
	n, err := repo.RecoverStuck(t.Context(), 5*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	got, err = repo.ClaimPending(t.Context(), 10, outbox.ClaimFilter{})
	require.NoError(t, err)
	slices.SortFunc(got, func(a, b outbox.Item) int { return a.CreatedAt.Compare(b.CreatedAt) })
	var order []string
	for _, it := range got {
		order = append(order, it.ID)
	}
	assert.Equal(t, []string{"a-01", "a-02", "a-03"}, order, "after recovery the group is sent in order")
}

// Crash recovery by the database's clock: rows claimed before the instant DBNow gave go back.
func TestRecoverClaimedBefore(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	insert(t, d, "a-01", "aaa", time.Now().UTC(), 0, 0, "")
	_, err := repo.ClaimPending(t.Context(), 10, outbox.ClaimFilter{})
	require.NoError(t, err)
	time.Sleep(20 * time.Millisecond)
	now, err := repo.DBNow(t.Context())
	require.NoError(t, err)
	assert.WithinDuration(t, time.Now(), now, 5*time.Second, "the database clock is read as UTC")
	insert(t, d, "b-01", "bbb", time.Now().UTC(), 0, 0, "")
	_, err = repo.ClaimPending(t.Context(), 10, outbox.ClaimFilter{})
	require.NoError(t, err)

	n, err := repo.RecoverClaimedBefore(t.Context(), now)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
	r, _ := row(t, d, "a-01")
	assert.Equal(t, 0, r.status)
	r, _ = row(t, d, "b-01")
	assert.Equal(t, 9, r.status)
}

// The SDK's writer and the processor agree on the table: a row written by outboxsql is claimed.
func TestSDKOutboxSQLWriterCompatibility(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	writer, err := outboxsql.NewWriter(outboxsql.DialectMySQL, outboxsql.WriterConfig{
		ClientID: "clt_123", ClientCode: "acme", ApplicationCode: "orders",
	})
	require.NoError(t, err)
	tx, err := d.BeginTx(t.Context(), nil)
	require.NoError(t, err)
	for i := range 2 {
		p := sdkoutbox.NewPush("orders:live", "order.updated", map[string]any{"n": i + 1}).
			WithID(fmt.Sprintf("push_%02d", i+1)).WithMessageGroup("grp-sdk")
		require.NoError(t, writer.WritePush(t.Context(), tx, p))
	}
	require.NoError(t, tx.Commit())

	got, err := repo.ClaimPending(t.Context(), 10, outbox.ClaimFilter{})
	require.NoError(t, err)
	require.Len(t, got, 2)
	assert.Equal(t, "push_01", got[0].ID)
	assert.Equal(t, "push_02", got[1].ID)
	assert.Equal(t, common.OutboxItemPush, got[0].ItemType)
	require.NotNil(t, got[0].MessageGroup)
	assert.Equal(t, "grp-sdk", *got[0].MessageGroup)
	assert.False(t, got[0].CreatedAt.IsZero())
	assert.JSONEq(t, `1`, func() string {
		var p struct {
			Data struct {
				N json.RawMessage `json:"n"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(got[0].Payload, &p))
		return string(p.Data.N)
	}())
}

// TableState and WaitForTable see the table the application creates later, and nothing else.
func TestWaitForTable(t *testing.T) {
	repo, dsn := emptyDB(t)
	exists, missing, err := repo.TableState(t.Context())
	require.NoError(t, err)
	assert.False(t, exists)
	assert.Nil(t, missing)

	done := make(chan error, 1)
	go func() {
		done <- repo.WaitForTable(context.Background(), outbox.WaitOptions{CheckEvery: 20 * time.Millisecond})
	}()
	time.Sleep(100 * time.Millisecond)
	select {
	case err := <-done:
		t.Fatalf("returned before the table existed: %v", err)
	default:
	}
	_, err = raw(t, dsn).ExecContext(t.Context(), outboxsql.CreateOutboxTableSQLMySQL)
	require.NoError(t, err)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("WaitForTable did not see the table")
	}
	exists, missing, err = repo.TableState(t.Context())
	require.NoError(t, err)
	assert.True(t, exists)
	assert.Empty(t, missing)
}

// laravelOutboxDDL is the table the Laravel SDK's migration (Schema::create) makes on MySQL:
// TIMESTAMP columns with whole-second precision, no ON UPDATE.
const laravelOutboxDDL = `
CREATE TABLE outbox_messages (
    id varchar(26) NOT NULL PRIMARY KEY,
    type varchar(20) NOT NULL,
    message_group varchar(255) NULL,
    payload longtext NOT NULL,
    status smallint NOT NULL DEFAULT 0,
    retry_count smallint NOT NULL DEFAULT 0,
    created_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
    updated_at timestamp NOT NULL DEFAULT CURRENT_TIMESTAMP,
    error_message text NULL,
    client_id varchar(26) NULL,
    payload_size int NULL,
    headers json NULL,
    INDEX idx_outbox_messages_pending (status, message_group, created_at),
    INDEX idx_outbox_messages_stuck (status, created_at),
    INDEX idx_outbox_client_pending (client_id, status, created_at)
) DEFAULT CHARACTER SET utf8mb4 COLLATE utf8mb4_unicode_ci`

// The Laravel-made table: rows written in one second keep their order by id (the SDK's ids are
// time-ordered TSIDs), and crash recovery works on whole-second timestamps.
func TestLaravelShapedTable(t *testing.T) {
	repo, dsn := emptyDB(t)
	d := raw(t, dsn)
	_, err := d.ExecContext(t.Context(), laravelOutboxDDL)
	require.NoError(t, err)
	exists, missing, err := repo.TableState(t.Context())
	require.NoError(t, err)
	require.True(t, exists)
	require.Empty(t, missing)

	at := time.Now().UTC().Truncate(time.Second).Add(-time.Minute)
	var want []string
	for i := range 20 {
		id := fmt.Sprintf("0HZ%03d", i) // one second for all: order by id
		insert(t, d, id, "grp", at, 0, 0, "")
		want = append(want, id)
	}
	plat := newPlatform(t)
	_, stop := run(t, repo, plat, func(c *outbox.Config) { c.BatchSize = 7 })
	eventually(t, 10*time.Second, "every row delivered", func() bool { return count(t, d) == 0 })
	stop()
	assert.Equal(t, want, plat.deliveredIDs())

	insert(t, d, "s-01", "gs", at, 9, 0, "")
	_, err = d.ExecContext(t.Context(), `UPDATE outbox_messages SET updated_at = NOW() - INTERVAL 10 MINUTE WHERE id = 's-01'`)
	require.NoError(t, err)
	n, err := repo.RecoverStuck(t.Context(), 5*time.Minute)
	require.NoError(t, err)
	assert.Equal(t, 1, n)

	_, err = repo.ClaimPending(t.Context(), 10, outbox.ClaimFilter{})
	require.NoError(t, err)
	time.Sleep(1100 * time.Millisecond) // past the claim's (rounded) second
	now, err := repo.DBNow(t.Context())
	require.NoError(t, err)
	n, err = repo.RecoverClaimedBefore(t.Context(), now)
	require.NoError(t, err)
	assert.Equal(t, 1, n)
}
