package io.flowcatalyst.ingestor.contract;

import com.fasterxml.jackson.annotation.JsonInclude;
import org.jspecify.annotations.Nullable;

/**
 * Inbound payload or file cryptographic signature verification settings on an {@link Ingestion}.
 * When present, the runtime verifies every inbound payload fail-closed before splitting or
 * dispatching records.
 *
 * @param format signature format: {@code fcsig-v1}, {@code cms} (SAP SSF/STRUST PKCS#7), or {@code pgp} (OpenPGP)
 * @param policy for {@code fcsig-v1}: {@code classical} (default), {@code hybrid} (classical + ML-DSA-65), or {@code pq}
 * @param attached true for self-contained signed bundles (signed ZIP for {@code fcsig-v1}, {@code .p7m} for {@code cms},
 *     inline message for {@code pgp}); false for detached sidecars or HTTP headers
 * @param detachedSuffix detached sidecar file suffix on file/object sources when {@code attached} is false
 *     (e.g. {@code .p7s}, {@code .fcsig.json}, {@code .asc})
 * @param jwksUrl optional HTTPS JWKS URL for {@code fcsig-v1} verification
 * @param trustSecret optional bound secret holding trust material (JWKS JSON for {@code fcsig-v1},
 *     PEM cert/CA for {@code cms}, or armored/binary public keyring for {@code pgp})
 * @param trustAsCa for {@code cms}: treat {@code trustSecret} PEM certificates as CA roots rather than pinned leaf certs
 * @param pinFingerprint optional signer fingerprint pin (64-char SHA-256 hex for {@code cms}, 40-char hex for {@code pgp})
 * @param expectedIssuer for {@code fcsig-v1}: required manifest issuer claim
 * @param expectedPurpose for {@code fcsig-v1}: required manifest purpose claim
 * @param allowLegacySha1 for {@code cms}/{@code pgp}: permit legacy SHA-1 digests (off by default)
 */
@JsonInclude(JsonInclude.Include.NON_NULL)
public record SignatureVerification(
    String format,
    @Nullable String policy,
    boolean attached,
    @Nullable String detachedSuffix,
    @Nullable String jwksUrl,
    @Nullable SecretRef trustSecret,
    boolean trustAsCa,
    @Nullable String pinFingerprint,
    @Nullable String expectedIssuer,
    @Nullable String expectedPurpose,
    boolean allowLegacySha1) {

  /** FlowCatalyst file signature format ({@code fc-file-sig/v1}). */
  public static final String FORMAT_FCSIG_V1 = "fcsig-v1";

  /** CMS/PKCS#7 signature format (SAP SSF/STRUST {@code .p7s}/{@code .p7m}). */
  public static final String FORMAT_CMS = "cms";

  /** OpenPGP signature format ({@code .asc}/{@code .sig}/inline). */
  public static final String FORMAT_PGP = "pgp";
}
