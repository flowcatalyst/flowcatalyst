package io.flowcatalyst.ingestor.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import io.flowcatalyst.framework.core.AppOptions;
import io.flowcatalyst.framework.core.Running;
import io.flowcatalyst.ingestor.contract.RuntimeKind;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.Map;
import org.junit.jupiter.api.Test;
import org.junit.jupiter.api.io.TempDir;

/** The application starts from the config it ships, with no platform to talk to. */
class IngestRuntimeTest {

  @TempDir Path dir;

  private static Map<String, String> env() {
    Map<String, String> env = new HashMap<>();
    // Not local or test: the developer's own config/secrets.local.yaml is not read.
    env.put("APP_ENV", "ci");
    env.put("HTTP_PORT", "0");
    env.put("HTTP_HOST", "127.0.0.1");
    // Not local or test, so the platform must be https; nothing answers there.
    env.put("FLOWCATALYST_BASE_URL", "https://127.0.0.1:1");
    env.put("FLOWCATALYST_CLIENT_ID", "oac_test");
    env.put("FLOWCATALYST_CLIENT_SECRET", "test-secret");
    return env;
  }

  private static Running<IngestRuntime.Services> start(Map<String, String> env) {
    return IngestRuntime.start(AppOptions.builder().configDirectory(Path.of("config")).environment(env).build());
  }

  @Test
  void startsWithoutAPlatformAndReportsItAsDown() {
    try (Running<IngestRuntime.Services> app = start(env())) {
      assertThat(app.moduleIds()).containsExactly("core", "http-client", "flowcatalyst", "ingest-runtime", "http");
      assertThat(app.services().camel()).isNotNull();
      assertThat(app.services().camel().isStarted()).isTrue();
      // Camel's own threads (consumers, timers, scheduled polls) are virtual: every source is I/O bound.
      assertThat(System.getProperty(RuntimeModule.CAMEL_VIRTUAL_THREADS)).isEqualTo("true");
      assertThat(app.services().camel().getExecutorServiceManager().newThread("check", () -> {}).isVirtual()).isTrue();
      assertThat(app.health().check().isUp()).isFalse();
      assertThat(app.health().criticality("background:" + RuntimeModule.LOOP)).isNotNull();
      // The runtime is named after its host unless told, and carries no camel-route unless enabled.
      assertThat(app.config().get(RuntimeModule.RUNTIME_ID)).startsWith("runtime-");
      // The framework bounds each shutdown step by it: the routes get their 12 s, the goodbye 5 s, the traces 2 s.
      assertThat(app.shutdownDrain()).isEqualTo(java.time.Duration.ofSeconds(20));
      assertThat(app.services().extensions()).isNotNull();
      assertThat(app.services().extensions().kinds()).extracting(RuntimeKind::kind).doesNotContain("camel-route");
    }
  }

  @Test
  void theEnvironmentNamesTheRuntimeTheExtensionsDirectoryAndTheCamelFlag() {
    Map<String, String> env = env();
    env.put("INGEST_RUNTIME_ID", "runtime-blue");
    env.put("INGEST_EXTENSIONS_DIR", dir.toString());
    env.put("INGEST_CAMEL_ROUTES_ENABLED", "true");

    try (Running<IngestRuntime.Services> app = start(env)) {
      assertThat(app.config().get(RuntimeModule.RUNTIME_ID)).isEqualTo("runtime-blue");
      assertThat(app.services().extensions()).isNotNull();
      assertThat(app.services().extensions().kinds()).extracting(RuntimeKind::kind).contains("camel-route");
    }
  }

  @Test
  void aRuntimeIdThePlatformWouldRefuseStopsTheStart() {
    Map<String, String> env = env();
    env.put("INGEST_RUNTIME_ID", "runtime blue");

    assertThatThrownBy(() -> start(env).close())
        .hasStackTraceContaining("ingest.runtime-id");
  }

  @Test
  void aBadExtensionJarStopsTheStartAndNamesTheJar() throws Exception {
    Files.writeString(dir.resolve("bad.jar"), "not a jar");
    Map<String, String> env = env();
    env.put("INGEST_EXTENSIONS_DIR", dir.toString());

    assertThatThrownBy(() -> start(env).close())
        .hasStackTraceContaining("bad.jar");
  }
}
