package filesign_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/flowcatalyst/go-sdk/filesign"
)

type fcsigVector struct {
	JWKS  json.RawMessage `json:"jwks"`
	Cases []struct {
		Name             string            `json:"name"`
		Policy           string            `json:"policy"`
		ExpectedIssuer   string            `json:"expectedIssuer"`
		ExpectedClientID string            `json:"expectedClientId"`
		ExpectedPurpose  string            `json:"expectedPurpose"`
		Envelope         json.RawMessage   `json:"envelope"`
		Files            map[string]string `json:"files"`
		Expect           string            `json:"expect"`
		ExpectHybrid     bool              `json:"expectHybrid"`
	} `json:"cases"`
}

type zipVector struct {
	JWKS  json.RawMessage `json:"jwks"`
	Cases []struct {
		Name             string `json:"name"`
		Policy           string `json:"policy"`
		ExpectedClientID string `json:"expectedClientId"`
		ExpectedPurpose  string `json:"expectedPurpose"`
		ZipBase64        string `json:"zipBase64"`
		Expect           string `json:"expect"`
		ExpectHybrid     bool   `json:"expectHybrid"`
	} `json:"cases"`
}

func TestVectors_FcSigV1(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("testdata", "fcsig-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v fcsigVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	ks, err := filesign.ParseJWKS(v.JWKS)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			decoded := make(map[string][]byte, len(c.Files))
			for p, b64 := range c.Files {
				b, err := base64.StdEncoding.DecodeString(b64)
				if err != nil {
					t.Fatal(err)
				}
				decoded[p] = b
			}
			vm, err := filesign.VerifyFiles(
				t.Context(),
				ks,
				c.Envelope,
				func(p string) (io.ReadCloser, error) {
					b, ok := decoded[p]
					if !ok {
						return nil, http.ErrMissingFile
					}
					return io.NopCloser(bytes.NewReader(b)), nil
				},
				filesign.VerifyOptions{
					Policy:           filesign.Policy(c.Policy),
					ExpectedIssuer:   c.ExpectedIssuer,
					ExpectedClientID: c.ExpectedClientID,
					ExpectedPurpose:  c.ExpectedPurpose,
				},
			)
			got := "valid"
			if err != nil {
				got = filesign.ReasonOf(err)
			}
			if got != c.Expect {
				t.Fatalf("got %q (%v), want %q", got, err, c.Expect)
			}
			if got == "valid" && vm.Hybrid != c.ExpectHybrid {
				t.Fatalf("Hybrid=%v, want %v", vm.Hybrid, c.ExpectHybrid)
			}
		})
	}
}

func TestVectors_ZipV1(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("testdata", "zip-v1.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v zipVector
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	ks, err := filesign.ParseJWKS(v.JWKS)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Cases {
		t.Run(c.Name, func(t *testing.T) {
			t.Parallel()
			zb, err := base64.StdEncoding.DecodeString(c.ZipBase64)
			if err != nil {
				t.Fatal(err)
			}
			vm, err := filesign.VerifySignedZipBytes(t.Context(), zb, ks, filesign.VerifyOptions{
				Policy:           filesign.Policy(c.Policy),
				ExpectedClientID: c.ExpectedClientID,
				ExpectedPurpose:  c.ExpectedPurpose,
			})
			got := "valid"
			if err != nil {
				got = filesign.ReasonOf(err)
			}
			if got != c.Expect {
				t.Fatalf("got %q (%v), want %q", got, err, c.Expect)
			}
			if got == "valid" && vm.Hybrid != c.ExpectHybrid {
				t.Fatalf("Hybrid=%v, want %v", vm.Hybrid, c.ExpectHybrid)
			}
		})
	}
}
