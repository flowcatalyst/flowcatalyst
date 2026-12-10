package pgp_test

import (
	"bytes"
	"crypto"
	_ "crypto/sha1"
	_ "crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign/pgp"
)

type pgpVectorFile struct {
	Now          string          `json:"now"`
	PublicKeyAsc string          `json:"publicKeyAsc"`
	Fingerprint  string          `json:"fingerprint"`
	Cases        []pgpVectorCase `json:"cases"`
}

type pgpVectorCase struct {
	Name            string `json:"name"`
	Inline          bool   `json:"inline"`
	PinFingerprint  string `json:"pinFingerprint"`
	SignatureBase64 string `json:"signatureBase64"`
	PayloadBase64   string `json:"payloadBase64"`
	Expect          string `json:"expect"`
}

func TestPGPConformanceVectors(t *testing.T) {
	t.Parallel()
	vecPath := filepath.Join("..", "..", "..", "..", "pkg", "fcsdk", "filesign", "testdata", "pgp.json")
	raw, err := os.ReadFile(vecPath)
	if err != nil {
		t.Fatalf("read pgp.json: %v", err)
	}
	var vf pgpVectorFile
	if err := json.Unmarshal(raw, &vf); err != nil {
		t.Fatalf("unmarshal pgp.json: %v", err)
	}
	now, err := time.Parse(time.RFC3339, vf.Now)
	if err != nil {
		t.Fatalf("parse now: %v", err)
	}
	kr, err := pgp.ParseKeyRing([]byte(vf.PublicKeyAsc))
	if err != nil {
		t.Fatalf("ParseKeyRing: %v", err)
	}

	for _, tc := range vf.Cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			opts := pgp.VerifyOptions{
				KeyRing:    kr,
				VerifyTime: now,
			}
			if tc.PinFingerprint != "" {
				opts.AllowedFingerprints = []string{tc.PinFingerprint}
			}

			sigBytes, err := base64.StdEncoding.DecodeString(tc.SignatureBase64)
			if err != nil {
				t.Fatalf("decode signature: %v", err)
			}
			payloadBytes, err := base64.StdEncoding.DecodeString(tc.PayloadBase64)
			if err != nil {
				t.Fatalf("decode payload: %v", err)
			}

			var (
				res     *pgp.Verified
				content []byte
			)
			if tc.Inline {
				res, content, err = pgp.VerifyInline(sigBytes, opts)
			} else {
				res, err = pgp.VerifyDetached(sigBytes, bytes.NewReader(payloadBytes), opts)
			}

			if tc.Expect == "valid" {
				if err != nil {
					t.Fatalf("expected valid, got err: %v", err)
				}
				if res.Fingerprint != vf.Fingerprint {
					t.Fatalf("fingerprint = %q, want %q", res.Fingerprint, vf.Fingerprint)
				}
				if tc.Inline && len(payloadBytes) > 0 && string(bytes.TrimSpace(content)) != string(bytes.TrimSpace(payloadBytes)) {
					t.Fatalf("content = %q, want %q", content, payloadBytes)
				}
				return
			}
			if err == nil {
				t.Fatalf("expected failure %q, got valid", tc.Expect)
			}
			if got := pgp.ReasonOf(err); got != tc.Expect {
				t.Fatalf("reason = %q (err=%v), want %q", got, err, tc.Expect)
			}
		})
	}
}

func TestPGP_HashPolicyEnforcedAcrossAllPaths(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	keyCfg := &packet.Config{
		Algorithm:   packet.PubKeyAlgoRSA,
		RSABits:     2048,
		DefaultHash: crypto.SHA256,
		Time:        func() time.Time { return now },
	}
	entity, err := openpgp.NewEntity("Partner", "Test", "partner@example.test", keyCfg)
	if err != nil {
		t.Fatalf("NewEntity: %v", err)
	}
	kr := openpgp.EntityList{entity}
	payload := []byte("invoice,100.00")

	// Craft real OpenPGP signatures using an explicit hash (bypassing high-level signers that upgrade weak hashes).
	deterministic := false
	signPacket := func(h crypto.Hash, sigType packet.SignatureType, msg []byte) *packet.Signature {
		sig := &packet.Signature{
			Version:           4,
			SigType:           sigType,
			PubKeyAlgo:        entity.PrivateKey.PubKeyAlgo,
			Hash:              h,
			CreationTime:      now,
			IssuerKeyId:       &entity.PrimaryKey.KeyId,
			IssuerFingerprint: entity.PrimaryKey.Fingerprint,
		}
		hasher := h.New()
		_, _ = hasher.Write(msg)
		signCfg := &packet.Config{
			Time:                                  func() time.Time { return now },
			NonDeterministicSignaturesViaNotation: &deterministic,
		}
		if err := sig.Sign(hasher, entity.PrivateKey, signCfg); err != nil {
			t.Fatalf("sig.Sign(%v): %v", h, err)
		}
		return sig
	}
	makeDetachedBinary := func(h crypto.Hash) []byte {
		var buf bytes.Buffer
		if err := signPacket(h, packet.SigTypeBinary, payload).Serialize(&buf); err != nil {
			t.Fatalf("Serialize(%v): %v", h, err)
		}
		return buf.Bytes()
	}
	makeDetachedArmored := func(h crypto.Hash) []byte {
		var buf bytes.Buffer
		aw, err := armor.Encode(&buf, openpgp.SignatureType, nil)
		if err != nil {
			t.Fatalf("armor.Encode: %v", err)
		}
		if err := signPacket(h, packet.SigTypeBinary, payload).Serialize(aw); err != nil {
			t.Fatalf("Serialize(%v): %v", h, err)
		}
		if err := aw.Close(); err != nil {
			t.Fatalf("armor close: %v", err)
		}
		return buf.Bytes()
	}
	hashHeaderName := func(h crypto.Hash) string {
		//exhaustive:ignore
		switch h {
		case crypto.MD5:
			return "MD5"
		case crypto.SHA1:
			return "SHA1"
		case crypto.SHA224:
			return "SHA224"
		case crypto.SHA256:
			return "SHA256"
		default:
			return h.String()
		}
	}
	makeClearsigned := func(h crypto.Hash) []byte {
		var sigBuf bytes.Buffer
		aw, err := armor.Encode(&sigBuf, openpgp.SignatureType, nil)
		if err != nil {
			t.Fatalf("armor.Encode: %v", err)
		}
		if err := signPacket(h, packet.SigTypeText, payload).Serialize(aw); err != nil {
			t.Fatalf("Serialize(%v): %v", h, err)
		}
		if err := aw.Close(); err != nil {
			t.Fatalf("armor close: %v", err)
		}
		var out bytes.Buffer
		out.WriteString("-----BEGIN PGP SIGNED MESSAGE-----\nHash: " + hashHeaderName(h) + "\n\n")
		out.Write(payload)
		out.WriteByte('\n')
		out.Write(sigBuf.Bytes())
		out.WriteByte('\n')
		return out.Bytes()
	}
	makeBinaryInline := func(h crypto.Hash) []byte {
		var buf bytes.Buffer
		ops := &packet.OnePassSignature{
			Version:    3,
			SigType:    packet.SigTypeBinary,
			Hash:       h,
			PubKeyAlgo: entity.PrivateKey.PubKeyAlgo,
			KeyId:      entity.PrimaryKey.KeyId,
			IsLast:     true,
		}
		if err := ops.Serialize(&buf); err != nil {
			t.Fatalf("ops.Serialize: %v", err)
		}
		lit, err := packet.SerializeLiteral(nopWriteCloser{&buf}, true, "data.csv", uint32(now.Unix()))
		if err != nil {
			t.Fatalf("SerializeLiteral: %v", err)
		}
		if _, err := lit.Write(payload); err != nil {
			t.Fatalf("lit.Write: %v", err)
		}
		if err := lit.Close(); err != nil {
			t.Fatalf("lit.Close: %v", err)
		}
		if err := signPacket(h, packet.SigTypeBinary, payload).Serialize(&buf); err != nil {
			t.Fatalf("sig.Serialize: %v", err)
		}
		return buf.Bytes()
	}

	// Weak hash (SHA-224) is always refused across detached (armored & binary), clearsign, and binary inline.
	for _, weakHash := range []crypto.Hash{crypto.SHA224} {
		opts := pgp.VerifyOptions{KeyRing: kr, VerifyTime: now, AllowLegacySHA1: true}
		if _, err := pgp.VerifyDetached(makeDetachedArmored(weakHash), bytes.NewReader(payload), opts); pgp.ReasonOf(err) != pgp.ReasonUnsupportedAlg {
			t.Errorf("detached armored %v: got err=%v (reason=%q), want %q", weakHash, err, pgp.ReasonOf(err), pgp.ReasonUnsupportedAlg)
		}
		if _, err := pgp.VerifyDetached(makeDetachedBinary(weakHash), bytes.NewReader(payload), opts); pgp.ReasonOf(err) != pgp.ReasonUnsupportedAlg {
			t.Errorf("detached binary %v: got err=%v (reason=%q), want %q", weakHash, err, pgp.ReasonOf(err), pgp.ReasonUnsupportedAlg)
		}
		if _, _, err := pgp.VerifyInline(makeClearsigned(weakHash), opts); pgp.ReasonOf(err) != pgp.ReasonUnsupportedAlg {
			t.Errorf("clearsigned %v: got err=%v (reason=%q), want %q", weakHash, err, pgp.ReasonOf(err), pgp.ReasonUnsupportedAlg)
		}
		if _, _, err := pgp.VerifyInline(makeBinaryInline(weakHash), opts); pgp.ReasonOf(err) != pgp.ReasonUnsupportedAlg {
			t.Errorf("binary inline %v: got err=%v (reason=%q), want %q", weakHash, err, pgp.ReasonOf(err), pgp.ReasonUnsupportedAlg)
		}
	}

	// SHA-1 is refused by default across all paths, and allowed only when AllowLegacySHA1 is true.
	strictOpts := pgp.VerifyOptions{KeyRing: kr, VerifyTime: now, AllowLegacySHA1: false}
	legacyOpts := pgp.VerifyOptions{KeyRing: kr, VerifyTime: now, AllowLegacySHA1: true}

	sha1Armored := makeDetachedArmored(crypto.SHA1)
	if _, err := pgp.VerifyDetached(sha1Armored, bytes.NewReader(payload), strictOpts); pgp.ReasonOf(err) != pgp.ReasonUnsupportedAlg {
		t.Errorf("detached armored SHA1 strict: got err=%v (reason=%q), want %q", err, pgp.ReasonOf(err), pgp.ReasonUnsupportedAlg)
	}
	if _, err := pgp.VerifyDetached(sha1Armored, bytes.NewReader(payload), legacyOpts); err != nil {
		t.Errorf("detached armored SHA1 legacy: unexpected err=%v", err)
	}

	sha1Clear := makeClearsigned(crypto.SHA1)
	if _, _, err := pgp.VerifyInline(sha1Clear, strictOpts); pgp.ReasonOf(err) != pgp.ReasonUnsupportedAlg {
		t.Errorf("clearsigned SHA1 strict: got err=%v (reason=%q), want %q", err, pgp.ReasonOf(err), pgp.ReasonUnsupportedAlg)
	}
	if _, _, err := pgp.VerifyInline(sha1Clear, legacyOpts); err != nil {
		t.Errorf("clearsigned SHA1 legacy: unexpected err=%v", err)
	}

	sha1Binary := makeBinaryInline(crypto.SHA1)
	if _, _, err := pgp.VerifyInline(sha1Binary, strictOpts); pgp.ReasonOf(err) != pgp.ReasonUnsupportedAlg {
		t.Errorf("binary inline SHA1 strict: got err=%v (reason=%q), want %q", err, pgp.ReasonOf(err), pgp.ReasonUnsupportedAlg)
	}
	if _, _, err := pgp.VerifyInline(sha1Binary, legacyOpts); err != nil {
		t.Errorf("binary inline SHA1 legacy: unexpected err=%v", err)
	}

	// SHA-256 passes under strict policy across all paths.
	if _, err := pgp.VerifyDetached(makeDetachedArmored(crypto.SHA256), bytes.NewReader(payload), strictOpts); err != nil {
		t.Errorf("detached armored SHA256: %v", err)
	}
	if _, _, err := pgp.VerifyInline(makeClearsigned(crypto.SHA256), strictOpts); err != nil {
		t.Errorf("clearsigned SHA256: %v", err)
	}
	if _, _, err := pgp.VerifyInline(makeBinaryInline(crypto.SHA256), strictOpts); err != nil {
		t.Errorf("binary inline SHA256: %v", err)
	}
}

type nopWriteCloser struct{ *bytes.Buffer }

func (nopWriteCloser) Close() error { return nil }
