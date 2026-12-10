package io.flowcatalyst.ingestor.contract;

import com.fasterxml.jackson.annotation.JsonInclude;
import org.jspecify.annotations.Nullable;

/**
 * The request body of {@code POST /api/ingestion-runtime/v1/ingestions/{ingestion}/verify-signature}:
 * asks the platform to verify an inbound payload (and optional detached signature) against the
 * ingestion's {@link SignatureVerification} settings.
 *
 * @param payloadBase64 standard base64 of the raw inbound payload bytes
 * @param signatureBase64 optional standard base64 of the detached signature bytes (absent for attached bundles)
 * @param filename optional inbound filename (e.g. from file/object source or HTTP header)
 */
@JsonInclude(JsonInclude.Include.NON_NULL)
public record VerifySignatureRequest(
    String payloadBase64,
    @Nullable String signatureBase64,
    @Nullable String filename) {}
