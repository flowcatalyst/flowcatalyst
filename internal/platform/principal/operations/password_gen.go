package operations

import (
	"crypto/rand"
	"encoding/base64"
	"sync"
	"time"
)

// GenerateStrongPassword returns a cryptographically random 32-character
// URL-safe password (192 bits of entropy) suitable for synthetic/smoke users
// and admin-generated initial passwords. The returned string contains only
// unpadded base64url characters, avoiding shell/dotenv escaping hazards.
func GenerateStrongPassword() (string, error) {
	b := make([]byte, 24)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// generatedPasswordStash holds one-shot plaintext generated passwords keyed by
// principal id — mirrors developer_credential.go's devSecretStash so the
// plaintext is returned once on the create/reset response and never persisted.
var generatedPasswordStash sync.Map

type generatedPasswordEntry struct {
	plaintext string
	storedAt  time.Time
}

const generatedPasswordStashTTL = 2 * time.Minute

func stashGeneratedPassword(principalID, value string) {
	now := time.Now().UTC()
	generatedPasswordStash.Range(func(k, v any) bool {
		if e, ok := v.(generatedPasswordEntry); ok && now.Sub(e.storedAt) >= generatedPasswordStashTTL {
			generatedPasswordStash.Delete(k)
		}
		return true
	})
	generatedPasswordStash.Store(principalID, generatedPasswordEntry{plaintext: value, storedAt: now})
}

// PopGeneratedPassword retrieves and deletes the one-shot generated plaintext
// password for principalID. Returns ("", false) when none was stashed or it
// has expired.
func PopGeneratedPassword(principalID string) (string, bool) {
	v, ok := generatedPasswordStash.LoadAndDelete(principalID)
	if !ok {
		return "", false
	}
	e, ok := v.(generatedPasswordEntry)
	if !ok || time.Now().UTC().Sub(e.storedAt) >= generatedPasswordStashTTL {
		return "", false
	}
	return e.plaintext, true
}
