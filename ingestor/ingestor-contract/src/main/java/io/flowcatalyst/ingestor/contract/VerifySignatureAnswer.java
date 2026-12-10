package io.flowcatalyst.ingestor.contract;

import com.fasterxml.jackson.annotation.JsonInclude;
import java.util.List;
import org.jspecify.annotations.Nullable;

/**
 * The platform's {@code 200 OK} answer to {@code POST /api/ingestion-runtime/v1/ingestions/{ingestion}/verify-signature}.
 *
 * @param valid whether the signature verified against the ingestion's trust policy
 * @param format verified signature format ({@code fcsig-v1}, {@code cms}, or {@code pgp})
 * @param hybrid whether a hybrid (classical + post-quantum) signature verified
 * @param signerIdentity verified signer identity (key id, cert subject/CN, or PGP key fingerprint/UID)
 * @param algorithms algorithms that verified (e.g. {@code ["EdDSA"]}, {@code ["EdDSA", "ML-DSA-65"]})
 * @param contentBase64 optional standard base64 of the extracted inner payload for attached envelopes
 *     ({@code .p7m}, inline PGP, or single-file signed ZIP)
 */
@JsonInclude(JsonInclude.Include.NON_NULL)
public record VerifySignatureAnswer(
    boolean valid,
    @Nullable String format,
    boolean hybrid,
    @Nullable String signerIdentity,
    @Nullable List<String> algorithms,
    @Nullable String contentBase64) {

  /** Copies the algorithms list, defaulting null to an empty list. */
  public VerifySignatureAnswer {
    algorithms = algorithms == null ? List.of() : List.copyOf(algorithms);
  }
}
