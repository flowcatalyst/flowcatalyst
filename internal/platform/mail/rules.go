package mail

import (
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Fingerprint is a delivery's repeat-protection key (docs/mail-spec.md section 5.3): SHA-256 over
// the application code, the client id ("" for none), the type code, the recipient in lower case,
// the subject and the two bodies, each written as its byte length (4 bytes, big-endian) and its
// bytes, so no two different tuples share an encoding.
func Fingerprint(appCode, clientID, typeCode, recipientLower, subject, text, html string) []byte {
	h := sha256.New()
	var n [4]byte
	for _, f := range []string{appCode, clientID, typeCode, recipientLower, subject, text, html} {
		binary.BigEndian.PutUint32(n[:], uint32(len(f))) //nolint:gosec // bounded by the item limits
		h.Write(n[:])
		h.Write([]byte(f))
	}
	return h.Sum(nil)
}

// The bounds of an item (docs/mail-spec.md section 4.1).
const (
	MaxBatchItems      = 1000
	MaxRecipients      = 50
	MaxAddress         = 254
	MaxLocalPart       = 64
	MaxDisplayName     = 100
	MaxSubject         = 255
	MaxReference       = 255
	MaxCorrelationID   = 100
	MaxIdempotencyKey  = 100
	MaxBodyBytes       = 256 * 1024
	MaxSenderCode      = 64
	MaxMessageIDLength = 64
)

// CheckAddress applies the framework contract's address rule (its section 3): ASCII, at most 254
// characters, one @, a local part of 1 to 64, a domain with a dot and no empty label, no white
// space, no control character, none of <>()[],;:\". The error never quotes the address.
func CheckAddress(a string) error {
	if a == "" || len(a) > MaxAddress {
		return errors.New("an address is 1 to 254 characters")
	}
	for i := 0; i < len(a); i++ {
		c := a[i]
		if c >= 0x80 || c <= 0x20 || c == 0x7f || strings.IndexByte(`<>()[],;:\"`, c) >= 0 {
			return errors.New("an address is ASCII with no space, control character or <>()[],;:\\\"")
		}
	}
	local, domain, ok := strings.Cut(a, "@")
	if !ok || strings.Contains(domain, "@") {
		return errors.New("an address has one @")
	}
	if local == "" || len(local) > MaxLocalPart {
		return errors.New("an address's local part is 1 to 64 characters")
	}
	if !strings.Contains(domain, ".") {
		return errors.New("an address's domain has a dot")
	}
	if slices.Contains(strings.Split(domain, "."), "") {
		return errors.New("an address's domain has no empty label")
	}
	return nil
}

// CheckText checks a one-line text: at most maxRunes code points, valid UTF-8, no control
// character (a line break included).
func CheckText(s string, maxRunes int) error {
	if !utf8.ValidString(s) {
		return errors.New("is not UTF-8")
	}
	if utf8.RuneCountInString(s) > maxRunes {
		return errors.New("is too long")
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return errors.New("holds a control character or a line break")
		}
	}
	return nil
}

// SenderCodeValid reports whether a sender code is [a-z][a-z0-9-]*, at most 64.
func SenderCodeValid(code string) bool {
	if code == "" || len(code) > MaxSenderCode || code[0] < 'a' || code[0] > 'z' {
		return false
	}
	for i := 1; i < len(code); i++ {
		c := code[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}
