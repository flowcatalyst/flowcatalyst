package payloadstore

import (
	"context"
	"sync"
	"time"
)

// coalescePutTimeout bounds one coalesced segment's PutObject. A coalesced
// segment serves several concurrent callers, so one caller cancelling its
// request must not abort the write for its peers; each caller still stops
// waiting as soon as its own context ends.
const coalescePutTimeout = 30 * time.Second

// encodedEntry is one compressed payload ready to be concatenated into a
// segment. Compression happens in each caller before entering the coalescer so
// CPU work never serializes under the coalescer's mutex.
type encodedEntry struct {
	data   []byte
	codec  Codec
	crc32c uint32
}

type coalesceKey struct {
	client string
	date   string
}

type coalesceBatch struct {
	key     coalesceKey
	entries []encodedEntry
	bytes   int
	timer   *time.Timer
	done    chan struct{}
	refs    []Ref
	err     error
}

// segmentCoalescer merges concurrent Prepare writes for the same (client, date)
// into a single object-store segment PutObject over a short window, flushing
// early once maxBytes or maxItems is reached. Idle cost is zero: no background
// goroutine runs when no batch is pending.
type segmentCoalescer struct {
	svc      *Service
	window   time.Duration
	maxBytes int
	maxItems int

	mu      sync.Mutex
	pending map[coalesceKey]*coalesceBatch
}

func newSegmentCoalescer(svc *Service, window time.Duration, maxBytes, maxItems int) *segmentCoalescer {
	if window <= 0 {
		return nil
	}
	return &segmentCoalescer{
		svc:      svc,
		window:   window,
		maxBytes: maxBytes,
		maxItems: maxItems,
		pending:  map[coalesceKey]*coalesceBatch{},
	}
}

// submit queues entries for (client, date) and waits until their coalesced
// segment has been written (or ctx ends). An already-full caller bypasses the
// coalescer in pack.go and writes directly.
func (c *segmentCoalescer) submit(ctx context.Context, client, date string, entries []encodedEntry, encodedBytes int) ([]Ref, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ck := coalesceKey{client: client, date: date}
	var flushPrev, flushNow *coalesceBatch

	c.mu.Lock()
	b := c.pending[ck]
	if b != nil && (b.bytes+encodedBytes > c.maxBytes || len(b.entries)+len(entries) > c.maxItems) {
		delete(c.pending, ck)
		if b.timer != nil {
			b.timer.Stop()
		}
		flushPrev = b
		b = nil
	}
	if b == nil {
		b = &coalesceBatch{
			key:  ck,
			done: make(chan struct{}),
		}
		c.pending[ck] = b
	}
	start := len(b.entries)
	b.entries = append(b.entries, entries...)
	end := len(b.entries)
	b.bytes += encodedBytes

	if b.bytes >= c.maxBytes || len(b.entries) >= c.maxItems {
		delete(c.pending, ck)
		if b.timer != nil {
			b.timer.Stop()
		}
		flushNow = b
	} else if b.timer == nil {
		batch := b
		b.timer = time.AfterFunc(c.window, func() { c.timerFlush(ck, batch) })
	}
	c.mu.Unlock()

	// A segment serves several callers, so its write must not end with this
	// caller's context (flush bounds it with coalescePutTimeout instead).
	if flushPrev != nil {
		go c.flush(flushPrev) //nolint:gosec // G118: shared write outlives any one caller's request
	}
	if flushNow != nil {
		go c.flush(flushNow) //nolint:gosec // G118: shared write outlives any one caller's request
	}

	select {
	case <-b.done:
		if b.err != nil {
			return nil, b.err
		}
		return b.refs[start:end], nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *segmentCoalescer) timerFlush(ck coalesceKey, b *coalesceBatch) {
	c.mu.Lock()
	if c.pending[ck] != b {
		c.mu.Unlock()
		return
	}
	delete(c.pending, ck)
	c.mu.Unlock()
	c.flush(b)
}

func (c *segmentCoalescer) flush(b *coalesceBatch) {
	key := "v1/" + clientSegment(b.key.client) + "/" + b.key.date + "/" + c.svc.newID()
	putCtx, cancel := context.WithTimeout(context.Background(), coalescePutTimeout)
	defer cancel()
	b.refs, b.err = c.svc.writeEncodedSegment(putCtx, key, b.entries, b.bytes)
	close(b.done)
}
