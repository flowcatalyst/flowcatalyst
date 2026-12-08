package authservice

import (
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
)

func jwtHeader(t *testing.T, tok string) map[string]any {
	t.Helper()
	seg, _, _ := strings.Cut(tok, ".")
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		t.Fatal(err)
	}
	var h map[string]any
	if err := json.Unmarshal(b, &h); err != nil {
		t.Fatal(err)
	}
	return h
}

func mustGen(t *testing.T, alg string) jwtkeys.Key {
	t.Helper()
	k, err := jwtkeys.Generate(alg)
	if err != nil {
		t.Fatal(err)
	}
	return k
}

// newMultiAlg is a service over a Set holding RS256, EdDSA and ML-DSA-65 keys.
func newMultiAlg(t *testing.T) (*AuthService, map[string]jwtkeys.Key) {
	t.Helper()
	keys := map[string]jwtkeys.Key{}
	var signing []jwtkeys.Key
	for _, alg := range []string{jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.MLDSA65} {
		keys[alg] = mustGen(t, alg)
		signing = append(signing, keys[alg])
	}
	return NewWithKeys(DefaultConfig(), jwtkeys.NewStatic(signing, nil), jwtkeys.RS256), keys
}

func pkcs1PEM(t *testing.T, pubPEM string) string {
	t.Helper()
	k, err := jwtkeys.ParsePublic(jwtkeys.RS256, "", []byte(pubPEM))
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(k.Public.(*rsa.PublicKey))}))
}

// The previous key being the CURRENT key (the production misconfiguration
// that published one RSA key under two kids) must publish it once.
func TestPreviousRSAKeyEqualToCurrentIsNotPublishedTwice(t *testing.T) {
	priv, pub := genRSAPEMs(t)
	for name, prev := range map[string]string{"same text": pub, "PKCS#1 spelling": pkcs1PEM(t, pub), "CRLF": strings.ReplaceAll(pub, "\n", "\r\n")} {
		t.Run(name, func(t *testing.T) {
			cfg := DefaultConfig()
			cfg.RSAPrivateKeyPEM = priv
			cfg.RSAPublicKeyPreviousPEM = prev
			svc, err := New(cfg)
			if err != nil {
				t.Fatalf("New: %v", err)
			}
			keys := svc.AllJWKSKeys()
			if len(keys) != 1 {
				t.Fatalf("JWKS has %d keys for one RSA key, want 1", len(keys))
			}
			if keys[0].Kid != svc.KeyID() {
				t.Errorf("published kid %q, signing kid %q", keys[0].Kid, svc.KeyID())
			}
		})
	}
}

// A retired key's kid in the JWKS must be the kid its tokens carry, however its
// PEM is spelled now.
func TestRotatedRSAKeyKeepsItsKid(t *testing.T) {
	oldPriv, oldPub := genRSAPEMs(t)
	oldCfg := DefaultConfig()
	oldCfg.RSAPrivateKeyPEM = oldPriv
	oldSvc, err := New(oldCfg)
	if err != nil {
		t.Fatal(err)
	}
	oldTok, err := oldSvc.GenerateAccessToken(anchorUser())
	if err != nil {
		t.Fatal(err)
	}
	newPriv, _ := genRSAPEMs(t)
	cfg := DefaultConfig()
	cfg.RSAPrivateKeyPEM = newPriv
	cfg.RSAPublicKeyPreviousPEM = pkcs1PEM(t, oldPub)
	svc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	keys := svc.AllJWKSKeys()
	if len(keys) != 2 || keys[1].Kid != jwtHeader(t, oldTok)["kid"] || keys[0].Kid == keys[1].Kid {
		t.Fatalf("JWKS kids = %+v, old token kid %v", keys, jwtHeader(t, oldTok)["kid"])
	}
	if _, err := svc.ValidateToken(oldTok); err != nil {
		t.Errorf("token signed by the retired key no longer validates: %v", err)
	}
}

func TestMismatchedRSAPublicKeyRefused(t *testing.T) {
	priv, _ := genRSAPEMs(t)
	_, otherPub := genRSAPEMs(t)
	cfg := DefaultConfig()
	cfg.RSAPrivateKeyPEM = priv
	cfg.RSAPublicKeyPEM = otherPub
	if _, err := New(cfg); err == nil {
		t.Fatal("New accepted a public key that does not belong to the private key")
	}
}

// Each ID-token alg signs with its own key and kid and verifies against the
// published JWK of that key.
func TestIDTokenPerAlgorithm(t *testing.T) {
	svc, keys := newMultiAlg(t)
	for _, alg := range []string{jwtkeys.RS256, jwtkeys.EdDSA, jwtkeys.MLDSA65} {
		t.Run(alg, func(t *testing.T) {
			nonce := "n-1"
			tok, err := svc.GenerateIDTokenWithRoles(anchorUser(), "clt_rp", &nonce, nil, time.Time{}, alg)
			if err != nil {
				t.Fatalf("mint: %v", err)
			}
			if h := jwtHeader(t, tok); h["alg"] != alg || h["kid"] != keys[alg].KID {
				t.Fatalf("header = %v", h)
			}
			claims := jwt.MapClaims{}
			if _, err := jwt.ParseWithClaims(tok, claims, func(*jwt.Token) (any, error) { return keys[alg].Public, nil },
				jwt.WithValidMethods([]string{alg}), jwt.WithAudience("clt_rp")); err != nil {
				t.Fatalf("verify: %v", err)
			}
			if claims["nonce"] != nonce {
				t.Errorf("nonce = %v", claims["nonce"])
			}
			parts := strings.Split(tok, ".")
			sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
			sig[10] ^= 1
			bad := parts[0] + "." + parts[1] + "." + base64.RawURLEncoding.EncodeToString(sig)
			if _, err := jwt.Parse(bad, func(*jwt.Token) (any, error) { return keys[alg].Public, nil }, jwt.WithValidMethods([]string{alg})); err == nil {
				t.Error("tampered signature verified")
			}
		})
	}
	if got := svc.IDTokenSigningAlgs(); strings.Join(got, ",") != "RS256,EdDSA,ML-DSA-65" {
		t.Errorf("IDTokenSigningAlgs = %v", got)
	}
}

// ML-DSA-65 (a client's access_token_signed_response_alg) and EdDSA (the
// access-token switch) access tokens are platform bearers beside RS256; an
// HS256 token never is, even signed with a key in the Set. ID tokens are told
// apart by audience, whatever their algorithm (TestAccessTokenAlgPerClient).
func TestBearerAlgorithms(t *testing.T) {
	svc, _ := newMultiAlg(t)
	claims := AccessTokenClaims{
		Issuer:    svc.config.Issuer,
		Subject:   "prn_x",
		ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour)),
		Aud:       svc.config.Audience,
		TokenUse:  TokenUseAPI,
	}
	for alg, wantOK := range map[string]bool{jwtkeys.RS256: true, jwtkeys.EdDSA: true, jwtkeys.MLDSA65: true} {
		tok, err := jwtkeys.Sign(svc.keys, alg, claims, nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.ValidateToken(tok); (err == nil) != wantOK {
			t.Errorf("%s bearer: err = %v, want ok=%v", alg, err, wantOK)
		}
	}
}

func TestAccessTokenAlgSwitch(t *testing.T) {
	_, keys := newMultiAlg(t)
	cfg := DefaultConfig()
	cfg.AccessTokenAlg = jwtkeys.EdDSA
	svc := NewWithKeys(cfg, jwtkeys.NewStatic([]jwtkeys.Key{keys[jwtkeys.RS256], keys[jwtkeys.EdDSA]}, nil), jwtkeys.RS256)
	tok, err := svc.GenerateAccessToken(anchorUser())
	if err != nil {
		t.Fatal(err)
	}
	if jwtHeader(t, tok)["alg"] != jwtkeys.EdDSA {
		t.Errorf("access token alg = %v, want EdDSA", jwtHeader(t, tok)["alg"])
	}
	if _, err := svc.ValidateToken(tok); err != nil {
		t.Fatal(err)
	}
	// Client assertions stay RS256 whatever access tokens use.
	ca, err := svc.SignClientAssertion("sub", "https://login.example/token", time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if jwtHeader(t, ca)["alg"] != jwtkeys.RS256 {
		t.Errorf("client assertion alg = %v", jwtHeader(t, ca)["alg"])
	}
	// Without an EdDSA key no token is minted: the configured algorithm is
	// never replaced by RS256.
	only := NewWithKeys(cfg, jwtkeys.NewStatic([]jwtkeys.Key{keys[jwtkeys.RS256]}, nil), jwtkeys.RS256)
	if tok, err := only.GenerateAccessToken(anchorUser()); !errors.Is(err, ErrSigningAlgUnavailable) || tok != "" {
		t.Errorf("without an EdDSA key: tok=%q err=%v, want ErrSigningAlgUnavailable", tok, err)
	}
}

func TestUnavailableIDTokenAlgFailsClosed(t *testing.T) {
	svc := newRS256(t)
	for _, alg := range []string{jwtkeys.MLDSA65, jwtkeys.EdDSA, jwtkeys.HS256, "none"} {
		if svc.SupportsIDTokenAlg(alg) {
			t.Errorf("RSA-only service claims %s", alg)
		}
		if _, err := svc.GenerateIDTokenWithRoles(anchorUser(), "clt_rp", nil, nil, time.Time{}, alg); !errors.Is(err, ErrSigningAlgUnavailable) {
			t.Errorf("%s: err = %v, want ErrSigningAlgUnavailable", alg, err)
		}
	}
}

func TestStaticMLDSAKeyFromConfig(t *testing.T) {
	priv, _ := genRSAPEMs(t)
	mlPEM, err := GenerateMLDSAPrivateKeyPEM()
	if err != nil {
		t.Fatal(err)
	}
	cfg := DefaultConfig()
	cfg.RSAPrivateKeyPEM = priv
	cfg.MLDSAPrivateKeyPEM = string(mlPEM)
	cfg.MLDSAPublicKeyPreviousPEM = func() string {
		k, _ := ParseMLDSAPrivateKey(mlPEM)
		b, _ := jwtkeys.MarshalPublic(k)
		return string(b)
	}() // the current key again: must not be published twice
	svc, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	var akp int
	for _, j := range svc.AllJWKSKeys() {
		if j.Kty == "AKP" {
			akp++
		}
	}
	if akp != 1 {
		t.Errorf("AKP keys = %d, want 1", akp)
	}
	if !svc.SupportsIDTokenAlg(jwtkeys.MLDSA65) {
		t.Error("ML-DSA-65 not offered")
	}
}

func TestMLDSANeedsRSA(t *testing.T) {
	mlPEM, _ := GenerateMLDSAPrivateKeyPEM()
	cfg := DefaultConfig()
	cfg.SecretKey = "dev-secret"
	cfg.MLDSAPrivateKeyPEM = string(mlPEM)
	if _, err := New(cfg); err == nil {
		t.Fatal("HS256 service accepted an ML-DSA key")
	}
}
