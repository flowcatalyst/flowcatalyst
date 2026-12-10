package io.flowcatalyst.ingestor.runtime;

import io.flowcatalyst.ingestor.contract.Ingestion;
import io.flowcatalyst.ingestor.contract.VerifySignatureAnswer;
import org.jspecify.annotations.Nullable;

/**
 * Verifies an inbound payload's cryptographic signature against the ingestion's configured trust
 * material. Implementations must fail closed: any platform unavailability or transport error throws
 * {@link PlatformUnavailableException} so the source retains the payload for retry rather than
 * accepting unverified content.
 */
@FunctionalInterface
interface SignatureVerifier {

  /**
   * Verifies {@code payload} (and optional detached {@code signature}) for {@code ingestion}.
   *
   * @param ingestion the ingestion whose {@link Ingestion#signatureVerification()} applies
   * @param payload the raw inbound payload bytes
   * @param signature the detached signature bytes, or null for attached/inline signatures
   * @param filename optional inbound filename (from file/object source or HTTP header)
   * @return the verified answer ({@code valid() == true})
   * @throws SignatureRejectedException when the signature is missing, malformed, untrusted, or invalid
   * @throws PlatformUnavailableException when verification cannot be completed right now (fail closed)
   * @throws InterruptedException when interrupted while waiting for verification
   */
  VerifySignatureAnswer verify(
      Ingestion ingestion,
      byte[] payload,
      byte @Nullable [] signature,
      @Nullable String filename)
      throws SignatureRejectedException, PlatformUnavailableException, InterruptedException;

  /** A fail-closed verifier used when none is configured. */
  static SignatureVerifier unconfigured() {
    return (ingestion, payload, signature, filename) -> {
      throw new PlatformUnavailableException("signature verifier is not configured", 0, null, null);
    };
  }
}
