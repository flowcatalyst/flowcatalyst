package jwtkeys

import (
	"crypto/ed25519"
	"crypto/rsa"
	"encoding/base64"
	"math/big"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

var all = []string{RS256, EdDSA, MLDSA65, HS256}

func gen(t *testing.T, alg string) Key {
	t.Helper()
	k, err := Generate(alg)
	if err != nil {
		t.Fatalf("generate %s: %v", alg, err)
	}
	return k
}

func claims() jwt.MapClaims {
	return jwt.MapClaims{"sub": "prn_1", "exp": time.Now().Add(time.Hour).Unix()}
}

func TestGenerateMarshalParseRoundTrip(t *testing.T) {
	for _, alg := range all {
		t.Run(alg, func(t *testing.T) {
			k := gen(t, alg)
			priv, err := MarshalPrivate(k)
			if err != nil {
				t.Fatal(err)
			}
			back, err := ParsePrivate(alg, k.KID, priv)
			if err != nil {
				t.Fatal(err)
			}
			if !SamePublic(k.Public, back.Public) {
				t.Fatal("public key changed across marshal/parse")
			}
			if alg != HS256 {
				pub, err := MarshalPublic(k)
				if err != nil {
					t.Fatal(err)
				}
				vo, err := ParsePublic(alg, k.KID, pub)
				if err != nil || !SamePublic(k.Public, vo.Public) || vo.Private != nil {
					t.Fatalf("public round trip: %v", err)
				}
			}
			// Signs with the parsed key; verifies with the original.
			set := NewStatic([]Key{back}, nil)
			tok, err := Sign(set, alg, claims(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := jwt.Parse(tok, Keyfunc(NewStatic(nil, []Key{k}), []string{alg}), jwt.WithValidMethods([]string{alg})); err != nil {
				t.Fatalf("verify: %v", err)
			}
		})
	}
}

func TestGeneratedRSAIs3072Bits(t *testing.T) {
	if n := gen(t, RS256).Public.(*rsa.PublicKey).N.BitLen(); n != RSABits {
		t.Errorf("RSA modulus %d bits, want %d", n, RSABits)
	}
}

func TestParseRefusesWrongAlgorithm(t *testing.T) {
	rsaPriv, _ := MarshalPrivate(gen(t, RS256))
	edPriv, _ := MarshalPrivate(gen(t, EdDSA))
	for _, c := range []struct {
		alg  string
		data []byte
	}{{EdDSA, rsaPriv}, {MLDSA65, rsaPriv}, {RS256, edPriv}, {MLDSA65, edPriv}, {HS256, []byte("short")}} {
		if _, err := ParsePrivate(c.alg, "", c.data); err == nil {
			t.Errorf("ParsePrivate(%s) accepted a key of another algorithm", c.alg)
		}
	}
}

// An attacker who knows a published key must not get a token accepted by
// switching its alg: the Keyfunc offers only keys of the token's alg, from the
// algs the verifier accepts.
func TestKeyfuncRefusesAlgorithmConfusion(t *testing.T) {
	rsaKey := gen(t, RS256)
	hsKey := gen(t, HS256)
	set := NewStatic([]Key{rsaKey, hsKey}, nil)
	accept := []string{RS256, HS256}

	// HS256 token whose HMAC key is the RSA public key's PEM (the classic attack).
	pubPEM, _ := MarshalPublic(rsaKey)
	forged := jwt.NewWithClaims(jwt.SigningMethodHS256, claims())
	forged.Header["kid"] = rsaKey.KID
	s, _ := forged.SignedString(pubPEM)
	if _, err := jwt.Parse(s, Keyfunc(set, accept), jwt.WithValidMethods(accept)); err == nil {
		t.Fatal("HS256 token keyed with the RSA public key verified")
	}
	// Same forgery without a kid: matches every HS256 key, none of which is the PEM.
	forged = jwt.NewWithClaims(jwt.SigningMethodHS256, claims())
	s, _ = forged.SignedString(pubPEM)
	if _, err := jwt.Parse(s, Keyfunc(set, accept), jwt.WithValidMethods(accept)); err == nil {
		t.Fatal("kid-less HS256 forgery verified")
	}
	// alg none.
	none := jwt.NewWithClaims(jwt.SigningMethodNone, claims())
	s, _ = none.SignedString(jwt.UnsafeAllowNoneSignatureType)
	if _, err := jwt.Parse(s, Keyfunc(set, accept), jwt.WithValidMethods(accept)); err == nil {
		t.Fatal("alg none verified")
	}
	// A genuine token of an alg the verifier does not accept.
	ed := gen(t, EdDSA)
	s, _ = Sign(NewStatic([]Key{ed}, nil), EdDSA, claims(), nil)
	if _, err := jwt.Parse(s, Keyfunc(NewStatic(nil, []Key{ed}), []string{RS256}), jwt.WithValidMethods([]string{RS256})); err == nil {
		t.Fatal("EdDSA token verified by an RS256-only verifier")
	}
}

func TestKeyfuncSelectsByKid(t *testing.T) {
	a, b := gen(t, EdDSA), gen(t, EdDSA)
	set := NewStatic([]Key{a}, []Key{b})
	tokB, _ := Sign(NewStatic([]Key{b}, nil), EdDSA, claims(), nil)
	if _, err := jwt.Parse(tokB, Keyfunc(set, []string{EdDSA}), jwt.WithValidMethods([]string{EdDSA})); err != nil {
		t.Fatalf("retired key's token: %v", err)
	}
	// A kid naming a key that is not in the set fails even if another key would verify.
	other := jwt.NewWithClaims(jwt.SigningMethodEdDSA, claims())
	other.Header["kid"] = "unknown"
	s, _ := other.SignedString(a.Private)
	if _, err := jwt.Parse(s, Keyfunc(set, []string{EdDSA}), jwt.WithValidMethods([]string{EdDSA})); err == nil {
		t.Fatal("token with an unknown kid verified")
	}
}

func TestStaticDropsDuplicateKeys(t *testing.T) {
	k := gen(t, RS256)
	dup := k
	dup.KID = "other-kid"
	set := NewStatic([]Key{k}, []Key{dup})
	if got := len(set.Published()); got != 1 {
		t.Fatalf("published %d keys for one key", got)
	}
	if set.Published()[0].KID != k.KID {
		t.Error("the signing key's kid did not win")
	}
}

func TestPublishedOrderAndNoHMAC(t *testing.T) {
	set := NewStatic([]Key{gen(t, HS256), gen(t, MLDSA65), gen(t, EdDSA), gen(t, RS256)}, nil)
	var got []string
	for _, k := range set.Published() {
		got = append(got, k.Alg)
	}
	if strings.Join(got, ",") != "RS256,EdDSA,ML-DSA-65" {
		t.Errorf("published %v", got)
	}
}

// RFC 7638 §3.1's worked example.
func TestThumbprintRFC7638RSAVector(t *testing.T) {
	n, _ := base64.RawURLEncoding.DecodeString("0vx7agoebGcQSuuPiLJXZptN9nndrQmbXEps2aiAFbWhM78LhWx4cbbfAAtVT86zwu1RK7aPFFxuhDR1L6tSoc_BJECPebWKRXjBZCiFV4n3oknjhMstn64tZ_2W-5JsGY4Hc5n9yBXArwl93lqt7_RN5w6Cf0h4QyQ5v-65YGjQR0_FDW2QvzqY368QQMicAtaSqzs8KJZgnYb9c7d0zgdAZHzu6qMQvRL5hajrn1n91CbOpbISD08qNLyrdkt-bFTWhAI4vMQFh6WeZu0fM4lFd2NcRwr3XPksINHaQ-G_xBniIqbw0Ls1jF44-csFCur-kEgU8awapJzKnqDKgw")
	pub := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: 65537}
	got, err := Thumbprint(pub)
	if err != nil {
		t.Fatal(err)
	}
	if want := "NzbLsXh8uDCcd-6MNwXF4W_7noWXFZAfHkxZsRGC9Xs"; got != want {
		t.Errorf("thumbprint %s, want %s", got, want)
	}
}

// RFC 8037 Appendix A.3.
func TestThumbprintRFC8037Ed25519Vector(t *testing.T) {
	x, _ := base64.RawURLEncoding.DecodeString("11qYAYKxCrfVS_7TyWQHOg7hcvPapiMlrwIaaPcHURo")
	got, err := Thumbprint(ed25519.PublicKey(x))
	if err != nil {
		t.Fatal(err)
	}
	if want := "kPrK_qmxVWaYVA9wwBF6Iuo3vVzz7TxHCTwXBygrS4k"; got != want {
		t.Errorf("thumbprint %s, want %s", got, want)
	}
}

func TestPublicJWKShapes(t *testing.T) {
	for alg, kty := range map[string]string{RS256: "RSA", EdDSA: "OKP", MLDSA65: "AKP"} {
		j, err := PublicJWK(gen(t, alg))
		if err != nil || j.Kty != kty || j.Alg != alg || j.Use != "sig" {
			t.Errorf("%s JWK = %+v, %v", alg, j, err)
		}
	}
	if _, err := PublicJWK(gen(t, HS256)); err == nil {
		t.Error("an HMAC key was exported as a JWK")
	}
}
