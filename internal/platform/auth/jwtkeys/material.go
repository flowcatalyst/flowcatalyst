package jwtkeys

import (
	"crypto/ed25519"
	"crypto/mldsa"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"

	"github.com/golang-jwt/jwt/v5"
)

// RSABits is the size of every RSA key the platform generates.
const RSABits = 3072

// hmacKeyLen is the size of a generated HS256 key (256 bits).
const hmacKeyLen = 32

// Generate makes a fresh key for alg; the kid is the RFC 7638 thumbprint for
// an asymmetric key and a random id for HS256.
func Generate(alg string) (Key, error) {
	var priv, pub any
	switch alg {
	case RS256:
		k, err := rsa.GenerateKey(rand.Reader, RSABits)
		if err != nil {
			return Key{}, err
		}
		priv, pub = k, &k.PublicKey
	case EdDSA:
		p, k, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return Key{}, err
		}
		priv, pub = k, p
	case MLDSA65:
		k, err := mldsa.GenerateKey(mldsa.MLDSA65())
		if err != nil {
			return Key{}, err
		}
		priv, pub = k, k.PublicKey()
	case HS256:
		b := make([]byte, hmacKeyLen)
		_, _ = rand.Read(b)
		id := make([]byte, 12)
		_, _ = rand.Read(id)
		return Key{KID: "hs-" + fmt.Sprintf("%x", id), Alg: HS256, Private: b, Public: b}, nil
	default:
		return Key{}, fmt.Errorf("jwtkeys: cannot generate %q", alg)
	}
	kid, err := Thumbprint(pub)
	if err != nil {
		return Key{}, err
	}
	return Key{KID: kid, Alg: alg, Private: priv, Public: pub}, nil
}

// MarshalPrivate encodes a key's private half for storage: PKCS#8 PEM for an
// asymmetric key (ML-DSA in seed form), the raw bytes for HS256.
func MarshalPrivate(k Key) ([]byte, error) {
	if b, ok := k.Private.([]byte); ok {
		return append([]byte(nil), b...), nil
	}
	der, err := x509.MarshalPKCS8PrivateKey(k.Private)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), nil
}

// MarshalPublic is an asymmetric key's PKIX "PUBLIC KEY" PEM (nil for HS256).
func MarshalPublic(k Key) ([]byte, error) {
	if _, ok := k.Public.([]byte); ok {
		return nil, nil
	}
	der, err := x509.MarshalPKIXPublicKey(k.Public)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}

// ParsePrivate decodes what MarshalPrivate wrote (or a configured PEM: PKCS#1
// or PKCS#8 RSA, PKCS#8 Ed25519 or ML-DSA-65) as a key of alg.
func ParsePrivate(alg, kid string, data []byte) (Key, error) {
	if alg == HS256 {
		if len(data) < hmacKeyLen {
			return Key{}, errors.New("jwtkeys: HS256 key shorter than 256 bits")
		}
		b := append([]byte(nil), data...)
		return Key{KID: kid, Alg: alg, Private: b, Public: b}, nil
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return Key{}, errors.New("jwtkeys: no PEM block found")
	}
	var priv any
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		priv = k
	} else {
		priv, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return Key{}, fmt.Errorf("jwtkeys: %w", err)
		}
	}
	var pub any
	switch k := priv.(type) {
	case *rsa.PrivateKey:
		if alg != RS256 {
			return Key{}, fmt.Errorf("jwtkeys: an RSA key cannot sign %s", alg)
		}
		pub = &k.PublicKey
	case ed25519.PrivateKey:
		if alg != EdDSA {
			return Key{}, fmt.Errorf("jwtkeys: an Ed25519 key cannot sign %s", alg)
		}
		pub = k.Public().(ed25519.PublicKey)
	case *mldsa.PrivateKey:
		if alg != MLDSA65 || k.PublicKey().Parameters() != mldsa.MLDSA65() {
			return Key{}, fmt.Errorf("jwtkeys: an %s key cannot sign %s", k.PublicKey().Parameters(), alg)
		}
		pub = k.PublicKey()
	default:
		return Key{}, fmt.Errorf("jwtkeys: unsupported private key %T", priv)
	}
	return Key{KID: kid, Alg: alg, Private: priv, Public: pub}, nil
}

// ParsePublic decodes a PKIX (or, for RSA, PKCS#1) public-key PEM as a
// verify-only key of alg.
func ParsePublic(alg, kid string, data []byte) (Key, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return Key{}, errors.New("jwtkeys: no PEM block found")
	}
	var pub any
	if k, err := x509.ParsePKCS1PublicKey(block.Bytes); err == nil {
		pub = k
	} else if pub, err = x509.ParsePKIXPublicKey(block.Bytes); err != nil {
		return Key{}, fmt.Errorf("jwtkeys: %w", err)
	}
	ok := false
	switch k := pub.(type) {
	case *rsa.PublicKey:
		ok = alg == RS256
	case ed25519.PublicKey:
		ok = alg == EdDSA
	case *mldsa.PublicKey:
		ok = alg == MLDSA65 && k.Parameters() == mldsa.MLDSA65()
	}
	if !ok {
		return Key{}, fmt.Errorf("jwtkeys: a %T is not a %s key", pub, alg)
	}
	return Key{KID: kid, Alg: alg, Public: pub}, nil
}

// ─── ML-DSA signing method ───────────────────────────────────────────────

// signingMethodMLDSA is a golang-jwt SigningMethod for one ML-DSA parameter
// set: pure ML-DSA over the JWS signing input with an empty context (RFC 9802 §2).
type signingMethodMLDSA struct {
	name   string
	params mldsa.Parameters
}

// SigningMethodMLDSA65 signs and verifies JWS alg "ML-DSA-65".
var SigningMethodMLDSA65 = &signingMethodMLDSA{name: MLDSA65, params: mldsa.MLDSA65()}

func init() {
	// Registration lets jwt.Parse resolve the alg header. Every platform
	// verifier pins its accepted algorithms with jwt.WithValidMethods.
	jwt.RegisterSigningMethod(MLDSA65, func() jwt.SigningMethod { return SigningMethodMLDSA65 })
}

func (m *signingMethodMLDSA) Alg() string { return m.name }

func (m *signingMethodMLDSA) Sign(signingString string, key any) ([]byte, error) {
	sk, ok := key.(*mldsa.PrivateKey)
	if !ok {
		return nil, fmt.Errorf("%w: ML-DSA signing needs *mldsa.PrivateKey, got %T", jwt.ErrInvalidKeyType, key)
	}
	if sk.PublicKey().Parameters() != m.params {
		return nil, fmt.Errorf("%w: key is %s, algorithm is %s", jwt.ErrInvalidKey, sk.PublicKey().Parameters(), m.name)
	}
	return sk.Sign(nil, []byte(signingString), nil)
}

func (m *signingMethodMLDSA) Verify(signingString string, sig []byte, key any) error {
	pk, ok := key.(*mldsa.PublicKey)
	if !ok {
		return fmt.Errorf("%w: ML-DSA verification needs *mldsa.PublicKey, got %T", jwt.ErrInvalidKeyType, key)
	}
	if pk.Parameters() != m.params {
		return fmt.Errorf("%w: key is %s, algorithm is %s", jwt.ErrInvalidKey, pk.Parameters(), m.name)
	}
	if err := mldsa.Verify(pk, []byte(signingString), sig, nil); err != nil {
		return jwt.ErrSignatureInvalid
	}
	return nil
}
