// Package leader elects one dispatching poller among the pollers of one outbox, through a lock
// held in the source database itself. The election is the same for every database: a poller
// that holds the lock confirms it every Lease/5 and treats itself as the leader only until Lease
// after the last confirmation was sent; the server ends a holder that goes quiet for about two
// leases, which releases the lock; and a new holder waits Lease*6/5 after acquiring the lock
// before it dispatches, by which time the old leader has stopped by its own clock. What differs
// per database is the lock itself, a [Session]: a transaction-level advisory lock on Postgres
// (internal/outbox/postgres), a named lock (GET_LOCK) on MySQL and MariaDB
// (internal/outbox/mysql).
package leader

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"
)

// Session is one connection taking part in the election.
type Session interface {
	// TryAcquire tries to take the lock without waiting. On success the session also bounds
	// itself with a server-side timeout of about two leases, so the server releases the lock
	// when this poller goes quiet.
	TryAcquire(ctx context.Context) (bool, error)
	// Confirm checks that this session still holds the lock. An error marked [Fatal] ends Run.
	Confirm(ctx context.Context) error
	// Release gives the lock up.
	Release(ctx context.Context) error
	// Close closes the connection (which also releases a lock still held).
	Close(ctx context.Context) error
}

// Dial opens a new [Session], on a connection of its own. serverTimeout is how long the server
// should let the session sit silent while it holds the lock before ending it.
type Dial func(ctx context.Context, serverTimeout time.Duration) (Session, error)

// Role is where a poller stands in the election.
type Role string

// Roles.
const (
	// RoleConnecting: no usable lock connection (starting, or reconnecting after a loss).
	RoleConnecting Role = "connecting"
	// RoleStandby: another poller holds the lock; this one checks for it every Lease/5.
	RoleStandby Role = "standby"
	// RoleTakingOver: holds the lock and waits out the takeover grace before dispatching.
	RoleTakingOver Role = "taking_over"
	// RoleLeader: holds the lock and dispatches.
	RoleLeader Role = "leader"
)

// Options tunes a [Leadership]. Zero values take the defaults.
type Options struct {
	// Lease is how long a leader keeps dispatching after it last confirmed the lock (default
	// 5s). The lock is confirmed every Lease/5; the server ends a holder silent for 2*Lease; a
	// new holder waits Lease*6/5 before dispatching.
	Lease time.Duration
	// ApplicationName names the lock connection where the database can show it (default
	// fc-outbox-leader).
	ApplicationName string
	// Alive, when set, reports when the processor's poll loop last completed an iteration. A
	// holder whose loop has not done so for StallAfter gives up the lock and Run returns
	// [ErrStalled]: nothing else would ever replace a leader that holds the lock and never polls.
	Alive      func() time.Time
	StallAfter time.Duration
	// OnRole is called (from Run's goroutine) at every change of role.
	OnRole func(Role)
	// LogAttrs are added to the log line written when the lock is acquired (the lock's key).
	LogAttrs []any
}

// Fatal errors of [Leadership.Run]: the poller cannot carry on and should exit.
var (
	ErrStalled       = errors.New("the outbox poll loop stalled while this poller held the leadership; gave the leadership up")
	ErrNotOneBackend = errors.New("the lock connection moved to another server connection; outbox leadership cannot work through this pooler or proxy: connect directly, or switch leadership off")
)

// Fatal marks err as one Run cannot recover from: Run returns it and the poller exits.
// errors.Is and errors.As see through the mark.
func Fatal(err error) error { return fatalError{err} }

type fatalError struct{ err error }

func (f fatalError) Error() string { return f.err.Error() }
func (f fatalError) Unwrap() error { return f.err }

func isFatal(err error) bool {
	var f fatalError
	return errors.As(err, &f) || errors.Is(err, ErrStalled) || errors.Is(err, ErrNotOneBackend)
}

// Status is a snapshot of a [Leadership].
type Status struct {
	Outbox string
	Role   Role
	// Since is when the current role began.
	Since time.Time
	// LastContact is when a statement on the lock connection last succeeded (zero: never).
	LastContact time.Time
	// LastError is the last lock-connection error, "" after a success.
	LastError string
	Term      uint64
}

// Leadership elects one leader among the pollers of one outbox.
type Leadership struct {
	name string
	dial Dial
	opts Options

	check, serverTimeout, grace time.Duration

	mu          sync.Mutex
	role        Role
	since       time.Time
	holding     bool
	graceUntil  time.Time
	deadline    time.Time
	lastContact time.Time
	lastErr     string
	term        uint64
}

// New prepares an election among the pollers of the outbox called name (for logs and status),
// each dialling its lock sessions with dial.
func New(name string, dial Dial, opts Options) *Leadership {
	opts = WithDefaults(opts)
	return &Leadership{
		name: name, dial: dial, opts: opts,
		check:         max(opts.Lease/5, 20*time.Millisecond),
		serverTimeout: 2 * opts.Lease,
		grace:         opts.Lease + opts.Lease/5,
		role:          RoleConnecting,
		since:         time.Now(),
	}
}

// WithDefaults fills the zero fields of opts.
func WithDefaults(opts Options) Options {
	if opts.Lease <= 0 {
		opts.Lease = 5 * time.Second
	}
	if opts.ApplicationName == "" {
		opts.ApplicationName = "fc-outbox-leader"
	}
	return opts
}

// Grace is how long a new holder waits before it dispatches.
func (l *Leadership) Grace() time.Duration { return l.grace }

// IsLeader reports whether this poller may dispatch now: it holds the lock, has waited out the
// grace, and confirmed the lock less than Lease ago. It goes false by itself when confirmations
// stop, whatever the goroutine confirming them is doing.
func (l *Leadership) IsLeader() bool {
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.holding && !now.Before(l.graceUntil) && now.Before(l.deadline)
}

// Term numbers the leaderships this poller has taken; it changes at each acquisition.
func (l *Leadership) Term() uint64 {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.term
}

// Status returns a snapshot.
func (l *Leadership) Status() Status {
	l.mu.Lock()
	defer l.mu.Unlock()
	role := l.role
	if role == RoleLeader && !time.Now().Before(l.deadline) {
		role = RoleTakingOver // holds the lock but cannot confirm it: not dispatching
	}
	return Status{
		Outbox: l.name, Role: role, Since: l.since, LastContact: l.lastContact,
		LastError: l.lastErr, Term: l.term,
	}
}

func (l *Leadership) currentRole() Role {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.role
}

func (l *Leadership) setRole(r Role) {
	l.mu.Lock()
	changed := l.role != r
	if changed {
		l.role, l.since = r, time.Now()
	}
	l.mu.Unlock()
	if changed && l.opts.OnRole != nil {
		l.opts.OnRole(r)
	}
}

func (l *Leadership) contact(err error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err != nil {
		l.lastErr = err.Error()
		return
	}
	l.lastContact, l.lastErr = time.Now(), ""
}

// drop forgets the lock (before it is released, so nothing in this process passes IsLeader
// after the release).
func (l *Leadership) drop() {
	l.mu.Lock()
	l.holding = false
	l.mu.Unlock()
}

// Run takes part in the election until ctx ends, then gives the lock up if it holds it and
// returns nil. It returns early only with a fatal error ([ErrStalled], [ErrNotOneBackend], or one
// a session marked [Fatal]); a database it cannot reach is retried for ever (the health check
// reports it).
func (l *Leadership) Run(ctx context.Context) error {
	log := slog.With("outbox", l.name)
	pause := l.check
	var failingSince, lastLogged time.Time
	for ctx.Err() == nil {
		sess, err := l.connect(ctx)
		if err != nil {
			if ctx.Err() != nil {
				break
			}
			if isFatal(err) {
				l.contact(err)
				l.setRole(RoleConnecting)
				return err
			}
			l.contact(err)
			l.setRole(RoleConnecting)
			now := time.Now()
			if failingSince.IsZero() {
				failingSince = now
			}
			if lastLogged.IsZero() || now.Sub(lastLogged) >= time.Minute {
				log.Warn("outbox leadership: cannot reach the source database; retrying", "err", err,
					"failing_for", now.Sub(failingSince).Round(time.Second).String())
				lastLogged = now
			}
			if !Sleep(ctx, pause) {
				break
			}
			pause = min(pause*2, 5*time.Second)
			continue
		}
		failingSince, lastLogged, pause = time.Time{}, time.Time{}, l.check
		err = l.session(ctx, sess, log)
		l.drop()
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Second)
		_ = sess.Close(closeCtx)
		cancel()
		if isFatal(err) {
			l.setRole(RoleConnecting)
			return err
		}
		if ctx.Err() != nil {
			break
		}
		l.contact(err)
		l.setRole(RoleConnecting)
		if !Sleep(ctx, l.check) {
			break
		}
	}
	l.drop()
	l.setRole(RoleConnecting)
	return nil
}

func (l *Leadership) connect(ctx context.Context) (Session, error) {
	c, cancel := context.WithTimeout(ctx, max(l.opts.Lease, 5*time.Second))
	defer cancel()
	return l.dial(c, l.serverTimeout)
}

// session runs the election on one session until it fails, ctx ends or a fatal error.
func (l *Leadership) session(ctx context.Context, sess Session, log *slog.Logger) error {
	holding := false
	for {
		if !holding {
			sent := time.Now()
			c, cancel := context.WithTimeout(ctx, l.opts.Lease)
			got, err := sess.TryAcquire(c)
			cancel()
			if err != nil {
				return err
			}
			l.contact(nil)
			if !got {
				if l.currentRole() != RoleStandby {
					log.Info("outbox standing by: another poller is the leader")
				}
				l.setRole(RoleStandby)
			} else {
				holding = true
				now := time.Now()
				l.mu.Lock()
				l.holding, l.graceUntil, l.deadline = true, now.Add(l.grace), sent.Add(l.opts.Lease)
				l.term++
				l.mu.Unlock()
				l.setRole(RoleTakingOver)
				log.Info("outbox leadership acquired; dispatching starts after the takeover grace",
					append([]any{"grace", l.grace.String()}, l.opts.LogAttrs...)...)
			}
		} else {
			if l.opts.Alive != nil && l.opts.StallAfter > 0 && l.currentRole() == RoleLeader {
				if alive := l.opts.Alive(); !alive.IsZero() && time.Since(alive) > l.opts.StallAfter {
					since := time.Since(alive)
					l.drop()
					log.Error("outbox poll loop has not completed a cycle; giving the leadership up",
						"stalled_for", since.Round(time.Second).String())
					return ErrStalled
				}
			}
			sent := time.Now()
			c, cancel := context.WithTimeout(ctx, l.opts.Lease)
			err := sess.Confirm(c)
			cancel()
			if err != nil {
				if ctx.Err() != nil {
					return l.release(sess, log)
				}
				l.drop()
				if isFatal(err) {
					log.Error("outbox leadership: the lock is not held by this poller's connection any more", "err", err)
					return err
				}
				log.Warn("outbox leadership lost; dispatching stopped", "err", err)
				return err
			}
			l.contact(nil)
			l.mu.Lock()
			l.deadline = sent.Add(l.opts.Lease)
			ready := !time.Now().Before(l.graceUntil)
			l.mu.Unlock()
			if ready && l.currentRole() == RoleTakingOver {
				l.setRole(RoleLeader)
				log.Info("outbox leader: dispatching")
			}
		}
		select {
		case <-ctx.Done(): // shutdown
			if holding {
				return l.release(sess, log)
			}
			return nil
		case <-time.After(l.check): // next check
		}
	}
}

// release gives the lock up at shutdown: forget it first, then release it.
func (l *Leadership) release(sess Session, log *slog.Logger) error {
	l.drop()
	c, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	err := sess.Release(c)
	log.Info("outbox leadership released")
	return err
}

// Sleep waits d, or returns false when ctx ends first.
func Sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done(): // shutdown
		return false
	case <-t.C: // waited
		return true
	}
}
