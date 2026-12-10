package io.flowcatalyst.ingestor.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import io.flowcatalyst.ingestor.contract.SourceKind;
import java.util.Map;
import org.junit.jupiter.api.Test;

/** Parsing and schema mapping of Camel 4.24 source Kamelets into FlowCatalyst {@link SourceKind}s. */
class KameletDefinitionTest {

  private static final String KAFKA_LIKE =
      """
      apiVersion: camel.apache.org/v1
      kind: Kamelet
      metadata:
        name: kafka-source
        labels:
          camel.apache.org/kamelet.type: "source"
        annotations:
          camel.apache.org/kamelet.support.level: "Stable"
      spec:
        definition:
          title: "Kafka Source"
          description: |-
            Receive data from Kafka topics.

            Use it to stream records from an Apache Kafka cluster. This second paragraph is long and should not
            be included in the short summary reported to the platform.
          required:
            - topic
            - bootstrapServers
          properties:
            topic:
              title: Topic Names
              description: Comma separated list of Kafka topic names.
              type: string
            bootstrapServers:
              title: Bootstrap Servers
              description: Comma separated list of Kafka Broker URLs.
              type: string
            saslAuthType:
              title: SASL Auth Type
              type: string
              enum:
                - NONE
                - PLAIN
                - SCRAM_SHA_256
              default: PLAIN
            saslUsername:
              title: Username
              type: string
              x-descriptors:
                - urn:camel:group:credentials
            saslPassword:
              title: Password
              type: string
              format: password
              x-descriptors:
                - urn:camel:group:credentials
            autoCommitEnable:
              title: Auto Commit
              type: boolean
              default: true
            pollTimeoutMs:
              title: Poll Timeout
              type: integer
              minimum: 100
              maximum: 60000
              default: 5000
            personal-token:
              title: Personal Token
              type: string
              format: password
            certificate:
              title: Certificate
              type: binary
        dependencies:
          - "camel:jackson3"
          - "camel:kafka"
          - "camel:kamelet"
        template:
          from:
            uri: "kafka:{{topic}}"
            steps:
              - to: "kamelet:sink"
      """;

  @Test
  void mapsCamel424SourceSchemaSecretsChoicesDefaultsAndAliasedPropertyNames() {
    KameletDefinition def = KameletDefinition.parse(KAFKA_LIKE, "kafka-source.kamelet.yaml", null);

    assertThat(def.kameletName()).isEqualTo("kafka-source");
    assertThat(def.kind().type()).isEqualTo("kamelet-kafka-source");
    assertThat(def.kind().name()).isEqualTo("Kafka Source");
    assertThat(def.kind().description()).isEqualTo("Receive data from Kafka topics.");
    assertThat(def.dependencies()).containsExactly("camel:jackson3", "camel:kafka", "camel:kamelet");
    assertThat(def.requiredPermission()).isNull();
    assertThat(def.payloadIdentityExpression())
        .isEqualTo("${header.kafka-topic}|${header.kafka-partition}|${header.kafka-offset}");

    Map<String, SourceKind.Field> fields =
        def.kind().fields().stream().collect(java.util.stream.Collectors.toMap(SourceKind.Field::name, f -> f));

    assertThat(fields.get("topic").type()).isEqualTo(SourceKind.Type.TEXT);
    assertThat(fields.get("topic").required()).isTrue();

    assertThat(fields.get("saslAuthType").type()).isEqualTo(SourceKind.Type.CHOICE);
    assertThat(fields.get("saslAuthType").choiceList()).containsExactly("NONE", "PLAIN", "SCRAM_SHA_256");
    assertThat(fields.get("saslAuthType").defaultValue()).isEqualTo("PLAIN");

    // Username has urn:camel:group:credentials without format: password -> plain TEXT, not SECRET.
    assertThat(fields.get("saslUsername").type()).isEqualTo(SourceKind.Type.TEXT);
    assertThat(fields.get("saslPassword").type()).isEqualTo(SourceKind.Type.SECRET);

    assertThat(fields.get("autoCommitEnable").type()).isEqualTo(SourceKind.Type.BOOLEAN);
    assertThat(fields.get("autoCommitEnable").defaultValue()).isEqualTo("true");

    assertThat(fields.get("pollTimeoutMs").type()).isEqualTo(SourceKind.Type.INTEGER);
    assertThat(fields.get("pollTimeoutMs").min()).isEqualTo("100");
    assertThat(fields.get("pollTimeoutMs").max()).isEqualTo("60000");
    assertThat(fields.get("pollTimeoutMs").defaultValue()).isEqualTo("5000");

    // Hyphenated Kamelet property normalized to camelCase field name, mapped back to original property.
    assertThat(fields.get("personalToken").type()).isEqualTo(SourceKind.Type.SECRET);
    assertThat(def.fieldToProperty().get("personalToken")).isEqualTo("personal-token");
    assertThat(def.secretFields()).containsExactlyInAnyOrder("saslPassword", "personalToken");

    assertThat(fields.get("certificate").type()).isEqualTo(SourceKind.Type.MULTILINE);
  }

  @Test
  void readsCustomFlowCatalystAnnotationsAndTruncatesOverlongDescriptions() {
    String longDesc = "A".repeat(600);
    String yaml =
        """
        apiVersion: camel.apache.org/v1
        kind: Kamelet
        metadata:
          name: partner-feed-source
          labels:
            camel.apache.org/kamelet.type: "source"
          annotations:
            flowcatalyst.io/payload-identity: "${header.X-Feed-Id}"
            flowcatalyst.io/required-permission: "platform:ingestion:ingestion:route"
        spec:
          definition:
            title: "Partner Feed"
            description: "%s"
          template:
            from:
              uri: "timer:tick"
              steps:
                - to: "kamelet:sink"
        """.formatted(longDesc);

    KameletDefinition def = KameletDefinition.parse(yaml, "partner-feed-source.kamelet.yaml", null);

    assertThat(def.kind().description()).hasSize(KameletDefinition.MAX_DESCRIPTION_LENGTH);
    assertThat(def.kind().description()).endsWith("...");
    assertThat(def.payloadIdentityExpression()).isEqualTo("${header.X-Feed-Id}");
    assertThat(def.requiredPermission()).isEqualTo("platform:ingestion:ingestion:route");
  }

  @Test
  void refusesNonSourceKameletsMissingTemplateAndOverlongNames() {
    String sink =
        """
        apiVersion: camel.apache.org/v1
        kind: Kamelet
        metadata:
          name: log-sink
          labels:
            camel.apache.org/kamelet.type: "sink"
        spec:
          template:
            from:
              uri: "kamelet:source"
              steps:
                - to: "log:info"
        """;
    assertThatThrownBy(() -> KameletDefinition.parse(sink, "log-sink.kamelet.yaml", null))
        .isInstanceOf(IllegalStateException.class)
        .hasMessageContaining("log-sink.kamelet.yaml")
        .hasMessageContaining("only 'source' Kamelets");

    String tooLong =
        """
        apiVersion: camel.apache.org/v1
        kind: Kamelet
        metadata:
          name: a-very-long-kamelet-name-that-exceeds-fifty-chars-source
          labels:
            camel.apache.org/kamelet.type: "source"
        spec:
          template:
            from:
              uri: "timer:tick"
              steps:
                - to: "kamelet:sink"
        """;
    assertThatThrownBy(() -> KameletDefinition.parse(tooLong, "long.kamelet.yaml", null))
        .isInstanceOf(IllegalStateException.class)
        .hasMessageContaining("exceeds maximum length of 50");

    String noTemplate =
        """
        apiVersion: camel.apache.org/v1
        kind: Kamelet
        metadata:
          name: broken-source
          labels:
            camel.apache.org/kamelet.type: "source"
        spec:
          definition:
            title: "Broken"
        """;
    assertThatThrownBy(() -> KameletDefinition.parse(noTemplate, "broken.kamelet.yaml", null))
        .isInstanceOf(IllegalStateException.class)
        .hasMessageContaining("no spec.template");
  }
}
