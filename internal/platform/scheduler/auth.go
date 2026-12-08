package scheduler

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"hash"
	"io"
	"sync"
)

// DispatchAuthService signs dispatch-job IDs with HMAC-SHA256 so the
// router's callback to /api/dispatch/process can prove it really
// originated from a job the scheduler queued.
//
// Key rotation: Sign always uses the current secret; Verify accepts the
// current one or any previous one. A job signed before FLOWCATALYST_APP_KEY
// was rotated, still on the queue, keeps verifying while the old key is listed
// in FLOWCATALYST_APP_KEY_PREVIOUS, and so does one signed by a scheduler that
// has not been redeployed with the new key yet.
type DispatchAuthService struct {
	current  *hmacSigner
	previous []*hmacSigner
}

type hmacSigner struct {
	pool sync.Pool
}

func newHMACSigner(secret []byte) *hmacSigner {
	key := append([]byte(nil), secret...)
	return &hmacSigner{
		pool: sync.Pool{
			New: func() any { return hmac.New(sha256.New, key) },
		},
	}
}

func (k *hmacSigner) signHex(dst *[sha256.Size * 2]byte, jobID string) {
	mac := k.pool.Get().(hash.Hash)
	mac.Reset()
	_, _ = io.WriteString(mac, jobID)
	var sum [sha256.Size]byte
	mac.Sum(sum[:0])
	k.pool.Put(mac)
	hex.Encode(dst[:], sum[:])
}

// NewDispatchAuthService wires the service with the supplied secret, and the
// secrets it replaced (accepted by Verify, never used to sign).
func NewDispatchAuthService(secret string, previous ...string) *DispatchAuthService {
	s := &DispatchAuthService{current: newHMACSigner([]byte(secret))}
	for _, p := range previous {
		s.previous = append(s.previous, newHMACSigner([]byte(p)))
	}
	return s
}

// Sign returns the hex-encoded HMAC-SHA256 of jobID under the current secret.
func (s *DispatchAuthService) Sign(jobID string) string {
	var hexBuf [sha256.Size * 2]byte
	s.current.signHex(&hexBuf, jobID)
	return string(hexBuf[:])
}

// Verify checks a token against a job ID in constant time, under the current
// secret and then each previous one. previousKey reports that only a previous
// secret matched — the token was signed before a key rotation (or by a
// process still running the old key).
func (s *DispatchAuthService) Verify(jobID, token string) (ok, previousKey bool) {
	var hexBuf [sha256.Size * 2]byte
	tokenBytes := []byte(token)
	s.current.signHex(&hexBuf, jobID)
	if subtle.ConstantTimeCompare(hexBuf[:], tokenBytes) == 1 {
		return true, false
	}
	for _, p := range s.previous {
		p.signHex(&hexBuf, jobID)
		if subtle.ConstantTimeCompare(hexBuf[:], tokenBytes) == 1 {
			return true, true
		}
	}
	return false, false
}
