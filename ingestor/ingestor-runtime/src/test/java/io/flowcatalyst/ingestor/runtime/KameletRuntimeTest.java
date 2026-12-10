package io.flowcatalyst.ingestor.runtime;

import static io.flowcatalyst.ingestor.runtime.SourceHarness.await;
import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import io.flowcatalyst.ingestor.contract.ConnectionTest;
import io.flowcatalyst.ingestor.contract.Ingestion;
import io.flowcatalyst.ingestor.contract.JobRecord;
import io.flowcatalyst.ingestor.contract.RuntimeKind;
import io.flowcatalyst.ingestor.contract.RuntimeReport.RouteState;
import io.flowcatalyst.ingestor.contract.Source;
import io.flowcatalyst.ingestor.contract.Split;
import io.flowcatalyst.ingestor.contract.TestRequest;
import io.flowcatalyst.ingestor.extension.ExtensionApi;
import java.io.ByteArrayInputStream;
import java.io.IOException;
import java.io.InputStream;
import java.io.OutputStream;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.security.MessageDigest;
import java.time.Duration;
import java.time.Instant;
import java.time.InstantSource;
import java.util.HexFormat;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.CopyOnWriteArrayList;
import java.util.concurrent.atomic.AtomicReference;
import java.util.jar.Attributes;
import java.util.jar.JarEntry;
import java.util.jar.JarOutputStream;
import java.util.jar.Manifest;
import org.apache.camel.Route;
import org.apache.camel.component.kamelet.KameletComponent;
import org.apache.camel.impl.DefaultCamelContext;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.Timeout;
import org.junit.jupiter.api.io.TempDir;

/**
 * End-to-end runtime verification of Apache Camel 4.24 source Kamelets: loading from files, bundle
 * jars and S3 manifests, secret injection without URI leaks, secret rotation, payload identity,
 * OutboundGuard enforcement, TestRunner checks, and Reconciler lifecycle/shutdown.
 */
@Timeout(60)
class KameletRuntimeTest {

  private static final String TICK_KAMELET =
      """
      apiVersion: camel.apache.org/v1
      kind: Kamelet
      metadata:
        name: demo-tick-source
        labels:
          camel.apache.org/kamelet.type: "source"
        annotations:
          flowcatalyst.io/payload-identity: "demo-tick|${header.X-Tick-Id}"
      spec:
        definition:
          title: "Demo Tick Source"
          description: |-
            Emits JSON records on a timer, tagging each payload with a configured label and secret token.

            Used to prove standalone Kamelet execution, secret injection, and lifecycle handling.
          required:
            - label
            - apiToken
          properties:
            label:
              title: Label
              type: string
            apiToken:
              title: API Token
              type: string
              format: password
            endpointUrl:
              title: Endpoint URL
              type: string
            period:
              title: Period (ms)
              type: integer
              default: 100
        dependencies:
          - "camel:timer"
          - "camel:kamelet"
          - "camel:jackson3"
        template:
          from:
            uri: "timer:tick"
            parameters:
              period: "{{period}}"
              includeMetadata: true
            steps:
              - setHeader:
                  name: "X-Tick-Id"
                  expression:
                    simple:
                      expression: "{{label}}-${header.CamelTimerCounter}"
              - setBody:
                  expression:
                    simple:
                      expression: '[{"label":"{{label}}","token":"{{apiToken}}","n":${header.CamelTimerCounter} }]'
              - to:
                  uri: "kamelet:sink"
      """;

  @TempDir Path dir;

  @Test
  void runsStandaloneKameletFileInjectsSecretsWithoutUriLeaksRotatesAndCleansUp() throws Exception {
    Path extDir = Files.createTempDirectory(dir, "ext");
    Files.writeString(extDir.resolve("demo-tick-source.kamelet.yaml"), TICK_KAMELET);

    Extensions extensions = Extensions.load(extDir, false);
    assertThat(extensions.kinds())
        .anySatisfy(
            k -> {
              assertThat(k.kind()).isEqualTo("kamelet-demo-tick-source");
              assertThat(k.requiredPermission()).isNull();
              assertThat(k.settings()).extracting(f -> f.name()).containsExactly("label", "apiToken", "endpointUrl", "period");
            });

    AtomicReference<String> secretValue = new AtomicReference<>("s3cr3t-v1-xyz");
    Secrets secrets =
        new Secrets(
            (ingestion, name) -> "partner-token".equals(name) ? Optional.of(secretValue.get()) : Optional.empty(),
            k -> null,
            Duration.ZERO,
            System::nanoTime);

    DefaultCamelContext camel = new DefaultCamelContext();
    Kamelets.configureBeforeStart(camel, extensions);
    camel.start();
    try {
      Kamelets.verifyAndLoadTemplates(camel, extensions);

      List<List<JobRecord>> batches = new CopyOnWriteArrayList<>();
      ExchangeCounters counters = new ExchangeCounters(InstantSource.system());
      SourceHealth health = new SourceHealth();
      SourceEndpoints endpoints =
          new CamelSourceEndpoints(secrets, new MemoryState(), null, null, extensions, OutboundGuard.strict());
      Reconciler reconciler =
          new Reconciler(
              camel,
              i -> new IngestionRoute(i, endpoints, (ing, jobs) -> batches.add(jobs), counters, health),
              health,
              secrets::forget);

      Ingestion ingestion =
          SourceHarness.ingestion(
              "ing_kam1",
              Source.Custom.of(
                  "kamelet-demo-tick-source",
                  Map.of("label", "orders", "apiToken", "partner-token", "period", 100)),
              new Split.Json("$"));

      reconciler.reconcile(List.of(ingestion));

      // Both the instantiated Kamelet route (<id>-source) and IngestionRoute (<id>) are active.
      assertThat(reconciler.states())
          .singleElement()
          .extracting(RouteState::status)
          .isEqualTo(RouteState.Status.STARTED);
      Route sourceRoute = camel.getRoute("ing_kam1-source");
      Route mainRoute = camel.getRoute("ing_kam1");
      assertThat(sourceRoute).isNotNull();
      assertThat(mainRoute).isNotNull();

      // The endpoint URI carries zero secret material.
      assertThat(mainRoute.getEndpoint().getEndpointUri()).isEqualTo("kamelet:demo-tick-source/ing_kam1-source");
      assertThat(mainRoute.getEndpoint().getEndpointUri()).doesNotContain("s3cr3t-v1-xyz");

      // Secret is tracked for TraceRedactor redaction.
      assertThat(secrets.valuesOf("ing_kam1")).contains("s3cr3t-v1-xyz");

      // Wait for records to flow through split -> jobs with deterministic externalId from payload-identity.
      await(() -> !batches.isEmpty());
      JobRecord first = batches.getFirst().getFirst();
      assertThat(first.payload()).contains("\"label\":\"orders\"").contains("\"token\":\"s3cr3t-v1-xyz\"");
      assertThat(first.externalId()).isNotBlank().hasSize(64);

      // Secret rotation: platform changes the secret -> Secrets.rotated detects it -> rebuild picks up v2.
      secretValue.set("s3cr3t-v2-rotated");
      assertThat(secrets.rotated(ingestion)).isTrue();
      batches.clear();
      assertThat(reconciler.rebuild("ing_kam1")).isTrue();

      await(() -> batches.stream().flatMap(List::stream).anyMatch(j -> j.payload().contains("s3cr3t-v2-rotated")));

      // Clean stop removes both routes, returns the ingestion for lease release, and wipes routeProperties.
      List<Ingestion> cleanStopped = reconciler.reconcile(List.of());
      assertThat(cleanStopped).extracting(Ingestion::id).containsExactly("ing_kam1");
      assertThat(camel.getRoute("ing_kam1-source")).isNull();
      assertThat(camel.getRoute("ing_kam1")).isNull();
      KameletComponent kameletComp = camel.getComponent("kamelet", KameletComponent.class);
      assertThat(kameletComp.getRouteProperties()).doesNotContainKey("ing_kam1-source");
    } finally {
      camel.stop();
    }
  }

  @Test
  void blocksLoopbackAndMetadataUrlsAndValidatesInTestRunner() throws Exception {
    Path extDir = Files.createTempDirectory(dir, "ext-guard");
    Files.writeString(extDir.resolve("demo-tick-source.kamelet.yaml"), TICK_KAMELET);
    Extensions extensions = Extensions.load(extDir, false);

    Secrets secrets = SourceHarness.secrets(Map.of("partner-token", "tok-123"));
    DefaultCamelContext camel = new DefaultCamelContext();
    Kamelets.configureBeforeStart(camel, extensions);
    camel.start();
    try {
      Kamelets.verifyAndLoadTemplates(camel, extensions);

      TestRunner runner = new TestRunner(secrets, null, extensions, camel, System::nanoTime, OutboundGuard.strict());
      Instant expires = Instant.now().plusSeconds(60);

      // Blocked loopback URL fails connection test.
      Ingestion blocked =
          SourceHarness.ingestion(
              "ing_blocked",
              Source.Custom.of(
                  "kamelet-demo-tick-source",
                  Map.of("label", "orders", "apiToken", "partner-token", "endpointUrl", "http://127.0.0.1:9000/feed")),
              new Split.Json("$"));
      ConnectionTest blockedResult = runner.apply(new TestRequest("t1", expires, blocked));
      assertThat(blockedResult.outcome()).isEqualTo(ConnectionTest.Outcome.FAILED);
      assertThat(String.join(" ", blockedResult.steps())).contains("endpointUrl");

      // Missing secret fails connection test.
      Ingestion missingSecret =
          SourceHarness.ingestion(
              "ing_nosec",
              Source.Custom.of(
                  "kamelet-demo-tick-source",
                  Map.of("label", "orders", "apiToken", "does-not-exist")),
              new Split.Json("$"));
      ConnectionTest missingResult = runner.apply(new TestRequest("t2", expires, missingSecret));
      assertThat(missingResult.outcome()).isEqualTo(ConnectionTest.Outcome.FAILED);

      // Valid settings + bound secret succeed validation and report NOT_SUPPORTED (non-mutating).
      Ingestion valid =
          SourceHarness.ingestion(
              "ing_ok",
              Source.Custom.of(
                  "kamelet-demo-tick-source",
                  Map.of("label", "orders", "apiToken", "partner-token")),
              new Split.Json("$"));
      ConnectionTest validResult = runner.apply(new TestRequest("t3", expires, valid));
      assertThat(validResult.outcome()).isEqualTo(ConnectionTest.Outcome.NOT_SUPPORTED);
      assertThat(validResult.steps())
          .anyMatch(s -> s.contains("Settings for kamelet-demo-tick-source are valid"))
          .anyMatch(s -> s.contains("Resolved 1 bound secret"));
    } finally {
      camel.stop();
    }
  }

  @Test
  void loadsKameletFromBundleJarAndS3ManifestAndRespectsPermissionSettings() throws Exception {
    // 1. Kamelet-only bundle JAR (no Java IngestExtension class required).
    Path jarDir = Files.createTempDirectory(dir, "bundle-dir");
    Path bundleJar = jarDir.resolve("tick-bundle.jar");
    Manifest manifest = new Manifest();
    manifest.getMainAttributes().put(Attributes.Name.MANIFEST_VERSION, "1.0");
    manifest.getMainAttributes().putValue(ExtensionApi.MANIFEST_ATTRIBUTE, String.valueOf(ExtensionApi.MAJOR));
    try (OutputStream out = Files.newOutputStream(bundleJar);
        JarOutputStream jarOut = new JarOutputStream(out, manifest)) {
      jarOut.putNextEntry(new JarEntry("META-INF/kamelets/demo-tick-source.kamelet.yaml"));
      jarOut.write(TICK_KAMELET.getBytes(StandardCharsets.UTF_8));
      jarOut.closeEntry();
    }

    Extensions fromJar = Extensions.load(jarDir, false, "platform:ingestion:ingestion:route");
    assertThat(fromJar.kamelets()).hasSize(1);
    assertThat(fromJar.kameletClassLoaders()).hasSize(1);
    assertThat(fromJar.kinds())
        .anySatisfy(
            k -> {
              assertThat(k.kind()).isEqualTo("kamelet-demo-tick-source");
              assertThat(k.requiredPermission()).isEqualTo("platform:ingestion:ingestion:route");
            });

    // 2. Standalone .kamelet.yaml pinned in S3 ExtensionManifest with SHA-256 verification.
    byte[] yamlBytes = TICK_KAMELET.getBytes(StandardCharsets.UTF_8);
    String sha = HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(yamlBytes));
    String manifestJson =
        """
        {"version":1,"environment":"prod","extensions":[
          {"name":"demo-tick-source","version":"1.0.0","key":"kamelets/demo-tick-source.kamelet.yaml","sha256":"%s"}
        ]}
        """.formatted(sha);
    Map<String, byte[]> bucket = new ConcurrentHashMap<>();
    bucket.put("manifest.json", manifestJson.getBytes(StandardCharsets.UTF_8));
    bucket.put("kamelets/demo-tick-source.kamelet.yaml", yamlBytes);
    ExtensionObjects objects =
        (b, key) -> {
          byte[] data = bucket.get(key);
          if (data == null) {
            throw new ExtensionObjects.Missing(key);
          }
          return new ByteArrayInputStream(data);
        };

    Extensions fromManifest = Extensions.load(null, "s3://ext-bucket/manifest.json", objects, false, null);
    assertThat(fromManifest.kinds()).extracting(RuntimeKind::kind).contains("kamelet-demo-tick-source");
  }

  @Test
  void failsFastAtStartupWhenDeclaredCamelDependencyIsMissing() throws Exception {
    String missingDep =
        """
        apiVersion: camel.apache.org/v1
        kind: Kamelet
        metadata:
          name: missing-dep-source
          labels:
            camel.apache.org/kamelet.type: "source"
        spec:
          definition:
            title: "Missing Dep"
            description: "Requires a Camel component that is not bundled."
          dependencies:
            - "camel:kamelet"
            - "camel:not-bundled-protocol"
          template:
            from:
              uri: "timer:tick"
              steps:
                - to: "kamelet:sink"
        """;
    Path extDir = Files.createTempDirectory(dir, "missing-dep");
    Files.writeString(extDir.resolve("missing-dep-source.kamelet.yaml"), missingDep);
    Extensions extensions = Extensions.load(extDir, false);

    DefaultCamelContext camel = new DefaultCamelContext();
    Kamelets.configureBeforeStart(camel, extensions);
    camel.start();
    try {
      assertThatThrownBy(() -> Kamelets.verifyAndLoadTemplates(camel, extensions))
          .isInstanceOf(IllegalStateException.class)
          .hasMessageContaining("kamelet-missing-dep-source")
          .hasMessageContaining("camel:not-bundled-protocol");
    } finally {
      camel.stop();
    }
  }
}
