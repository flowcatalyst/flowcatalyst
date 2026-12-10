package io.flowcatalyst.ingestor.runtime;

import io.flowcatalyst.ingestor.contract.SourceKind;
import java.util.ArrayList;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Locale;
import java.util.Map;
import java.util.Set;
import java.util.regex.Pattern;
import org.jspecify.annotations.Nullable;
import org.snakeyaml.engine.v2.api.Load;
import org.snakeyaml.engine.v2.api.LoadSettings;
import org.snakeyaml.engine.v2.exceptions.YamlEngineException;
import tools.jackson.databind.JsonNode;

/**
 * A parsed Apache Camel source Kamelet ({@code *-source.kamelet.yaml}), mapped to a FlowCatalyst
 * {@link SourceKind}.
 *
 * <p>Only {@code source} Kamelets ({@code metadata.labels["camel.apache.org/kamelet.type"] ==
 * "source"}) are accepted. Property schemas in {@code spec.definition.properties} map directly to
 * {@link SourceKind.Field}s, with {@code format: password} becoming {@link SourceKind.Type#SECRET}
 * so the platform renders password inputs and binds client-scoped secrets.
 */
final class KameletDefinition {

  /** Prefix prepended to every Kamelet's {@code metadata.name} to form its FlowCatalyst kind. */
  static final String KIND_PREFIX = "kamelet-";

  /** Maximum length of a FlowCatalyst {@code RuntimeKind.kind} (Go platform {@code kinds.go}). */
  static final int MAX_KIND_LENGTH = 50;

  /** Maximum length of a FlowCatalyst {@code RuntimeKind.description} (Go platform {@code kinds.go}). */
  static final int MAX_DESCRIPTION_LENGTH = 500;

  /** Optional Kamelet annotation naming a Camel Simple expression for {@code ingestPayloadIdentity}. */
  static final String ANNOTATION_PAYLOAD_IDENTITY = "flowcatalyst.io/payload-identity";

  /** Optional Kamelet annotation naming a platform permission required to author ingestions of this kind. */
  static final String ANNOTATION_REQUIRED_PERMISSION = "flowcatalyst.io/required-permission";

  private static final String LABEL_KAMELET_TYPE = "camel.apache.org/kamelet.type";

  private static final Pattern KAMELET_NAME = Pattern.compile("[a-z][a-z0-9]*(-[a-z0-9]+)*");

  /** Built-in idempotency expressions for common official Camel 4.24 source Kamelets. */
  private static final Map<String, String> BUILTIN_PAYLOAD_IDENTITIES =
      Map.of(
          "kafka-source", "${header.kafka-topic}|${header.kafka-partition}|${header.kafka-offset}",
          "smb-source", "${header.CamelSmbUncPath}@${header.CamelFileLastModified}|${header.CamelFileLength}",
          "debezium-postgresql-source", "${header.debezium-table}|${header.debezium-key}|${header.CamelDebeziumSourceMetadata[lsn]}");

  private final String kameletName;
  private final String yaml;
  private final SourceKind kind;
  private final Map<String, String> fieldToProperty;
  private final Set<String> secretFields;
  private final List<String> dependencies;
  private final @Nullable String requiredPermission;
  private final @Nullable String payloadIdentityExpression;
  private final String origin;
  private final @Nullable ClassLoader classLoader;

  private KameletDefinition(
      String kameletName,
      String yaml,
      SourceKind kind,
      Map<String, String> fieldToProperty,
      Set<String> secretFields,
      List<String> dependencies,
      @Nullable String requiredPermission,
      @Nullable String payloadIdentityExpression,
      String origin,
      @Nullable ClassLoader classLoader) {
    this.kameletName = kameletName;
    this.yaml = yaml;
    this.kind = kind;
    this.fieldToProperty = Map.copyOf(fieldToProperty);
    this.secretFields = Set.copyOf(secretFields);
    this.dependencies = List.copyOf(dependencies);
    this.requiredPermission = requiredPermission;
    this.payloadIdentityExpression = payloadIdentityExpression;
    this.origin = origin;
    this.classLoader = classLoader;
  }

  /**
   * Parses and validates a source Kamelet YAML document.
   *
   * @param yaml the raw Kamelet YAML
   * @param origin where the YAML came from (file name, jar entry, or class path), named in errors
   * @param classLoader the bundle jar's class loader when loaded from a jar, or null
   * @return the parsed definition
   * @throws IllegalStateException when the YAML is malformed, not a source Kamelet, or its schema
   *     cannot be represented as a {@link SourceKind}
   */
  static KameletDefinition parse(String yaml, String origin, @Nullable ClassLoader classLoader) {
    if (yaml == null || yaml.isBlank()) {
      throw new IllegalStateException(origin + ": Kamelet YAML is empty");
    }
    Object loaded;
    try {
      loaded = new Load(LoadSettings.builder().setLabel(origin).build()).loadFromString(yaml);
    } catch (YamlEngineException e) {
      throw new IllegalStateException(origin + ": invalid YAML: " + e.getMessage(), e);
    }
    Map<String, Object> root = requireMap(loaded, origin, "root document");
    String apiVersion = stringValue(root.get("apiVersion"));
    if (apiVersion == null || !apiVersion.startsWith("camel.apache.org/")) {
      throw new IllegalStateException(origin + ": expected apiVersion starting with 'camel.apache.org/', got '" + apiVersion + "'");
    }
    String docKind = stringValue(root.get("kind"));
    if (!"Kamelet".equals(docKind)) {
      throw new IllegalStateException(origin + ": expected kind 'Kamelet', got '" + docKind + "'");
    }

    Map<String, Object> metadata = requireMap(root.get("metadata"), origin, "metadata");
    String kameletName = stringValue(metadata.get("name"));
    if (kameletName == null || kameletName.isBlank() || !KAMELET_NAME.matcher(kameletName).matches()) {
      throw new IllegalStateException(origin + ": metadata.name '" + kameletName + "' must be lowercase words joined by '-'");
    }
    String type = KIND_PREFIX + kameletName;
    if (type.length() > MAX_KIND_LENGTH) {
      throw new IllegalStateException(origin + ": kind name '" + type + "' exceeds maximum length of " + MAX_KIND_LENGTH + " characters");
    }

    Map<String, Object> labels = optionalMap(metadata.get("labels"), origin, "metadata.labels");
    String kameletType = stringValue(labels.get(LABEL_KAMELET_TYPE));
    if (!"source".equals(kameletType)) {
      throw new IllegalStateException(
          origin + ": Kamelet '" + kameletName + "' has type '" + kameletType + "'; only 'source' Kamelets can be used as ingestion sources");
    }

    Map<String, Object> annotations = optionalMap(metadata.get("annotations"), origin, "metadata.annotations");
    String requiredPermission = nonBlank(stringValue(annotations.get(ANNOTATION_REQUIRED_PERMISSION)));
    String payloadIdentity = nonBlank(stringValue(annotations.get(ANNOTATION_PAYLOAD_IDENTITY)));
    if (payloadIdentity == null) {
      payloadIdentity = BUILTIN_PAYLOAD_IDENTITIES.get(kameletName);
    }

    Map<String, Object> spec = requireMap(root.get("spec"), origin, "spec");
    if (!(spec.get("template") instanceof Map<?, ?>)) {
      throw new IllegalStateException(origin + ": Kamelet '" + kameletName + "' has no spec.template");
    }
    Map<String, Object> definition = optionalMap(spec.get("definition"), origin, "spec.definition");
    String title = nonBlank(stringValue(definition.get("title")));
    if (title == null) {
      title = humanize(kameletName);
    }
    String description = summarizeDescription(stringValue(definition.get("description")), title);

    Set<String> required = new LinkedHashSet<>();
    if (definition.get("required") instanceof List<?> reqList) {
      for (Object item : reqList) {
        String name = stringValue(item);
        if (name != null && !name.isBlank()) {
          required.add(name);
        }
      }
    }

    Map<String, Object> properties = optionalMap(definition.get("properties"), origin, "spec.definition.properties");
    List<SourceKind.Field> fields = new ArrayList<>();
    Map<String, String> fieldToProperty = new LinkedHashMap<>();
    Set<String> secretFields = new LinkedHashSet<>();

    for (Map.Entry<String, Object> entry : properties.entrySet()) {
      String propName = entry.getKey();
      Map<String, Object> prop = requireMap(entry.getValue(), origin, "spec.definition.properties." + propName);
      String fieldName = toFieldName(propName, origin, kameletName);
      if (fieldToProperty.containsKey(fieldName)) {
        throw new IllegalStateException(
            origin + ": Kamelet '" + kameletName + "' maps both '" + fieldToProperty.get(fieldName) + "' and '" + propName
                + "' to setting name '" + fieldName + "'");
      }
      fieldToProperty.put(fieldName, propName);
      SourceKind.Field field = buildField(fieldName, propName, prop, required.contains(propName), origin);
      fields.add(field);
      if (field.type() == SourceKind.Type.SECRET) {
        secretFields.add(fieldName);
      }
    }

    List<String> dependencies = new ArrayList<>();
    if (spec.get("dependencies") instanceof List<?> deps) {
      for (Object item : deps) {
        String dep = stringValue(item);
        if (dep != null && !dep.isBlank()) {
          dependencies.add(dep.strip());
        }
      }
    }

    SourceKind sourceKind;
    try {
      sourceKind = new SourceKind(type, title, description, fields);
    } catch (IllegalArgumentException e) {
      throw new IllegalStateException(origin + ": " + e.getMessage(), e);
    }

    return new KameletDefinition(
        kameletName,
        yaml,
        sourceKind,
        fieldToProperty,
        secretFields,
        dependencies,
        requiredPermission,
        payloadIdentity,
        origin,
        classLoader);
  }

  /** The Kamelet's own {@code metadata.name} (e.g. {@code kafka-source}). */
  String kameletName() {
    return kameletName;
  }

  /** The raw YAML document defining the Kamelet. */
  String yaml() {
    return yaml;
  }

  /** The FlowCatalyst {@link SourceKind} reported to the platform. */
  SourceKind kind() {
    return kind;
  }

  /** Maps FlowCatalyst setting field names to the Kamelet's own property names. */
  Map<String, String> fieldToProperty() {
    return fieldToProperty;
  }

  /** FlowCatalyst setting field names typed as {@link SourceKind.Type#SECRET}. */
  Set<String> secretFields() {
    return secretFields;
  }

  /** Dependencies declared under {@code spec.dependencies} (e.g. {@code camel:kafka}). */
  List<String> dependencies() {
    return dependencies;
  }

  /** Optional platform permission required by this Kamelet's annotation, or null. */
  @Nullable String requiredPermission() {
    return requiredPermission;
  }

  /** Optional Camel Simple expression producing {@code ingestPayloadIdentity}, or null. */
  @Nullable String payloadIdentityExpression() {
    return payloadIdentityExpression;
  }

  /** Where this Kamelet was loaded from (jar, file, or class path). */
  String origin() {
    return origin;
  }

  /** The bundle jar's class loader when loaded from a jar, or null. */
  @Nullable ClassLoader classLoader() {
    return classLoader;
  }

  private static SourceKind.Field buildField(
      String fieldName, String propName, Map<String, Object> prop, boolean isRequired, String origin) {
    String label = nonBlank(stringValue(prop.get("title")));
    if (label == null) {
      label = humanize(propName);
    }
    String format = stringValue(prop.get("format"));
    String jsonType = stringValue(prop.get("type"));
    List<String> choices = readChoices(prop.get("enum"));

    SourceKind.Type type = mapType(jsonType, format, choices);
    SourceKind.FieldBuilder builder = SourceKind.field(fieldName, label, type);

    String description = nonBlank(stringValue(prop.get("description")));
    if (description != null) {
      builder.description(truncate(collapseWhitespace(description), MAX_DESCRIPTION_LENGTH));
    }
    if (isRequired) {
      builder.required();
    }
    if (type == SourceKind.Type.CHOICE) {
      builder.choices(choices);
    }

    if (type == SourceKind.Type.INTEGER) {
      String min = wholeNumber(prop.get("minimum"));
      String max = wholeNumber(prop.get("maximum"));
      if (min != null || max != null) {
        builder.between(min, max);
      }
    }

    if (type == SourceKind.Type.TEXT) {
      String pattern = nonBlank(stringValue(prop.get("pattern")));
      if (pattern != null) {
        try {
          builder.pattern(pattern);
        } catch (RuntimeException e) {
          throw new IllegalStateException(origin + ": property '" + propName + "' has an invalid pattern '" + pattern + "': " + e.getMessage(), e);
        }
      }
    }

    String defaultValue = mapDefault(prop.get("default"), type);
    if (defaultValue != null && type != SourceKind.Type.SECRET) {
      // Only attach defaults that satisfy the field's own validation rules (e.g. skip blank defaults on TEXT/CHOICE).
      SourceKind.Field probe = builder.build();
      JsonNode defaultNode = probeNode(defaultValue, type);
      if (defaultNode != null && probe.problem(defaultNode) == null) {
        builder.defaultValue(defaultValue);
      }
    }

    return builder.build();
  }

  private static SourceKind.Type mapType(@Nullable String jsonType, @Nullable String format, List<String> choices) {
    if ("password".equalsIgnoreCase(format)) {
      return SourceKind.Type.SECRET;
    }
    if (!choices.isEmpty()) {
      return SourceKind.Type.CHOICE;
    }
    if (jsonType == null) {
      return SourceKind.Type.TEXT;
    }
    return switch (jsonType.toLowerCase(Locale.ROOT)) {
      case "boolean" -> SourceKind.Type.BOOLEAN;
      case "integer", "long" -> SourceKind.Type.INTEGER;
      case "binary" -> SourceKind.Type.MULTILINE;
      default -> SourceKind.Type.TEXT;
    };
  }

  private static List<String> readChoices(@Nullable Object raw) {
    if (!(raw instanceof List<?> list) || list.isEmpty()) {
      return List.of();
    }
    List<String> out = new ArrayList<>();
    for (Object item : list) {
      String text = stringValue(item);
      if (text != null && !text.isBlank()) {
        out.add(text);
      }
    }
    return List.copyOf(out);
  }

  private static @Nullable String mapDefault(@Nullable Object raw, SourceKind.Type type) {
    if (raw == null) {
      return null;
    }
    return switch (type) {
      case BOOLEAN -> raw instanceof Boolean b ? Boolean.toString(b) : parseBooleanDefault(raw.toString());
      case INTEGER -> wholeNumber(raw);
      case MULTILINE -> raw.toString();
      default -> {
        String s = raw.toString();
        yield s.isBlank() ? null : s;
      }
    };
  }

  private static @Nullable String parseBooleanDefault(String text) {
    String stripped = text.strip().toLowerCase(Locale.ROOT);
    return "true".equals(stripped) || "false".equals(stripped) ? stripped : null;
  }

  private static @Nullable String wholeNumber(@Nullable Object raw) {
    if (raw == null) {
      return null;
    }
    if (raw instanceof Number n) {
      double d = n.doubleValue();
      long l = n.longValue();
      return d == (double) l ? Long.toString(l) : null;
    }
    String s = raw.toString().strip();
    try {
      return Long.toString(Long.parseLong(s));
    } catch (NumberFormatException e) {
      return null;
    }
  }

  private static @Nullable JsonNode probeNode(String value, SourceKind.Type type) {
    return switch (type) {
      case BOOLEAN -> tools.jackson.databind.node.JsonNodeFactory.instance.booleanNode(Boolean.parseBoolean(value));
      case INTEGER -> {
        try {
          yield tools.jackson.databind.node.JsonNodeFactory.instance.numberNode(Long.parseLong(value));
        } catch (NumberFormatException e) {
          yield null;
        }
      }
      default -> tools.jackson.databind.node.JsonNodeFactory.instance.stringNode(value);
    };
  }

  /**
   * Normalizes a Kamelet property name into a valid {@link SourceKind#FIELD_NAME}
   * ({@code [a-zA-Z][a-zA-Z0-9]*}, not {@code kind}). Standard camelCase property names pass through
   * unchanged; hyphen/underscore-delimited names (such as {@code personal-token}) become camelCase
   * ({@code personalToken}).
   */
  static String toFieldName(String propName, String origin, String kameletName) {
    if (SourceKind.FIELD_NAME.matcher(propName).matches() && !"kind".equals(propName)) {
      return propName;
    }
    StringBuilder out = new StringBuilder();
    boolean upperNext = false;
    for (int i = 0; i < propName.length(); i++) {
      char c = propName.charAt(i);
      if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')) {
        if (out.isEmpty() && c >= '0' && c <= '9') {
          out.append('p');
        }
        out.append(upperNext ? Character.toUpperCase(c) : c);
        upperNext = false;
      } else {
        upperNext = !out.isEmpty();
      }
    }
    String candidate = out.toString();
    if ("kind".equals(candidate)) {
      candidate = "kameletKind";
    }
    if (!SourceKind.FIELD_NAME.matcher(candidate).matches()) {
      throw new IllegalStateException(
          origin + ": Kamelet '" + kameletName + "' property '" + propName + "' cannot be mapped to a valid setting name");
    }
    return candidate;
  }

  /**
   * Extracts the first paragraph of a Kamelet's description (Camel 4.24's one-line summary),
   * collapses whitespace, and caps at {@link #MAX_DESCRIPTION_LENGTH}.
   */
  static String summarizeDescription(@Nullable String raw, String fallback) {
    if (raw == null || raw.isBlank()) {
      return truncate(fallback, MAX_DESCRIPTION_LENGTH);
    }
    String normalized = raw.replace("\r\n", "\n").strip();
    int blankLine = normalized.indexOf("\n\n");
    String firstParagraph = blankLine >= 0 ? normalized.substring(0, blankLine) : normalized;
    String clean = collapseWhitespace(firstParagraph);
    return clean.isEmpty() ? truncate(fallback, MAX_DESCRIPTION_LENGTH) : truncate(clean, MAX_DESCRIPTION_LENGTH);
  }

  private static String collapseWhitespace(String text) {
    return text.replaceAll("\\s+", " ").strip();
  }

  private static String truncate(String text, int max) {
    if (text.length() <= max) {
      return text;
    }
    return text.substring(0, max - 3).stripTrailing() + "...";
  }

  private static String humanize(String slug) {
    String[] parts = slug.split("[-_]+");
    StringBuilder out = new StringBuilder();
    for (String part : parts) {
      if (part.isEmpty()) {
        continue;
      }
      if (!out.isEmpty()) {
        out.append(' ');
      }
      out.append(Character.toUpperCase(part.charAt(0)));
      if (part.length() > 1) {
        out.append(part.substring(1));
      }
    }
    return out.isEmpty() ? slug : out.toString();
  }

  @SuppressWarnings("unchecked")
  private static Map<String, Object> requireMap(@Nullable Object value, String origin, String path) {
    if (!(value instanceof Map<?, ?> map)) {
      throw new IllegalStateException(origin + ": " + path + " must be a mapping");
    }
    Map<String, Object> out = new LinkedHashMap<>();
    for (Map.Entry<?, ?> entry : map.entrySet()) {
      if (!(entry.getKey() instanceof String key)) {
        throw new IllegalStateException(origin + ": " + path + " contains a non-string key");
      }
      out.put(key, entry.getValue());
    }
    return out;
  }

  private static Map<String, Object> optionalMap(@Nullable Object value, String origin, String path) {
    return value == null ? Map.of() : requireMap(value, origin, path);
  }

  private static @Nullable String stringValue(@Nullable Object value) {
    return value == null ? null : value.toString();
  }

  private static @Nullable String nonBlank(@Nullable String value) {
    return value == null || value.isBlank() ? null : value.strip();
  }
}
