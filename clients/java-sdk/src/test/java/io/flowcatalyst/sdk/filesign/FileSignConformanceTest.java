package io.flowcatalyst.sdk.filesign;

import static org.junit.jupiter.api.Assertions.assertArrayEquals;
import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

import io.flowcatalyst.sdk.filesign.FileSignKeys.KeySet;
import io.flowcatalyst.sdk.filesign.FileSignKeys.SigningKey;
import io.flowcatalyst.sdk.filesign.FileSigner.FileInput;
import io.flowcatalyst.sdk.filesign.FileSigner.Policy;
import io.flowcatalyst.sdk.filesign.FileSigner.SignOptions;
import io.flowcatalyst.sdk.filesign.FileSigner.VerifiedManifest;
import io.flowcatalyst.sdk.filesign.FileSigner.VerifyOptions;
import java.io.ByteArrayInputStream;
import java.io.ByteArrayOutputStream;
import java.io.IOException;
import java.io.InputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.cert.X509Certificate;
import java.time.Instant;
import java.util.ArrayList;
import java.util.Base64;
import java.util.HashMap;
import java.util.List;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;
import tools.jackson.databind.JsonNode;
import tools.jackson.databind.json.JsonMapper;

class FileSignConformanceTest {

  private static final JsonMapper JSON = JsonMapper.builder().build();

  @TempDir Path dir;

  private static byte[] readFixture(String name) throws IOException {
    try (InputStream in =
        FileSignConformanceTest.class.getResourceAsStream("/filesign/" + name)) {
      assertNotNull(in, "missing fixture: " + name);
      return in.readAllBytes();
    }
  }

  @Test
  void fcsigV1ConformanceVectors() throws Exception {
    JsonNode v = JSON.readTree(readFixture("fcsig-v1.json"));
    KeySet ks = KeySet.parseJwks(JSON.writeValueAsBytes(v.path("jwks")));
    for (JsonNode c : v.path("cases")) {
      String name = c.path("name").asString();
      byte[] envBytes = JSON.writeValueAsBytes(c.path("envelope"));
      Map<String, byte[]> files = new HashMap<>();
      for (Map.Entry<String, JsonNode> e : c.path("files").properties()) {
        files.put(e.getKey(), Base64.getDecoder().decode(e.getValue().asString()));
      }
      VerifyOptions opts =
          new VerifyOptions(
              Policy.parse(c.path("policy").asString("classical")),
              c.hasNonNull("expectedIssuer") ? c.path("expectedIssuer").asString() : null,
              c.hasNonNull("expectedClientId") ? c.path("expectedClientId").asString() : null,
              c.hasNonNull("expectedPurpose") ? c.path("expectedPurpose").asString() : null,
              false);

      String got;
      VerifiedManifest vm = null;
      try {
        vm =
            FileSigner.verifyFiles(
                ks,
                envBytes,
                p -> {
                  byte[] b = files.get(p);
                  if (b == null) {
                    throw new IOException("missing " + p);
                  }
                  return new ByteArrayInputStream(b);
                },
                opts);
        got = "valid";
      } catch (FileSignException ex) {
        got = ex.reason();
      }
      assertEquals(c.path("expect").asString(), got, name);
      if ("valid".equals(got)) {
        assertNotNull(vm);
        assertEquals(c.path("expectHybrid").asBoolean(false), vm.hybrid(), name + " hybrid");
      }
    }
  }

  @Test
  void zipV1ConformanceVectors() throws Exception {
    JsonNode v = JSON.readTree(readFixture("zip-v1.json"));
    KeySet ks = KeySet.parseJwks(JSON.writeValueAsBytes(v.path("jwks")));
    for (JsonNode c : v.path("cases")) {
      String name = c.path("name").asString();
      Path zipFile = dir.resolve(name + ".zip");
      Files.write(zipFile, Base64.getDecoder().decode(c.path("zipBase64").asString()));
      VerifyOptions opts =
          new VerifyOptions(
              Policy.parse(c.path("policy").asString("classical")),
              null,
              c.hasNonNull("expectedClientId") ? c.path("expectedClientId").asString() : null,
              c.hasNonNull("expectedPurpose") ? c.path("expectedPurpose").asString() : null,
              false);
      String got;
      try {
        FileSigner.verifySignedZip(ks, zipFile, opts);
        got = "valid";
      } catch (FileSignException ex) {
        got = ex.reason();
      }
      assertEquals(c.path("expect").asString(), got, name);
    }
  }

  @Test
  void cmsSapConformanceVectors() throws Exception {
    JsonNode v = JSON.readTree(readFixture("cms-sap.json"));
    Instant now = Instant.parse(v.path("now").asString());
    List<X509Certificate> pinned = new ArrayList<>();
    for (JsonNode p : v.path("certsPem")) {
      pinned.addAll(CmsVerifier.parseCertificatesPem(p.asString().getBytes(StandardCharsets.US_ASCII)));
    }
    List<X509Certificate> roots =
        CmsVerifier.parseCertificatesPem(
            v.path("caCertPem").asString().getBytes(StandardCharsets.US_ASCII));

    for (JsonNode c : v.path("cases")) {
      String name = c.path("name").asString();
      byte[] sigBytes = Base64.getDecoder().decode(c.path("signatureBase64").asString());
      boolean attached = c.path("attached").asBoolean(false);
      boolean useCa = c.path("useCa").asBoolean(false);
      boolean allowSha1 = c.path("allowLegacySha1").asBoolean(false);
      String pin = c.path("pinSha256").asString("");
      CmsVerifier.VerifyOptions opts =
          new CmsVerifier.VerifyOptions(
              useCa ? List.of() : pinned,
              useCa ? roots : List.of(),
              pin.isEmpty() ? List.of() : List.of(pin),
              now,
              false,
              allowSha1,
              0);
      String got;
      try {
        if (attached) {
          CmsVerifier.AttachedResult res = CmsVerifier.verifyAttached(sigBytes, opts);
          if (c.hasNonNull("payloadBase64")) {
            assertArrayEquals(
                Base64.getDecoder().decode(c.path("payloadBase64").asString()),
                res.payload(),
                name);
          }
        } else {
          byte[] payload = Base64.getDecoder().decode(c.path("payloadBase64").asString());
          CmsVerifier.verifyDetached(sigBytes, new ByteArrayInputStream(payload), opts);
        }
        got = "valid";
      } catch (FileSignException ex) {
        got = ex.reason();
      }
      assertEquals(c.path("expect").asString(), got, name);
    }
  }

  @Test
  void javaSdkHybridZipRoundTrip() throws Exception {
    SigningKey ed = FileSignKeys.generateEd25519("sdk-ed-1");
    SigningKey pq = FileSignKeys.generateMlDsa65("sdk-pq-1");
    KeySet ks = KeySet.parseJwks(KeySet.fromSigners(ed, pq).toJwksJson());
    ByteArrayOutputStream baos = new ByteArrayOutputStream();
    FileSigner.writeSignedZip(
        baos,
        List.of(ed, pq),
        List.of(
            new FileInput(
                "data.csv",
                "text/csv",
                new ByteArrayInputStream("a,b\n1,2\n".getBytes(StandardCharsets.UTF_8)))),
        new SignOptions("https://sdk.example.test", Instant.now(), "clt_1", "export.test", Map.of()));
    Path zipPath = dir.resolve("sdk.zip");
    Files.write(zipPath, baos.toByteArray());
    VerifiedManifest vm =
        FileSigner.verifySignedZip(
            ks,
            zipPath,
            new VerifyOptions(Policy.HYBRID, "https://sdk.example.test", "clt_1", "export.test", true));
    assertTrue(vm.hybrid());
  }
}
