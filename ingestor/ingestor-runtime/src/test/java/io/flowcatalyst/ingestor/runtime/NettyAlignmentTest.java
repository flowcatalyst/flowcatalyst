package io.flowcatalyst.ingestor.runtime;

import static org.assertj.core.api.Assertions.assertThat;

import io.netty.handler.ssl.SslContext;
import io.netty.handler.ssl.SslContextBuilder;
import io.netty.util.Version;
import java.util.Map;
import java.util.Set;
import java.util.TreeMap;
import java.util.TreeSet;
import javax.net.ssl.SSLException;
import org.junit.jupiter.api.Test;

/**
 * Guards against split Netty versions across Vert.x, AWS SDK, and amqp-client. A mismatch between
 * {@code netty-handler} and {@code netty-common} only surfaces when opening an outbound TLS
 * connection ({@link SslContextBuilder}), which in-process HTTP tests do not exercise.
 */
class NettyAlignmentTest {

  @Test
  void allNettyModulesShareOneVersion() {
    Map<String, Version> identified = Version.identify();
    Map<String, String> moduleVersions = new TreeMap<>();
    Set<String> distinctVersions = new TreeSet<>();

    for (Map.Entry<String, Version> entry : identified.entrySet()) {
      String artifact = entry.getKey();
      if (artifact.startsWith("netty-tcnative")) {
        // netty-tcnative-classes follows its own 2.x release line.
        continue;
      }
      String version = entry.getValue().artifactVersion();
      moduleVersions.put(artifact, version);
      distinctVersions.add(version);
    }

    assertThat(moduleVersions.size())
        .as("expected Netty modules on the runtime classpath, found: %s", moduleVersions)
        .isGreaterThanOrEqualTo(5);
    assertThat(distinctVersions)
        .as("Netty modules on the classpath must share one version, found: %s", moduleVersions)
        .hasSize(1);
  }

  @Test
  void nettyClientSslContextInitialises() throws SSLException {
    SslContext sslContext = SslContextBuilder.forClient().build();
    assertThat(sslContext).isNotNull();
    assertThat(sslContext.isClient()).isTrue();
  }
}
