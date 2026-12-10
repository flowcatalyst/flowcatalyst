package fn

import "time"

// SubOption configures a Subscribe declaration.
type SubOption func(*subDef)

// Mode sets the subscription's delivery mode (e.g. "IMMEDIATE").
func Mode(m string) SubOption {
	return func(s *subDef) { s.Mode = m }
}

// MaxRetries sets the subscription's retry ceiling.
func MaxRetries(n int) SubOption {
	return func(s *subDef) { s.MaxRetries = &n }
}

// DataOnly marks the subscription as delivering only the event's data
// payload rather than the full envelope.
func DataOnly() SubOption {
	return func(s *subDef) { s.DataOnly = true }
}

// SubTimeout sets the subscription's per-delivery timeout.
func SubTimeout(d time.Duration) SubOption {
	return func(s *subDef) {
		sec := int(d / time.Second)
		s.TimeoutSeconds = &sec
	}
}

// SubPool places the subscription's dispatch jobs in the dispatch pool with
// this code (lowercase letter first, then lowercase letters, digits, - or _;
// at most 100) instead of the function's own pool fn-<address>. The platform
// resolves it at publish, as for DispatchPool.
func SubPool(code string) SubOption {
	return func(s *subDef) { s.Pool = code }
}

// SubConnection sends the subscription's deliveries through the connection
// with this code (lowercase letter first, then lowercase letters, digits or
// -; at most 100). The connection's service account signs the deliveries, so
// it must be the account the function verifies webhook deliveries with.
// Pausing the connection holds the jobs (they wait, pending, until it is
// activated); disabling it stops the subscription making jobs.
func SubConnection(code string) SubOption {
	return func(s *subDef) { s.Connection = code }
}

// Subscribe declares that this function handles eventType deliveries at
// path, which must name a webhook endpoint (plan §5.4 validation, enforced
// by the platform at publish).
func Subscribe(eventType, path string, opts ...SubOption) {
	s := subDef{EventType: eventType, Path: path}
	for _, o := range opts {
		o(&s)
	}
	reg.mu.Lock()
	defer reg.mu.Unlock()
	reg.subs = append(reg.subs, s)
}
