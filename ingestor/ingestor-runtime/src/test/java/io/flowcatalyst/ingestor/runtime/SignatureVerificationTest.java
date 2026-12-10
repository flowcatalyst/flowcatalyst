package io.flowcatalyst.ingestor.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import io.flowcatalyst.framework.auth.PlatformTokens;
import io.flowcatalyst.framework.auth.TestOidcProvider;
import io.flowcatalyst.framework.http.Routes;
import io.flowcatalyst.framework.http.TestClient;
import io.flowcatalyst.framework.http.TestResponse;
import io.flowcatalyst.ingestor.contract.HttpAuth;
import io.flowcatalyst.ingestor.contract.Ingestion;
import io.flowcatalyst.ingestor.contract.JobRecord;
import io.flowcatalyst.ingestor.contract.JobResult;
import io.flowcatalyst.ingestor.contract.JobsAnswer;
import io.flowcatalyst.ingestor.contract.RuntimeReport.Failure;
import io.flowcatalyst.ingestor.contract.SecretRef;
import io.flowcatalyst.ingestor.contract.SignatureVerification;
import io.flowcatalyst.ingestor.contract.Source;
import io.flowcatalyst.ingestor.contract.Split;
import io.flowcatalyst.ingestor.contract.Target;
import io.flowcatalyst.ingestor.contract.VerifySignatureAnswer;
import java.io.ByteArrayInputStream;
import java.io.File;
import java.io.IOException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.time.InstantSource;
import java.util.ArrayList;
import java.util.Base64;
import java.util.List;
import java.util.Map;
import java.util.concurrent.atomic.AtomicLong;
import java.util.concurrent.atomic.AtomicReference;
import org.apache.camel.CamelContext;
import org.apache.camel.Exchange;
import org.apache.camel.ProducerTemplate;
import org.apache.camel.component.file.FileConstants;
import org.apache.camel.component.file.GenericFile;
import org.apache.camel.impl.DefaultCamelContext;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** Fail-closed inbound cryptographic signature verification on HTTP and Camel ingestion routes. */
class SignatureVerificationTest {

  static final class VerifyCall {
    final String ingestionId;
    final byte[] payload;
    final byte[] signature;
    final String filename;

    VerifyCall(String ingestionId, byte[] payload, byte[] signature, String filename) {
      this.ingestionId = ingestionId;
      this.payload = payload;
      this.signature = signature;
      this.filename = filename;
    }

    String ingestionId() {
      return ingestionId;
    }

    byte[] payload() {
      return payload;
    }

    byte[] signature() {
      return signature;
    }

    String filename() {
      return filename;
    }
  }

  @TempDir Path tempDir;

  final List<List<JobRecord>> batches = new ArrayList<>();
  final List<VerifyCall> verifyCalls = new ArrayList<>();
  final AtomicReference<SignatureVerifier> activeVerifier = new AtomicReference<>();
  final AtomicLong nanos = new AtomicLong();
  int issued;

  TestOidcProvider oidc;
  CamelContext camel;
  ProducerTemplate producer;
  ExchangeCounters counters;
  Reconciler reconciler;
  TestClient http;

  @BeforeEach
  void start() {
    oidc = TestOidcProvider.start(InstantSource.system());
    camel = new DefaultCamelContext();
    camel.start();
    producer = camel.createProducerTemplate();
    counters = new ExchangeCounters(InstantSource.system());
    JobSink sink =
        new JobSink() {
          @Override
          public void create(Ingestion ingestion, List<JobRecord> jobs) {
            submit(ingestion, jobs);
          }

          @Override
          public JobsAnswer submit(Ingestion ingestion, List<JobRecord> jobs) {
            batches.add(jobs);
            List<JobResult> results = new ArrayList<>();
            for (int i = 0; i < jobs.size(); i++) {
              results.add(new JobResult(i, "djb_" + ++issued, null, false));
            }
            return new JobsAnswer("DISPATCH_JOB", jobs.size(), results);
          }
        };

    SignatureVerifier delegating =
        (ingestion, payload, signature, filename) -> {
          verifyCalls.add(new VerifyCall(ingestion.id(), payload, signature, filename));
          SignatureVerifier delegate = activeVerifier.get();
          if (delegate == null) {
            throw new PlatformUnavailableException("no test verifier set", 503, null, null);
          }
          return delegate.verify(ingestion, payload, signature, filename);
        };

    SourceEndpoints endpoints =
        (context, ingestion) -> {
          if (ingestion.source() instanceof Source.Http) {
            return context.getEndpoint(HttpIngest.endpoint(ingestion));
          }
          return context.getEndpoint("direct:route-" + ingestion.id());
        };

    reconciler =
        new Reconciler(
            camel,
            i -> new IngestionRoute(i, endpoints, sink, counters, delegating));

    Secrets secrets = SourceHarness.secrets(Map.of("token", "s3cret"));
    Routes routes = new Routes();
    HttpIngest ingest =
        new HttpIngest(
            reconciler,
            secrets,
            HttpIngest.limiter(nanos::get),
            producer,
            PlatformTokens.createAllowingPlainHttp(oidc.issuer(), Duration.ofSeconds(5), InstantSource.system()));
    routes.post(HttpIngest.PATTERN, ingest::handle);
    routes.post(HttpIngest.PATTERN_WITH_APPLICATION, ingest::handleWithApplication);
    http = TestClient.of(routes);

    SignatureVerification detachedFcSig =
        new SignatureVerification(
            SignatureVerification.FORMAT_FCSIG_V1,
            "classical",
            false,
            ".fcsig.json",
            "https://partner.example/.well-known/file-signing-keys.json",
            null,
            false,
            null,
            null,
            null,
            false);
    SignatureVerification detachedCms =
        new SignatureVerification(
            SignatureVerification.FORMAT_CMS,
            null,
            false,
            ".p7s",
            null,
            new SecretRef("sap-ca"),
            true,
            null,
            null,
            null,
            false);
    SignatureVerification attachedCms =
        new SignatureVerification(
            SignatureVerification.FORMAT_CMS,
            null,
            true,
            null,
            null,
            new SecretRef("sap-ca"),
            true,
            null,
            null,
            null,
            false);

    reconciler.reconcile(
        List.of(
            httpIngestion("ing_http_fcsig", "signed-orders", new Split.Json("$"), detachedFcSig),
            httpIngestion("ing_http_cms", "signed-cms", new Split.None(), detachedCms),
            httpIngestion("ing_http_attached", "signed-bundle", new Split.Json("$"), attachedCms),
            routeIngestion("ing_route_attached", new Split.Csv(true), attachedCms),
            routeIngestion("ing_route_detached", new Split.Csv(true), detachedFcSig)));
  }

  @AfterEach
  void stop() throws IOException {
    producer.close();
    camel.stop();
    oidc.close();
  }

  private static Ingestion httpIngestion(String id, String code, Split split, SignatureVerification sv) {
    return new Ingestion(
        id,
        1,
        "clt_acme",
        "acme",
        "logistics",
        code,
        code,
        new Source.Http(new HttpAuth.Bearer(new SecretRef("token")), null),
        split,
        SourceHarness.target(Target.Mode.IMMEDIATE, 100),
        false,
        sv);
  }

  private static Ingestion routeIngestion(String id, Split split, SignatureVerification sv) {
    return new Ingestion(
        id,
        1,
        "clt_acme",
        "acme",
        "logistics",
        id,
        id,
        new Source.Sftp("sftp.example", 22, "/in", "u", new SecretRef("sftp"), null, null, Duration.ofMinutes(1), true),
        split,
        SourceHarness.target(Target.Mode.IMMEDIATE, 100),
        false,
        sv);
  }

  @Test
  void validDetachedFcSigOverHttpReturns202AndCreatesJobs() {
    String manifestJson = "{\"version\":\"fc-file-sig/v1\",\"signatures\":[]}";
    String manifestHeader = Base64.getUrlEncoder().withoutPadding().encodeToString(manifestJson.getBytes(StandardCharsets.UTF_8));
    activeVerifier.set(
        (ing, payload, sig, filename) ->
            new VerifySignatureAnswer(true, "fcsig-v1", false, "kid-1", List.of("EdDSA"), null));

    TestResponse res =
        http.post("/ingest/acme/signed-orders")
            .header("Authorization", "Bearer s3cret")
            .header("Content-Type", "application/json")
            .header(HttpIngest.SIGNATURE_MANIFEST, manifestHeader)
            .header(HttpIngest.FILENAME, "orders.json")
            .body("[{\"id\":1},{\"id\":2}]")
            .send();

    assertThat(res.status()).isEqualTo(202);
    assertThat(verifyCalls).singleElement().satisfies(call -> {
      assertThat(call.ingestionId()).isEqualTo("ing_http_fcsig");
      assertThat(new String(call.payload(), StandardCharsets.UTF_8)).isEqualTo("[{\"id\":1},{\"id\":2}]");
      assertThat(new String(call.signature(), StandardCharsets.UTF_8)).isEqualTo(manifestJson);
      assertThat(call.filename()).isEqualTo("orders.json");
    });
    assertThat(batches)
        .singleElement()
        .satisfies(b -> assertThat(b).extracting(JobRecord::payload).containsExactly("{\"id\":1}", "{\"id\":2}"));
  }

  @Test
  void validDetachedCmsHeaderAndContentDispositionFilenameOverHttpReturns202() {
    byte[] derSig = new byte[] {0x30, (byte) 0x82, 0x01, 0x02};
    activeVerifier.set(
        (ing, payload, sig, filename) ->
            new VerifySignatureAnswer(true, "cms", false, "CN=SAP", List.of("SHA256withRSA"), null));

    TestResponse res =
        http.post("/ingest/acme/signed-cms")
            .header("Authorization", "Bearer s3cret")
            .header("Content-Type", "application/json")
            .header(HttpIngest.SIGNATURE, Base64.getEncoder().encodeToString(derSig))
            .header("Content-Disposition", "attachment; filename=\"/tmp/sap-orders.json\"")
            .body("{\"id\":9}")
            .send();

    assertThat(res.status()).isEqualTo(202);
    assertThat(verifyCalls).singleElement().satisfies(call -> {
      assertThat(call.signature()).isEqualTo(derSig);
      assertThat(call.filename()).isEqualTo("sap-orders.json");
    });
    assertThat(batches).singleElement().satisfies(b -> assertThat(b).extracting(JobRecord::payload).containsExactly("{\"id\":9}"));
  }

  @Test
  void missingMalformedOrInvalidSignatureOverHttpReturns401AndCreatesZeroJobs() {
    activeVerifier.set(
        (ing, payload, sig, filename) -> {
          throw new SignatureRejectedException("digest mismatch");
        });

    // Missing header -> 401 SIGNATURE_INVALID, verifier never even called
    TestResponse missing =
        http.post("/ingest/acme/signed-orders")
            .header("Authorization", "Bearer s3cret")
            .body("[{\"id\":1}]")
            .send();
    assertThat(missing.status()).isEqualTo(401);
    assertThat(missing.body()).contains("SIGNATURE_INVALID");
    assertThat(verifyCalls).isEmpty();

    // Malformed base64url header -> 401 SIGNATURE_INVALID
    TestResponse malformed =
        http.post("/ingest/acme/signed-orders")
            .header("Authorization", "Bearer s3cret")
            .header(HttpIngest.SIGNATURE_MANIFEST, "!!!not-base64url!!!")
            .body("[{\"id\":1}]")
            .send();
    assertThat(malformed.status()).isEqualTo(401);
    assertThat(malformed.body()).contains("SIGNATURE_INVALID");
    assertThat(verifyCalls).isEmpty();

    // Well-formed header rejected by verifier -> 401 SIGNATURE_INVALID
    String header = Base64.getUrlEncoder().withoutPadding().encodeToString("{\"bad\":true}".getBytes(StandardCharsets.UTF_8));
    TestResponse invalid =
        http.post("/ingest/acme/signed-orders")
            .header("Authorization", "Bearer s3cret")
            .header(HttpIngest.SIGNATURE_MANIFEST, header)
            .body("[{\"id\":1}]")
            .send();
    assertThat(invalid.status()).isEqualTo(401);
    assertThat(invalid.body()).contains("SIGNATURE_INVALID").contains("digest mismatch");
    assertThat(verifyCalls).hasSize(1);
    assertThat(batches).isEmpty();
  }

  @Test
  void unavailableVerifierOverHttpReturns503AndCreatesZeroJobsFailClosed() {
    String header = Base64.getUrlEncoder().withoutPadding().encodeToString("{\"v\":1}".getBytes(StandardCharsets.UTF_8));
    activeVerifier.set(
        (ing, payload, sig, filename) -> {
          throw new PlatformUnavailableException("platform 503", 503, null, null);
        });

    TestResponse res =
        http.post("/ingest/acme/signed-orders")
            .header("Authorization", "Bearer s3cret")
            .header(HttpIngest.SIGNATURE_MANIFEST, header)
            .body("[{\"id\":1}]")
            .send();

    assertThat(res.status()).isEqualTo(503);
    assertThat(batches).isEmpty();
  }

  @Test
  void validAttachedSignatureExtractsContentBase64BeforeSplitting() {
    String innerCsv = "id,sku\n10,ALPHA\n20,BETA\n";
    String innerBase64 = Base64.getEncoder().encodeToString(innerCsv.getBytes(StandardCharsets.UTF_8));
    activeVerifier.set(
        (ing, payload, sig, filename) -> {
          assertThat(sig).isNull();
          return new VerifySignatureAnswer(true, "cms", false, "CN=SAP", List.of("SHA256withRSA"), innerBase64);
        });

    Exchange ex =
        producer.send(
            "direct:route-ing_route_attached",
            e -> e.getMessage().setBody(new ByteArrayInputStream("OPAQUE-P7M-BYTES".getBytes(StandardCharsets.UTF_8))));

    assertThat(ex.isFailed()).isFalse();
    assertThat(ex.getProperty(IngestionRoute.REJECTED)).isNull();
    assertThat(ex.getProperty(IngestionRoute.FOLDER)).isEqualTo(".done");
    assertThat(batches)
        .singleElement()
        .satisfies(b -> assertThat(b).extracting(JobRecord::payload).containsExactly("10,ALPHA", "20,BETA"));

    // Also verify attached HTTP bundle with JSON array inside contentBase64
    String innerJson = "[{\"n\":42}]";
    activeVerifier.set(
        (ing, payload, sig, filename) ->
            new VerifySignatureAnswer(
                true, "cms", false, "CN=SAP", List.of("SHA256withRSA"), Base64.getEncoder().encodeToString(innerJson.getBytes(StandardCharsets.UTF_8))));

    TestResponse httpRes =
        http.post("/ingest/acme/signed-bundle")
            .header("Authorization", "Bearer s3cret")
            .body("RAW-ATTACHED-ENVELOPE")
            .send();
    assertThat(httpRes.status()).isEqualTo(202);
    assertThat(batches.get(1)).extracting(JobRecord::payload).containsExactly("{\"n\":42}");
  }

  @Test
  void invalidSignatureOnRouteRejectsToRejectedFolderAndCreatesZeroJobs() {
    activeVerifier.set(
        (ing, payload, sig, filename) -> {
          throw new SignatureRejectedException("untrusted signer cert");
        });

    Exchange ex =
        producer.send(
            "direct:route-ing_route_attached",
            e -> e.getMessage().setBody("TAMPERED-P7M".getBytes(StandardCharsets.UTF_8)));

    assertThat(ex.isFailed()).isFalse();
    assertThat(ex.getProperty(IngestionRoute.FOLDER)).isEqualTo(".rejected");
    assertThat(ex.getProperty(IngestionRoute.SIGNATURE_REJECTED)).isEqualTo(true);
    assertThat(ex.getProperty(IngestionRoute.REJECTED, String.class)).contains("untrusted signer cert");
    assertThat(batches).isEmpty();
    assertThat(counters.drain(InstantSource.system().instant()).failures())
        .singleElement()
        .satisfies(f -> {
          assertThat(f.kind()).isEqualTo(Failure.Kind.REJECTED);
          assertThat(f.message()).contains("untrusted signer cert");
        });
  }

  @Test
  void unavailableVerifierOnRouteFailsExchangeSoSourceKeepsPayloadAndCreatesZeroJobs() {
    activeVerifier.set(
        (ing, payload, sig, filename) -> {
          throw new PlatformUnavailableException("verifier unreachable", 503, null, null);
        });

    Exchange ex =
        producer.send(
            "direct:route-ing_route_attached",
            e -> e.getMessage().setBody("VALID-P7M".getBytes(StandardCharsets.UTF_8)));

    assertThat(ex.isFailed()).isTrue();
    assertThat(ex.getProperty(IngestionRoute.REJECTED)).isNull();
    assertThat(batches).isEmpty();
  }

  @Test
  void detachedSidecarFileIsLoadedFromSiblingPathAndMissingSidecarIsRejected() throws Exception {
    Path dataFile = tempDir.resolve("orders.csv");
    Path sidecarFile = tempDir.resolve("orders.csv.fcsig.json");
    Files.writeString(dataFile, "id,sku\n1,WIDGET\n");
    Files.writeString(sidecarFile, "{\"version\":\"fc-file-sig/v1\"}");

    activeVerifier.set(
        (ing, payload, sig, filename) ->
            new VerifySignatureAnswer(true, "fcsig-v1", false, "kid-1", List.of("EdDSA"), null));

    Exchange ok =
        producer.send(
            "direct:route-ing_route_detached",
            e -> {
              GenericFile<File> gf = new GenericFile<>();
              gf.setFile(dataFile.toFile());
              e.setProperty(Exchange.FILE_EXCHANGE_FILE, gf);
              e.getMessage().setHeader(FileConstants.FILE_NAME_ONLY, "orders.csv");
              e.getMessage().setBody(dataFile.toFile());
            });

    assertThat(ok.isFailed()).isFalse();
    assertThat(ok.getProperty(IngestionRoute.FOLDER)).isEqualTo(".done");
    assertThat(verifyCalls).singleElement().satisfies(call -> {
      assertThat(new String(call.signature(), StandardCharsets.UTF_8)).isEqualTo("{\"version\":\"fc-file-sig/v1\"}");
      assertThat(call.filename()).isEqualTo("orders.csv");
    });
    assertThat(batches).singleElement().satisfies(b -> assertThat(b).extracting(JobRecord::payload).containsExactly("1,WIDGET"));

    // Delete sidecar -> rejected to .rejected, zero additional jobs
    Files.delete(sidecarFile);
    Exchange missing =
        producer.send(
            "direct:route-ing_route_detached",
            e -> {
              GenericFile<File> gf = new GenericFile<>();
              gf.setFile(dataFile.toFile());
              e.setProperty(Exchange.FILE_EXCHANGE_FILE, gf);
              e.getMessage().setHeader(FileConstants.FILE_NAME_ONLY, "orders.csv");
              e.getMessage().setBody(dataFile.toFile());
            });

    assertThat(missing.isFailed()).isFalse();
    assertThat(missing.getProperty(IngestionRoute.FOLDER)).isEqualTo(".rejected");
    assertThat(missing.getProperty(IngestionRoute.SIGNATURE_REJECTED)).isEqualTo(true);
    assertThat(missing.getProperty(IngestionRoute.REJECTED, String.class)).contains("missing detached signature sidecar");
    assertThat(batches).hasSize(1);
  }

  @Test
  void routeWithoutConfiguredVerifierFailsClosedAndCreatesZeroJobs() throws Exception {
    SignatureVerification attachedCms =
        new SignatureVerification(
            SignatureVerification.FORMAT_CMS, null, true, null, null, new SecretRef("sap-ca"), true, null, null, null, false);
    Ingestion ing = routeIngestion("ing_unconfigured", new Split.None(), attachedCms);
    SourceEndpoints eps = (ctx, i) -> ctx.getEndpoint("direct:unconfigured-" + i.id());
    camel.addRoutes(new IngestionRoute(ing, eps, (i, jobs) -> batches.add(jobs), counters));

    Exchange ex = producer.send("direct:unconfigured-ing_unconfigured", e -> e.getMessage().setBody("DATA".getBytes(StandardCharsets.UTF_8)));

    assertThat(ex.isFailed()).isTrue();
    assertThat(ex.getProperty(IngestionRoute.REJECTED)).isNull();
    assertThat(batches).isEmpty();
  }

  @Test
  void sftpAndS3EndpointsExcludeDetachedSignatureSidecarSuffixes() {
    SignatureVerification detached =
        new SignatureVerification(
            SignatureVerification.FORMAT_FCSIG_V1, "classical", false, ".fcsig.json", "https://partner.example/jwks", null, false, null, null, null, false);
    CamelSourceEndpoints camelEndpoints = new CamelSourceEndpoints(SourceHarness.secrets(Map.of("sftp", "pw")), new MemoryState(), null);

    Ingestion sftpIng = routeIngestion("ing_sftp_excl", new Split.Csv(true), detached);
    var sftpEndpoint = (org.apache.camel.component.file.remote.SftpEndpoint) camelEndpoints.endpoint(camel, sftpIng);
    assertThat(sftpEndpoint.getExclude()).isNotNull();
    assertThat("orders.csv.fcsig.json").matches(sftpEndpoint.getExclude());
    assertThat("orders.csv").doesNotMatch(sftpEndpoint.getExclude());

    Ingestion s3Ing =
        new Ingestion(
            "ing_s3_excl",
            1,
            "clt_acme",
            "acme",
            "logistics",
            "s3-excl",
            "s3-excl",
            new Source.S3("eu-west-1", "orders-bucket", "in/", Duration.ofSeconds(10), null),
            new Split.Csv(true),
            SourceHarness.target(Target.Mode.IMMEDIATE, 100),
            false,
            detached);
    var s3Endpoint = (org.apache.camel.component.aws2.s3.AWS2S3Endpoint) camelEndpoints.endpoint(camel, s3Ing);
    assertThat(s3Endpoint.getInProgressRepository().add("in/orders.csv.fcsig.json")).isFalse();
    assertThat(s3Endpoint.getInProgressRepository().add("in/orders.csv")).isTrue();
  }
}
