package io.flowcatalyst.ingestor.runtime;

/**
 * An inbound payload's cryptographic signature is missing, malformed, untrusted, or does not match
 * the payload. Nothing transient failed: the payload is rejected (moved to {@code .rejected} on
 * file/object sources, or answered {@code 401 SIGNATURE_INVALID} on HTTP sources).
 */
final class SignatureRejectedException extends Exception {

  private static final long serialVersionUID = 1L;

  SignatureRejectedException(String message) {
    super(message);
  }

  SignatureRejectedException(String message, Throwable cause) {
    super(message, cause);
  }
}
