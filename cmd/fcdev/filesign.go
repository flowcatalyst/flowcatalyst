package main

import (
	"bytes"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/filesign/pgp"
	"github.com/flowcatalyst/go-sdk/filesign"
	"github.com/flowcatalyst/go-sdk/filesign/cms"
)

func newFileSignCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "filesign",
		Short: "Sign and verify exported files (fc-file-sig/v1 PQ-hybrid, SAP CMS/PKCS#7, OpenPGP)",
		Long: `Sign outbound exports in fc-file-sig/v1 (single/multi-file detached sidecar or
signed ZIP bundle, with classical EdDSA/RS256 defaults and opt-in ML-DSA-65 PQ hybrid)
and verify inbound files signed with fc-file-sig/v1, SAP SSF CMS/PKCS#7 (.p7s/.p7m),
or OpenPGP (.asc/.sig).`,
	}
	cmd.AddCommand(newFileSignKeygenCmd())
	cmd.AddCommand(newFileSignSignCmd())
	cmd.AddCommand(newFileSignVerifyCmd())
	cmd.AddCommand(newFileSignVerifyCMSCmd())
	cmd.AddCommand(newFileSignVerifyPGPCmd())
	return cmd
}

func newFileSignKeygenCmd() *cobra.Command {
	var (
		alg, kid, outDir string
		force            bool
	)
	cmd := &cobra.Command{
		Use:   "keygen",
		Short: "Generate a file-signing keypair (ed25519, rsa, or ml-dsa-65) and public JWKS",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if kid == "" {
				return errors.New("--kid is required")
			}
			var (
				sk  *filesign.SigningKey
				err error
			)
			switch strings.ToLower(strings.TrimSpace(alg)) {
			case "ed25519", "eddsa":
				sk, err = filesign.GenerateEd25519Key(kid)
			case "rsa", "rs256":
				sk, err = filesign.GenerateRSAKey(kid, 2048)
			case "ml-dsa-65", "mldsa65":
				sk, err = filesign.GenerateMLDSA65Key(kid)
			default:
				return fmt.Errorf("unsupported --alg %q (want ed25519, rsa, or ml-dsa-65)", alg)
			}
			if err != nil {
				return err
			}
			pemBytes, err := sk.MarshalPrivateKeyPEM()
			if err != nil {
				return err
			}
			ks, err := filesign.KeySetFromSigners(sk)
			if err != nil {
				return err
			}
			jwksBytes, err := ks.MarshalJWKS()
			if err != nil {
				return err
			}
			if outDir == "" {
				outDir = "."
			}
			if err := os.MkdirAll(outDir, 0o700); err != nil {
				return err
			}
			privPath := filepath.Join(outDir, kid+".key.pem")
			jwksPath := filepath.Join(outDir, kid+".jwks.json")
			if err := writePrivateKeyFile(privPath, pemBytes, force); err != nil {
				return err
			}
			if err := os.WriteFile(jwksPath, append(jwksBytes, '\n'), 0o600); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "generated %s key %q:\n  private: %s\n  jwks:    %s\n", sk.Alg, sk.KID, privPath, jwksPath)
			return nil
		},
	}
	cmd.Flags().StringVar(&alg, "alg", "ed25519", "Key algorithm: ed25519, rsa, or ml-dsa-65")
	cmd.Flags().StringVar(&kid, "kid", "", "Key identifier (e.g. export-ed-2026)")
	cmd.Flags().StringVar(&outDir, "out", ".", "Output directory for <kid>.key.pem and <kid>.jwks.json")
	cmd.Flags().BoolVar(&force, "force", false, "Overwrite existing <kid>.key.pem if present")
	return cmd
}

func writePrivateKeyFile(path string, data []byte, force bool) error {
	flags := os.O_WRONLY | os.O_CREATE | os.O_EXCL
	if force {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	f, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		if !force && errors.Is(err, os.ErrExist) {
			return fmt.Errorf("refusing to overwrite existing private key %s (pass --force to overwrite)", path)
		}
		return err
	}
	if force {
		if err := f.Chmod(0o600); err != nil {
			_ = f.Close()
			return err
		}
	}
	_, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	return closeErr
}

func newFileSignSignCmd() *cobra.Command {
	var (
		keySpecs []string
		issuer   string
		clientID string
		purpose  string
		zipOut   string
		sigOut   string
	)
	cmd := &cobra.Command{
		Use:   "sign [flags] <file> [file...]",
		Short: "Sign one or more files into a detached .fcsig.json sidecar or signed ZIP bundle",
		Args:  cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(keySpecs) == 0 {
				return errors.New("at least one --key <kid>=<pem-path> (or <pem-path>) is required")
			}
			if issuer == "" {
				return errors.New("--issuer is required")
			}
			signers, err := loadSigningKeys(keySpecs)
			if err != nil {
				return err
			}

			opts := filesign.SignOptions{
				Issuer:   issuer,
				ClientID: clientID,
				Purpose:  purpose,
			}

			if zipOut != "" {
				inputs, closers, err := openFileInputs(args)
				if err != nil {
					return err
				}
				defer closeAll(closers)
				f, err := os.OpenFile(zipOut, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
				if err != nil {
					return err
				}
				env, _, err := filesign.WriteSignedZip(f, signers, inputs, opts)
				closeErr := f.Close()
				if err != nil {
					return err
				}
				if closeErr != nil {
					return closeErr
				}
				fmt.Fprintf(cmd.OutOrStdout(), "wrote signed ZIP %s (%d signature(s))\n", zipOut, len(env.Signatures))
				return nil
			}

			inputs, closers, err := openFileInputs(args)
			if err != nil {
				return err
			}
			defer closeAll(closers)
			env, envBytes, err := filesign.SignFiles(signers, inputs, opts)
			if err != nil {
				return err
			}
			if sigOut == "" {
				sigOut = args[0] + ".fcsig.json"
			}
			if err := os.WriteFile(sigOut, append(envBytes, '\n'), 0o600); err != nil {
				return err
			}
			fmt.Fprintf(cmd.OutOrStdout(), "wrote detached manifest %s (%d signature(s))\n", sigOut, len(env.Signatures))
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&keySpecs, "key", nil, "Signing key PEM as [<kid>=]<path> (repeatable; pass both classical and ML-DSA-65 for hybrid)")
	cmd.Flags().StringVar(&issuer, "issuer", "", "Issuer URI bound into the signed manifest")
	cmd.Flags().StringVar(&clientID, "client", "", "Optional clientId bound into the signed manifest")
	cmd.Flags().StringVar(&purpose, "purpose", "", "Optional export purpose (e.g. export.invoices)")
	cmd.Flags().StringVar(&zipOut, "zip", "", "Write a single signed ZIP bundle to this path")
	cmd.Flags().StringVar(&sigOut, "out", "", "Write detached .fcsig.json manifest to this path (default <first-file>.fcsig.json)")
	return cmd
}

func newFileSignVerifyCmd() *cobra.Command {
	var (
		jwksSpec string
		policy   string
		issuer   string
		clientID string
		purpose  string
		zipPath  string
		sigPath  string
		baseDir  string
		asJSON   bool
	)
	cmd := &cobra.Command{
		Use:   "verify [flags] [file]",
		Short: "Verify an fc-file-sig/v1 signed ZIP bundle or detached manifest",
		RunE: func(cmd *cobra.Command, args []string) error {
			if jwksSpec == "" {
				return errors.New("--jwks <file-or-url> is required")
			}
			pol, err := filesign.ParsePolicy(policy)
			if err != nil {
				return err
			}
			ks, err := loadKeySource(jwksSpec)
			if err != nil {
				return err
			}
			opts := filesign.VerifyOptions{
				Policy:           pol,
				ExpectedIssuer:   issuer,
				ExpectedClientID: clientID,
				ExpectedPurpose:  purpose,
			}

			var vm *filesign.VerifiedManifest
			if zipPath != "" {
				f, err := os.Open(zipPath)
				if err != nil {
					return err
				}
				defer func() { _ = f.Close() }()
				st, err := f.Stat()
				if err != nil {
					return err
				}
				vm, err = filesign.VerifySignedZip(cmd.Context(), f, st.Size(), ks, opts)
				if err != nil {
					return err
				}
			} else {
				if sigPath == "" {
					if len(args) == 0 {
						return errors.New("pass --zip <file.zip> or --sig <file.fcsig.json>")
					}
					sigPath = args[0] + ".fcsig.json"
				}
				envBytes, err := os.ReadFile(sigPath)
				if err != nil {
					return err
				}
				if len(args) == 1 && baseDir == "" {
					f, err := os.Open(args[0])
					if err != nil {
						return err
					}
					defer func() { _ = f.Close() }()
					targetPath := resolveSingleFileVerifyPath(envBytes, args[0])
					vm, err = filesign.VerifyFile(cmd.Context(), ks, envBytes, targetPath, f, opts)
					if err != nil {
						return err
					}
				} else {
					dir := baseDir
					if dir == "" {
						dir = filepath.Dir(sigPath)
					}
					vm, err = filesign.VerifyFiles(cmd.Context(), ks, envBytes, func(rel string) (io.ReadCloser, error) {
						return os.Open(filepath.Join(dir, filepath.FromSlash(rel)))
					}, opts)
					if err != nil {
						return err
					}
				}
			}

			if asJSON {
				b, _ := json.MarshalIndent(vm, "", "  ")
				_, _ = cmd.OutOrStdout().Write(append(b, '\n'))
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "OK issuer=%s files=%d hybrid=%v signatures=%d\n",
				vm.Payload.Issuer, len(vm.Payload.Files), vm.Hybrid, len(vm.Signatures))
			return nil
		},
	}
	cmd.Flags().StringVar(&jwksSpec, "jwks", "", "Path to JWKS JSON file or https://.../.well-known/file-signing-keys.json URL")
	cmd.Flags().StringVar(&policy, "policy", "classical", "Verification policy: classical, hybrid, or pq")
	cmd.Flags().StringVar(&issuer, "issuer", "", "Expected issuer URI")
	cmd.Flags().StringVar(&clientID, "client", "", "Expected clientId")
	cmd.Flags().StringVar(&purpose, "purpose", "", "Expected purpose")
	cmd.Flags().StringVar(&zipPath, "zip", "", "Signed ZIP bundle to verify")
	cmd.Flags().StringVar(&sigPath, "sig", "", "Detached .fcsig.json manifest path")
	cmd.Flags().StringVar(&baseDir, "dir", "", "Base directory for multi-file detached verification")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Print verified manifest details as JSON")
	return cmd
}

func newFileSignVerifyCMSCmd() *cobra.Command {
	var (
		certPaths       []string
		caPaths         []string
		sigPath         string
		attached        bool
		outPayload      string
		allowLegacySHA1 bool
		pinSHA256       []string
	)
	cmd := &cobra.Command{
		Use:   "verify-cms [flags] <file>",
		Short: "Verify a SAP SSF / STRUST CMS (PKCS#7) signed file (.p7s detached or .p7m attached)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var pinned []*x509.Certificate
			for _, p := range certPaths {
				b, err := os.ReadFile(p)
				if err != nil {
					return err
				}
				cs, err := cms.ParseCertificatesPEM(b)
				if err != nil {
					return err
				}
				pinned = append(pinned, cs...)
			}
			var roots *x509.CertPool
			if len(caPaths) > 0 {
				roots = x509.NewCertPool()
				for _, p := range caPaths {
					b, err := os.ReadFile(p)
					if err != nil {
						return err
					}
					if !roots.AppendCertsFromPEM(b) {
						return fmt.Errorf("no PEM certificates in --ca %s", p)
					}
				}
			}
			opts := cms.VerifyOptions{
				PinnedCerts:       pinned,
				Roots:             roots,
				AllowedCertSHA256: pinSHA256,
				AllowLegacySHA1:   allowLegacySHA1,
			}

			var v *cms.Verified
			if attached {
				raw, err := os.ReadFile(args[0])
				if err != nil {
					return err
				}
				var payload []byte
				v, payload, err = cms.VerifyAttached(raw, opts)
				if err != nil {
					return err
				}
				if outPayload != "" {
					if err := os.WriteFile(outPayload, payload, 0o600); err != nil { //nolint:gosec // G703: local CLI --out path chosen by the operator
						return err
					}
				}
			} else {
				if sigPath == "" {
					return errors.New("--sig <file.p7s> is required unless --attached is set")
				}
				sigBytes, err := os.ReadFile(sigPath)
				if err != nil {
					return err
				}
				f, err := os.Open(args[0])
				if err != nil {
					return err
				}
				defer func() { _ = f.Close() }()
				v, err = cms.VerifyDetached(sigBytes, f, opts)
				if err != nil {
					return err
				}
			}

			fmt.Fprintf(cmd.OutOrStdout(), "OK signer=%q cert_sha256=%s digest=%s sig_alg=%s attached=%v\n",
				v.Signer.Subject.String(), v.CertSHA256, v.DigestAlg, v.SignatureAlg, v.Attached)
			return nil
		},
	}
	cmd.Flags().StringArrayVar(&certPaths, "cert", nil, "Pinned signer X.509 certificate PEM path (repeatable; e.g. SAP STRUST PSE cert)")
	cmd.Flags().StringArrayVar(&caPaths, "ca", nil, "Explicit partner CA bundle PEM path (repeatable)")
	cmd.Flags().StringVar(&sigPath, "sig", "", "Detached CMS signature path (.p7s/.sig in DER, PEM, or bare Base64)")
	cmd.Flags().BoolVar(&attached, "attached", false, "Input file is an attached CMS envelope (.p7m)")
	cmd.Flags().StringVar(&outPayload, "out", "", "When --attached, write verified extracted payload to this path")
	cmd.Flags().BoolVar(&allowLegacySHA1, "allow-legacy-sha1", false, "Allow SHA-1 for legacy SAP ECC signers")
	cmd.Flags().StringArrayVar(&pinSHA256, "pin-sha256", nil, "Optional required leaf certificate SHA-256 hex fingerprint")
	return cmd
}

func newFileSignVerifyPGPCmd() *cobra.Command {
	var (
		keyPath         string
		sigPath         string
		inline          bool
		outPayload      string
		allowLegacySHA1 bool
		pinFP           []string
	)
	cmd := &cobra.Command{
		Use:   "verify-pgp [flags] <file>",
		Short: "Verify an OpenPGP signed file (detached .asc/.sig or inline clearsigned/binary)",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if keyPath == "" {
				return errors.New("--key <partner.asc> is required")
			}
			keyBytes, err := os.ReadFile(keyPath)
			if err != nil {
				return err
			}
			kr, err := pgp.ParseKeyRing(keyBytes)
			if err != nil {
				return err
			}
			opts := pgp.VerifyOptions{
				KeyRing:             kr,
				AllowedFingerprints: pinFP,
				AllowLegacySHA1:     allowLegacySHA1,
			}

			var v *pgp.Verified
			if inline {
				raw, err := os.ReadFile(args[0])
				if err != nil {
					return err
				}
				var payload []byte
				v, payload, err = pgp.VerifyInline(raw, opts)
				if err != nil {
					return err
				}
				if outPayload != "" {
					if err := os.WriteFile(outPayload, payload, 0o600); err != nil { //nolint:gosec // G703: local CLI --out path chosen by the operator
						return err
					}
				}
			} else {
				if sigPath == "" {
					return errors.New("--sig <file.asc|file.sig> is required unless --inline is set")
				}
				sigBytes, err := os.ReadFile(sigPath)
				if err != nil {
					return err
				}
				f, err := os.Open(args[0])
				if err != nil {
					return err
				}
				defer func() { _ = f.Close() }()
				v, err = pgp.VerifyDetached(sigBytes, f, opts)
				if err != nil {
					return err
				}
			}
			fmt.Fprintf(cmd.OutOrStdout(), "OK fingerprint=%s key_id=%s inline=%v\n", v.Fingerprint, v.KeyID, v.Inline)
			return nil
		},
	}
	cmd.Flags().StringVar(&keyPath, "key", "", "Pinned OpenPGP public key file (.asc or binary)")
	cmd.Flags().StringVar(&sigPath, "sig", "", "Detached OpenPGP signature file (.asc or .sig)")
	cmd.Flags().BoolVar(&inline, "inline", false, "Input file is inline signed (clearsigned or binary PGP message)")
	cmd.Flags().StringVar(&outPayload, "out", "", "When --inline, write verified payload to this path")
	cmd.Flags().BoolVar(&allowLegacySHA1, "allow-legacy-sha1", false, "Allow SHA-1 for legacy OpenPGP signers")
	cmd.Flags().StringArrayVar(&pinFP, "pin-fingerprint", nil, "Optional required 40-char hex primary key fingerprint")
	return cmd
}

func resolveSingleFileVerifyPath(envBytes []byte, argPath string) string {
	_, payloadBytes, err := filesign.ParseEnvelope(envBytes)
	if err != nil {
		return ""
	}
	var payload filesign.Payload
	if err := json.Unmarshal(payloadBytes, &payload); err != nil || len(payload.Files) <= 1 {
		return ""
	}
	cleaned := filepath.ToSlash(filepath.Clean(argPath))
	for _, fd := range payload.Files {
		if fd.Path == cleaned {
			return cleaned
		}
	}
	return filepath.Base(argPath)
}

func loadSigningKeys(specs []string) ([]*filesign.SigningKey, error) {
	out := make([]*filesign.SigningKey, 0, len(specs))
	for _, spec := range specs {
		var kid, path string
		if st, err := os.Stat(spec); err == nil && !st.IsDir() {
			path = spec
			base := filepath.Base(path)
			kid = strings.TrimSuffix(strings.TrimSuffix(base, ".pem"), ".key")
		} else if k, p, hasEq := strings.Cut(spec, "="); hasEq {
			kid, path = k, p
		} else {
			path = spec
			base := filepath.Base(path)
			kid = strings.TrimSuffix(strings.TrimSuffix(base, ".pem"), ".key")
		}
		pemBytes, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read key %s: %w", path, err)
		}
		sk, err := filesign.ParsePrivateKeyPEM(kid, pemBytes)
		if err != nil {
			return nil, fmt.Errorf("parse key %s: %w", path, err)
		}
		out = append(out, sk)
	}
	return out, nil
}

func loadKeySource(spec string) (filesign.KeySource, error) {
	if strings.HasPrefix(spec, "https://") || strings.HasPrefix(spec, "http://") {
		return filesign.NewJWKSFetcher(spec, nil), nil
	}
	// Support comma-separated JWKS JSON files (handy when combining classical + ML-DSA-65 keygen outputs).
	paths := strings.Split(spec, ",")
	var merged []map[string]any
	for _, p := range paths {
		p = strings.TrimSpace(p)
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		var doc struct {
			Keys []map[string]any `json:"keys"`
		}
		if err := json.Unmarshal(b, &doc); err != nil {
			return nil, fmt.Errorf("parse JWKS %s: %w", p, err)
		}
		merged = append(merged, doc.Keys...)
	}
	raw, err := json.Marshal(map[string]any{"keys": merged})
	if err != nil {
		return nil, err
	}
	return filesign.ParseJWKS(bytes.TrimSpace(raw))
}

func openFileInputs(paths []string) ([]filesign.FileInput, []io.Closer, error) {
	inputs := make([]filesign.FileInput, 0, len(paths))
	closers := make([]io.Closer, 0, len(paths))
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			closeAll(closers)
			return nil, nil, err
		}
		closers = append(closers, f)
		inputs = append(inputs, filesign.FileInput{
			Path:   filepath.Base(p),
			Reader: f,
		})
	}
	return inputs, closers, nil
}

func closeAll(cs []io.Closer) {
	for _, c := range cs {
		_ = c.Close()
	}
}
