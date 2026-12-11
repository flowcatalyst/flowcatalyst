//go:build integration

package mysql_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/outbox"
	"github.com/flowcatalyst/flowcatalyst-go/internal/outbox/leader"
	outboxmysql "github.com/flowcatalyst/flowcatalyst-go/internal/outbox/mysql"
)

// A lease of 500ms confirms every 100ms; MySQL's wait_timeout counts whole seconds, so the server
// ends a silent holder after 1s; a new holder waits 600ms.
const testLease = 500 * time.Millisecond

type arrival struct {
	poller string
	ids    []string
	at     time.Time
}

// recorder is a platform stand-in shared by several pollers (the first path segment names the
// poller). It answers SUCCESS after delay; while hang is set it does not answer at all.
type recorder struct {
	mu       sync.Mutex
	delay    time.Duration
	hang     bool
	arrivals []arrival
	srv      *httptest.Server
}

func newRecorder(t *testing.T) *recorder {
	r := &recorder{}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		name, _, _ := strings.Cut(strings.TrimPrefix(req.URL.Path, "/"), "/")
		var body struct {
			Items []struct {
				PushID string `json:"pushId"`
			} `json:"items"`
		}
		_ = json.NewDecoder(req.Body).Decode(&body)
		ids := make([]string, len(body.Items))
		for i, it := range body.Items {
			ids[i] = it.PushID
		}
		r.mu.Lock()
		r.arrivals = append(r.arrivals, arrival{poller: name, ids: ids, at: time.Now()})
		delay, hang := r.delay, r.hang
		r.mu.Unlock()
		if hang {
			<-req.Context().Done()
			return
		}
		select {
		case <-time.After(delay):
		case <-req.Context().Done():
			return
		}
		out := make([]map[string]string, len(ids))
		for i := range ids {
			out[i] = map[string]string{"status": "SUCCESS"}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"results": out})
	}))
	t.Cleanup(r.srv.Close)
	return r
}

func (r *recorder) set(delay time.Duration, hang bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.delay, r.hang = delay, hang
}

func (r *recorder) all() []arrival {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]arrival(nil), r.arrivals...)
}

func (r *recorder) senders() map[string][]string {
	out := map[string][]string{}
	for _, a := range r.all() {
		for _, id := range a.ids {
			out[id] = append(out[id], a.poller)
		}
	}
	return out
}

// assertGroupOrder checks no row of a group ever arrives after a later row of it (ids
// "<group>-<seq>").
func assertGroupOrder(t *testing.T, arrivals []arrival) {
	t.Helper()
	latest := map[string]int{}
	for _, a := range arrivals {
		for _, id := range a.ids {
			g, n, ok := strings.Cut(id, "-")
			if !ok {
				continue
			}
			seq, _ := strconv.Atoi(n)
			if prev, seen := latest[g]; seen && seq < prev {
				t.Errorf("group %s: row %d arrived (from %s) after row %d", g, seq, a.poller, prev)
			}
			latest[g] = max(latest[g], seq)
		}
	}
}

type poller struct {
	name     string
	repo     *outboxmysql.Repository
	proc     *outbox.Processor
	election *leader.Leadership
	cancel   context.CancelFunc
	elected  chan error
	ended    chan struct{}
	stopped  chan struct{}
}

type pollerOpts struct {
	dsn      string // default: the test database's
	wrapRepo func(outbox.Repository) outbox.Repository
	stall    time.Duration
}

func startPoller(t *testing.T, dsn string, rec *recorder, name string, o pollerOpts) *poller {
	t.Helper()
	if o.dsn != "" {
		dsn = o.dsn
	}
	repo, err := outboxmysql.Open(t.Context(), dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = repo.Close() })
	lock, err := repo.Lock(t.Context())
	require.NoError(t, err)

	pcfg := outbox.DefaultConfig()
	pcfg.PlatformURL = rec.srv.URL + "/" + name
	pcfg.PollInterval = 20 * time.Millisecond
	pcfg.RetryBackoffBase = 50 * time.Millisecond
	pcfg.RetryBackoffMax = 200 * time.Millisecond
	pcfg.HTTPTimeout = 2 * time.Second
	pcfg.DBTimeout = 2 * time.Second
	pcfg.TakeoverRecoveryDelay = pcfg.HTTPTimeout + time.Second
	var r outbox.Repository = repo
	if o.wrapRepo != nil {
		r = o.wrapRepo(repo)
	}
	proc := outbox.NewProcessor(pcfg, r)
	el, err := repo.NewLeadership(lock, leader.Options{
		Lease: testLease, ApplicationName: "test-" + name, Alive: proc.LastIteration, StallAfter: o.stall,
	})
	require.NoError(t, err)
	proc.IsLeader, proc.Term = el.IsLeader, el.Term
	ctx, cancel := context.WithCancel(context.Background())
	p := &poller{
		name: name, repo: repo, proc: proc, election: el, cancel: cancel,
		elected: make(chan error, 1), ended: make(chan struct{}), stopped: make(chan struct{}),
	}
	go func() { p.elected <- el.Run(ctx); close(p.ended) }()
	go func() { proc.Run(ctx); close(p.stopped) }()
	t.Cleanup(p.stop)
	return p
}

func (p *poller) stop() {
	p.cancel()
	<-p.stopped
	<-p.ended
}

func overlapWatch(t *testing.T, ps ...*poller) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var worst atomic.Int32
	go func() {
		defer close(done)
		for ctx.Err() == nil {
			n := int32(0)
			for _, p := range ps {
				if p.election.IsLeader() {
					n++
				}
			}
			if n > worst.Load() {
				worst.Store(n)
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		assert.LessOrEqual(t, worst.Load(), int32(1), "two pollers were leaders at once")
	})
}

func leaderOf(ps ...*poller) *poller {
	var found *poller
	for _, p := range ps {
		if p.election.IsLeader() {
			if found != nil {
				return nil
			}
			found = p
		}
	}
	return found
}

func waitLeader(t *testing.T, d time.Duration, ps ...*poller) *poller {
	t.Helper()
	var l *poller
	eventually(t, d, "one leader", func() bool { l = leaderOf(ps...); return l != nil })
	return l
}

func insertGroups(t *testing.T, d *sql.DB, prefix string, groups, perGroup int) []string {
	t.Helper()
	at := time.Now().UTC().Add(-time.Minute)
	var ids []string
	for seq := range perGroup {
		for g := range groups {
			id := fmt.Sprintf("%s%d-%03d", prefix, g, seq)
			insert(t, d, id, fmt.Sprintf("%s%d", prefix, g), at.Add(time.Duration(seq)*time.Millisecond), 0, 0, "")
			ids = append(ids, id)
		}
	}
	return ids
}

// killLock ends the session holding the outbox's lock, as an administrator or a failover would.
func killLock(t *testing.T, repo *outboxmysql.Repository, d *sql.DB) {
	t.Helper()
	lock, err := repo.Lock(t.Context())
	require.NoError(t, err)
	var holder sql.NullInt64
	require.NoError(t, d.QueryRowContext(t.Context(), `SELECT IS_USED_LOCK(?)`, lock.Name).Scan(&holder))
	require.True(t, holder.Valid, "nobody holds the lock")
	_, err = d.ExecContext(t.Context(), fmt.Sprintf("KILL %d", holder.Int64))
	require.NoError(t, err)
}

// Three pollers of one outbox: one leads and sends everything, the others stand by.
func TestLeadershipOnlyOneDispatches(t *testing.T) {
	_, dsn := db(t)
	d := raw(t, dsn)
	rec := newRecorder(t)
	ps := []*poller{
		startPoller(t, dsn, rec, "a", pollerOpts{}), startPoller(t, dsn, rec, "b", pollerOpts{}),
		startPoller(t, dsn, rec, "c", pollerOpts{}),
	}
	overlapWatch(t, ps...)
	lead := waitLeader(t, 5*time.Second, ps...)
	ids := insertGroups(t, d, "g", 4, 10)
	insert(t, d, "loose-1", "", time.Now().UTC(), 0, 0, "")
	eventually(t, 10*time.Second, "every row delivered", func() bool { return count(t, d) == 0 })

	senders := rec.senders()
	for _, id := range append(ids, "loose-1") {
		assert.Equal(t, []string{lead.name}, senders[id], "row %s", id)
	}
	assertGroupOrder(t, rec.all())
	for _, p := range ps {
		want := leader.RoleStandby
		if p == lead {
			want = leader.RoleLeader
		}
		assert.Equal(t, want, p.election.Status().Role, p.name)
	}

	// the lock connection is not in a transaction: it holds no row or table lock
	var inTrx int
	require.NoError(t, d.QueryRowContext(t.Context(), `
SELECT COUNT(*) FROM information_schema.INNODB_TRX
 WHERE trx_mysql_thread_id = (SELECT IS_USED_LOCK(?))`, func() string {
		l, _ := lead.repo.Lock(t.Context())
		return l.Name
	}()).Scan(&inTrx))
	assert.Zero(t, inTrx)
}

// The leader's lock session is killed while it sends to a slow platform: another poller takes
// over, the old leader sends nothing once the new one has started, every group arrives in order.
func TestLeadershipTakeoverKeepsGroupOrder(t *testing.T) {
	repo, dsn := db(t)
	d := raw(t, dsn)
	rec := newRecorder(t)
	rec.set(80*time.Millisecond, false)
	ps := []*poller{
		startPoller(t, dsn, rec, "a", pollerOpts{}), startPoller(t, dsn, rec, "b", pollerOpts{}),
		startPoller(t, dsn, rec, "c", pollerOpts{}),
	}
	overlapWatch(t, ps...)
	first := waitLeader(t, 5*time.Second, ps...)
	ids := insertGroups(t, d, "g", 5, 30)
	eventually(t, 10*time.Second, "deliveries under way", func() bool { return len(rec.all()) >= 10 })

	killedAt := time.Now()
	killLock(t, repo, d)
	var second *poller
	eventually(t, 3*time.Second, "a new leader", func() bool {
		second = leaderOf(ps...)
		return second != nil && second != first
	})
	took := time.Since(killedAt)
	t.Logf("takeover took %v", took)
	assert.Less(t, took, 2*testLease, "takeover within the bound")
	eventually(t, 20*time.Second, "every row delivered", func() bool { return count(t, d) == 0 })

	arrivals := rec.all()
	assertGroupOrder(t, arrivals)
	var newStart time.Time
	for _, a := range arrivals {
		if a.poller == second.name {
			newStart = a.at
			break
		}
	}
	require.False(t, newStart.IsZero())
	for _, a := range arrivals {
		if a.poller == first.name {
			assert.True(t, a.at.Before(newStart), "the old leader sent after the new leader began")
			assert.True(t, a.at.Before(killedAt.Add(testLease)), "the old leader sent %v after losing the lock", a.at.Sub(killedAt))
		}
	}
	senders := rec.senders()
	for _, id := range ids {
		assert.NotEmpty(t, senders[id], "row %s delivered", id)
	}
}

// A leader dies with rows claimed: the new leader leaves those groups alone until the takeover
// recovery, then delivers them in order; the other groups go on at once.
func TestLeadershipRecoversADeadLeadersClaims(t *testing.T) {
	_, dsn := db(t)
	d := raw(t, dsn)
	rec := newRecorder(t)
	a := startPoller(t, dsn, rec, "a", pollerOpts{})
	waitLeader(t, 5*time.Second, a)
	rec.set(0, true)
	insertGroups(t, d, "s", 2, 5)
	// Both groups' heads in flight. Not "two requests": the heads of distinct groups share a
	// request (the grouped wave), and a second request would come only after the first is
	// abandoned and one group's head retried, with the other group back in pending.
	eventually(t, 5*time.Second, "a's requests in flight", func() bool {
		s := rec.senders()
		return len(s["s0-000"]) > 0 && len(s["s1-000"]) > 0
	})
	a.cancel()
	<-a.stopped
	require.NoError(t, <-a.elected)
	var stuck int
	require.NoError(t, d.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM outbox_messages WHERE status = 9`).Scan(&stuck))
	require.Positive(t, stuck, "a left rows claimed")

	rec.set(0, false)
	b := startPoller(t, dsn, rec, "b", pollerOpts{})
	waitLeader(t, 5*time.Second, b)
	leaderAt := time.Now()
	insertGroups(t, d, "f", 2, 3)
	eventually(t, 5*time.Second, "the fresh groups delivered", func() bool {
		s := rec.senders()
		return len(s["f0-002"]) > 0 && len(s["f1-002"]) > 0
	})
	for id, who := range rec.senders() {
		if strings.HasPrefix(id, "s") {
			assert.NotContains(t, who, "b", "row %s sent before the takeover recovery", id)
		}
	}
	eventually(t, 10*time.Second, "every row delivered", func() bool { return count(t, d) == 0 })
	var firstS time.Time
	for _, ar := range rec.all() {
		if ar.poller == "b" && strings.HasPrefix(ar.ids[0], "s") {
			firstS = ar.at
			break
		}
	}
	assert.GreaterOrEqual(t, firstS.Sub(leaderAt), 2*time.Second, "the stuck groups waited for the takeover recovery")
	assertGroupOrder(t, rec.all())
}

type blockingRepo struct {
	outbox.Repository
	mu      sync.Mutex
	blocked chan struct{}
	entered chan struct{}
}

func (r *blockingRepo) block() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.blocked, r.entered = make(chan struct{}), make(chan struct{})
}

func (r *blockingRepo) unblock() {
	r.mu.Lock()
	defer r.mu.Unlock()
	close(r.blocked)
}

func (r *blockingRepo) ClaimPending(ctx context.Context, n int, f outbox.ClaimFilter) ([]outbox.Item, error) {
	r.mu.Lock()
	b, e := r.blocked, r.entered
	r.mu.Unlock()
	if b != nil {
		select {
		case <-e:
		default:
			close(e)
		}
		<-b
	}
	return r.Repository.ClaimPending(context.WithoutCancel(ctx), n, f)
}

// A leader whose poll loop hangs past the stall timeout gives the leadership up, another takes
// over, and when the hung loop resumes it sends nothing.
func TestLeadershipStalledLeaderGivesUpAndSendsNothingAfter(t *testing.T) {
	_, dsn := db(t)
	d := raw(t, dsn)
	rec := newRecorder(t)
	var hung *blockingRepo
	a := startPoller(t, dsn, rec, "a", pollerOpts{stall: time.Second, wrapRepo: func(r outbox.Repository) outbox.Repository {
		hung = &blockingRepo{Repository: r}
		return hung
	}})
	waitLeader(t, 5*time.Second, a)
	b := startPoller(t, dsn, rec, "b", pollerOpts{})
	overlapWatch(t, a, b)
	eventually(t, 3*time.Second, "b standing by", func() bool { return b.election.Status().Role == leader.RoleStandby })

	hung.block()
	<-hung.entered
	insertGroups(t, d, "h", 2, 5)
	select {
	case err := <-a.elected:
		require.ErrorIs(t, err, leader.ErrStalled)
	case <-time.After(5 * time.Second):
		t.Fatal("the stalled leader kept the leadership")
	}
	waitLeader(t, 3*time.Second, a, b)
	require.True(t, b.election.IsLeader())
	eventually(t, 10*time.Second, "b delivers everything", func() bool { return count(t, d) == 0 })

	insertGroups(t, d, "late", 1, 3)
	hung.unblock()
	eventually(t, 10*time.Second, "the late rows delivered", func() bool { return count(t, d) == 0 })
	time.Sleep(200 * time.Millisecond)
	for _, ar := range rec.all() {
		if ar.poller == "a" {
			assert.Fail(t, "the stalled poller sent rows after it lost the leadership", "%v", ar.ids)
		}
	}
	assertGroupOrder(t, rec.all())
}

// proxy forwards TCP to the database and can black-hole it (a network partition).
type proxy struct {
	ln     net.Listener
	target string
	mu     sync.Mutex
	frozen chan struct{}
}

func newProxy(t *testing.T, target string) *proxy {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	p := &proxy{ln: ln, target: target}
	t.Cleanup(func() { p.heal(); _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p
}

func (p *proxy) serve(c net.Conn) {
	defer func() { _ = c.Close() }()
	up, err := net.Dial("tcp", p.target)
	if err != nil {
		return
	}
	defer func() { _ = up.Close() }()
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		defer func() { done <- struct{}{} }()
		buf := make([]byte, 32<<10)
		for {
			n, err := src.Read(buf)
			p.mu.Lock()
			f := p.frozen
			p.mu.Unlock()
			if f != nil {
				<-f
			}
			if n > 0 {
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}
	go pipe(up, c)
	go pipe(c, up)
	<-done
}

func (p *proxy) freeze() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frozen == nil {
		p.frozen = make(chan struct{})
	}
}

func (p *proxy) heal() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.frozen != nil {
		close(p.frozen)
		p.frozen = nil
	}
}

// The leader is cut off from the database. It stops dispatching within a lease by its own clock;
// the server closes its silent session (wait_timeout) and a standby takes over; when the network
// heals the old leader stands by.
func TestLeadershipPartitionedLeaderStopsBeforeTheTakeover(t *testing.T) {
	_, dsn := db(t)
	d := raw(t, dsn)
	rec := newRecorder(t)
	cfg, err := outboxmysql.ParseDSN(dsn)
	require.NoError(t, err)
	px := newProxy(t, cfg.Addr)
	viaProxy := cfg.Clone()
	viaProxy.Addr = px.ln.Addr().String()
	a := startPoller(t, dsn, rec, "a", pollerOpts{dsn: viaProxy.FormatDSN()})
	waitLeader(t, 5*time.Second, a)
	b := startPoller(t, dsn, rec, "b", pollerOpts{})
	overlapWatch(t, a, b)
	eventually(t, 3*time.Second, "b standing by", func() bool { return b.election.Status().Role == leader.RoleStandby })

	px.freeze()
	cut := time.Now()
	eventually(t, 2*testLease, "a stops leading", func() bool { return !a.election.IsLeader() })
	aStopped := time.Since(cut)
	eventually(t, 10*time.Second, "b leads", func() bool { return b.election.IsLeader() })
	bLeads := time.Since(cut)
	t.Logf("a stopped after %v, b leads after %v", aStopped, bLeads)
	assert.LessOrEqual(t, aStopped, testLease+testLease/5)
	assert.GreaterOrEqual(t, bLeads, 2*testLease, "the server released the lock only after the session timed out")

	insertGroups(t, d, "p", 2, 3)
	eventually(t, 10*time.Second, "b delivers", func() bool { return count(t, d) == 0 })
	px.heal()
	eventually(t, 10*time.Second, "a stands by", func() bool { return a.election.Status().Role == leader.RoleStandby })
	for _, ar := range rec.all() {
		assert.NotEqual(t, "a", ar.poller)
	}
}

// Two outboxes in two databases of one server each elect their own leader: named locks are
// per server, so the name carries the database.
func TestLeadershipIsPerOutbox(t *testing.T) {
	r1, dsn1 := db(t)
	r2, dsn2 := dbNamed(t, "_2")
	k1, err := r1.Lock(t.Context())
	require.NoError(t, err)
	k2, err := r2.Lock(t.Context())
	require.NoError(t, err)
	assert.NotEqual(t, k1.Name, k2.Name)
	assert.LessOrEqual(t, len(k1.Name), 64)

	rec := newRecorder(t)
	a := startPoller(t, dsn1, rec, "a", pollerOpts{})
	b := startPoller(t, dsn2, rec, "b", pollerOpts{})
	waitLeader(t, 5*time.Second, a)
	waitLeader(t, 5*time.Second, b)
}
