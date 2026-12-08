package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/jwtkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/auth/signingkeys"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/encryption"
	"github.com/flowcatalyst/flowcatalyst-go/internal/server"
)

const signingKeysUsageText = `usage:
  fc-server signing-keys list
  fc-server signing-keys rotate --alg ALG [--immediate]
  fc-server signing-keys expire KID

Inspects and rotates the JWT signing keyring (jwt_signing_keys; see
docs/jwt-signing-keys.md). The API processes rotate it on their own; these
commands are for an unscheduled or emergency rotation.

  list      every key: kid, algorithm, status and dates.
  rotate    prepares a successor for ALG (RS256, EdDSA, ML-DSA-65, HS256).
            Without --immediate it signs after the usual lead (a day for a
            published algorithm, 5 minutes for HS256). With --immediate it
            signs now and the old key is retired: it keeps verifying for the
            retire grace, so nothing in flight breaks.
  expire    ends a PENDING or RETIRED key now: it stops verifying on every
            process within 30 seconds and its private key is erased. For a
            compromised key: rotate --immediate, then expire the old kid.

Connects to the database fc-server would use; needs FLOWCATALYST_APP_KEY to
seal a new key. Every change is written to the audit log.
`

// runSigningKeys implements `fc-server signing-keys`.
func runSigningKeys(args []string, stdout, stderr io.Writer) int {
	usage := func() int { _, _ = io.WriteString(stderr, signingKeysUsageText); return 2 }
	if len(args) == 0 {
		return usage()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	enc, err := encryption.FromEnv()
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "signing-keys: %v\n", err)
		return 1
	}
	pool, err := reencryptPool(ctx)
	if err != nil {
		_, _ = fmt.Fprintf(stderr, "signing-keys: %v\n", err)
		return 1
	}
	defer pool.Close()
	store := signingkeys.NewStore(pool, enc)
	rot := signingkeys.NewRotator(store, signingKeysPolicy(server.MLDSAEnabledFromEnv()), nil)
	rot.OnEvent = server.SigningKeyAuditor(pool)

	switch args[0] {
	case "list":
		recs, err := store.All(ctx)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "signing-keys: %v\n", err)
			return 1
		}
		tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "KID\tALG\tSTATUS\tSOURCE\tCREATED\tACTIVATED\tRETIRED\tEXPIRED")
		for _, r := range recs {
			_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n", r.KID, r.Alg, r.Status, r.Source,
				r.CreatedAt.UTC().Format(time.RFC3339), ts(r.ActivatedAt), ts(r.RetiredAt), ts(r.ExpiredAt))
		}
		_ = tw.Flush()
		return 0
	case "rotate":
		fs := flag.NewFlagSet("rotate", flag.ContinueOnError)
		fs.SetOutput(stderr)
		alg := fs.String("alg", "", "algorithm to rotate: RS256, EdDSA, ML-DSA-65 or HS256")
		immediate := fs.Bool("immediate", false, "sign with the new key now")
		if err := fs.Parse(args[1:]); err != nil || fs.NArg() > 0 || !slices.Contains(signingkeys.DefaultAlgs, *alg) {
			return usage()
		}
		if err := checkRotateAlg(*alg, server.MLDSAEnabledFromEnv()); err != nil {
			_, _ = fmt.Fprintf(stderr, "signing-keys: %v\n", err)
			return 1
		}
		if enc == nil {
			_, _ = fmt.Fprintln(stderr, "signing-keys: FLOWCATALYST_APP_KEY is not set")
			return 1
		}
		events, err := rot.RotateNow(ctx, *alg, *immediate)
		if err != nil {
			_, _ = fmt.Fprintf(stderr, "signing-keys: %v\n", err)
			return 1
		}
		for _, e := range events {
			_, _ = fmt.Fprintf(stdout, "%s %s %s\n", e.Operation, e.Alg, e.KID)
		}
		return 0
	case "expire":
		if len(args) != 2 {
			return usage()
		}
		if err := rot.Expire(ctx, args[1]); err != nil {
			if errors.Is(err, signingkeys.ErrNotFound) {
				_, _ = fmt.Fprintf(stderr, "signing-keys: no key %q\n", args[1])
			} else {
				_, _ = fmt.Fprintf(stderr, "signing-keys: %v\n", err)
			}
			return 1
		}
		_, _ = fmt.Fprintf(stdout, "KeyExpired %s\n", args[1])
		return 0
	default:
		return usage()
	}
}

// signingKeysPolicy is the policy the rotator the CLI builds uses: the default
// one, without ML-DSA-65 unless FC_JWT_MLDSA_ENABLED is true.
func signingKeysPolicy(mldsaEnabled bool) signingkeys.Policy {
	p := signingkeys.DefaultPolicy(0)
	if !mldsaEnabled {
		p = p.Without(jwtkeys.MLDSA65)
	}
	return p
}

// checkRotateAlg refuses to rotate ML-DSA-65 while it is not enabled.
func checkRotateAlg(alg string, mldsaEnabled bool) error {
	if alg == jwtkeys.MLDSA65 && !mldsaEnabled {
		return errors.New("ML-DSA-65 is not enabled on this deployment: set FC_JWT_MLDSA_ENABLED=true to rotate it")
	}
	return nil
}

func ts(t *time.Time) string {
	if t == nil {
		return "-"
	}
	return t.UTC().Format(time.RFC3339)
}
