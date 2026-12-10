package io.flowcatalyst.ingestor.runtime;

import io.flowcatalyst.framework.config.Secret;
import io.flowcatalyst.ingestor.contract.ExtensionKind;
import io.flowcatalyst.ingestor.contract.SourceKind;
import io.flowcatalyst.ingestor.extension.ExtensionContext;
import io.flowcatalyst.ingestor.extension.IngestExtension;
import io.flowcatalyst.ingestor.extension.InvalidSettingsException;
import io.flowcatalyst.ingestor.extension.Settings;
import java.io.IOException;
import java.net.URI;
import java.net.URL;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Collections;
import java.util.Enumeration;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.Properties;
import java.util.Set;
import java.util.concurrent.ConcurrentHashMap;
import org.apache.camel.CamelContext;
import org.apache.camel.Endpoint;
import org.apache.camel.component.kamelet.KameletComponent;
import org.apache.camel.component.kamelet.KameletEndpoint;
import org.apache.camel.model.ModelCamelContext;
import org.apache.camel.support.PluginHelper;
import org.apache.camel.support.ResourceHelper;
import org.jspecify.annotations.Nullable;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

/**
 * Configures and runs Apache Camel source Kamelets inside the ingestor's {@link CamelContext}.
 *
 * <p>Kamelets run standalone (no Kubernetes, no remote GitHub fetching, no runtime Maven downloads).
 * Configuration values and resolved secrets are passed per ingestion through {@link
 * KameletComponent#getRouteProperties()} keyed by {@code <ingestionId>-source}, never interpolated
 * into endpoint URIs, and removed when the ingestion stops.
 */
final class Kamelets {

  private static final Logger LOG = LoggerFactory.getLogger(Kamelets.class);

  /** Camel dependencies always satisfied by the base runtime or core engine. */
  private static final Set<String> ALWAYS_PRESENT =
      Set.of("core", "kamelet", "yaml-dsl", "bean", "direct", "log", "timer", "stub", "seda", "controlbus", "language", "scheduler");

  /** Mapping from Camel dependency aliases whose META-INF service path differs from their artifact suffix. */
  private static final Map<String, String> DEPENDENCY_PROBES =
      Map.of(
          "jackson3", "META-INF/services/org/apache/camel/transformer/application-json",
          "jackson", "META-INF/services/org/apache/camel/dataformat/jackson",
          "https", "META-INF/services/org/apache/camel/component/http",
          "sftp", "META-INF/services/org/apache/camel/component/sftp",
          "ftps", "META-INF/services/org/apache/camel/component/ftps",
          "ftp", "META-INF/services/org/apache/camel/component/ftp");

  private static final List<String> SERVICE_PREFIXES =
      List.of(
          "META-INF/services/org/apache/camel/component/",
          "META-INF/services/org/apache/camel/dataformat/",
          "META-INF/services/org/apache/camel/language/",
          "META-INF/services/org/apache/camel/transformer/");

  private Kamelets() {}

  /**
   * Wires any Kamelet bundle class loaders onto {@code camel} before it starts, disables remote
   * Kamelet fetching, and installs a thread-safe {@code routeProperties} map on {@link
   * KameletComponent}.
   *
   * @param camel the Camel context, before {@link CamelContext#start()}
   * @param extensions the loaded extensions (which may include Kamelet bundles)
   */
  static void configureBeforeStart(CamelContext camel, Extensions extensions) {
    List<ClassLoader> bundleLoaders = extensions.kameletClassLoaders();
    if (!bundleLoaders.isEmpty()) {
      ClassLoader parent = camel.getApplicationContextClassLoader();
      if (parent == null) {
        parent = Kamelets.class.getClassLoader();
      }
      camel.setApplicationContextClassLoader(new CompositeClassLoader(parent, bundleLoaders));
    }
    configureComponent(camel);
  }

  /**
   * Verifies that every loaded Kamelet's declared {@code camel:*} dependencies are available and
   * pre-loads its route template into {@code camel}. Fails fast at startup if a required Camel
   * component is missing.
   *
   * @param camel the started Camel context
   * @param extensions the loaded extensions
   * @throws IllegalStateException when a Kamelet's dependency is missing or its template cannot load
   */
  static void verifyAndLoadTemplates(CamelContext camel, Extensions extensions) {
    Collection<KameletDefinition> definitions = extensions.kamelets();
    if (definitions.isEmpty()) {
      return;
    }
    ClassLoader resolver = effectiveClassLoader(camel);
    for (KameletDefinition def : definitions) {
      verifyDependencies(def, resolver);
      ensureTemplateLoaded(camel, def);
    }
    LOG.info(
        "kamelets: loaded {} source kamelet(s): {}",
        definitions.size(),
        String.join(", ", definitions.stream().map(d -> d.kind().type()).sorted().toList()));
  }

  /**
   * Checks that every {@code camel:<name>} dependency declared by {@code def} is present on {@code
   * loader}. Non-Camel dependencies (such as {@code mvn:...}) are ignored because production bundles
   * are pre-packaged offline.
   */
  static void verifyDependencies(KameletDefinition def, ClassLoader loader) {
    for (String dep : def.dependencies()) {
      if (!dep.startsWith("camel:")) {
        continue;
      }
      String name = dep.substring("camel:".length()).strip();
      if (name.isEmpty() || ALWAYS_PRESENT.contains(name)) {
        continue;
      }
      if (!isCamelDependencyPresent(name, loader)) {
        throw new IllegalStateException(
            def.kind().type()
                + " ("
                + def.origin()
                + ") requires Camel dependency '"
                + dep
                + "', which is not on the class path or in its bundle jar");
      }
    }
  }

  private static boolean isCamelDependencyPresent(String name, ClassLoader loader) {
    String mapped = DEPENDENCY_PROBES.get(name);
    if (mapped != null) {
      return loader.getResource(mapped) != null;
    }
    for (String prefix : SERVICE_PREFIXES) {
      if (loader.getResource(prefix + name) != null) {
        return true;
      }
    }
    return false;
  }

  /** Ensures {@link KameletComponent} has offline-only location and a concurrent routeProperties map. */
  static KameletComponent configureComponent(CamelContext camel) {
    KameletComponent component = camel.getComponent("kamelet", KameletComponent.class);
    // Never fetch Kamelets from GitHub or arbitrary locations at runtime; only vetted loaded templates run.
    component.setLocation("");
    synchronized (component) {
      if (!(component.getRouteProperties() instanceof ConcurrentHashMap<?, ?>)) {
        Map<String, Properties> existing = component.getRouteProperties();
        ConcurrentHashMap<String, Properties> concurrent = new ConcurrentHashMap<>();
        if (existing != null) {
          concurrent.putAll(existing);
        }
        component.setRouteProperties(concurrent);
      }
    }
    return component;
  }

  /** Loads {@code def}'s route template into {@code camel} once (idempotent and synchronized). */
  static void ensureTemplateLoaded(CamelContext camel, KameletDefinition def) {
    synchronized (camel) {
      if (camel instanceof ModelCamelContext model && model.getRouteTemplateDefinition(def.kameletName()) != null) {
        return;
      }
      try {
        PluginHelper.getRoutesLoader(camel)
            .loadRoutes(ResourceHelper.fromString(def.kameletName() + ".kamelet.yaml", def.yaml()));
      } catch (Exception e) {
        throw new IllegalStateException(
            "Kamelet '" + def.kameletName() + "' (" + def.origin() + ") could not be loaded into Camel: " + e.getMessage(),
            e);
      }
    }
  }

  /**
   * Removes any per-route properties stored for {@code ingestionId} so resolved secret values are
   * dropped from memory as soon as the ingestion stops or is rebuilt.
   */
  static void forget(CamelContext camel, String ingestionId) {
    if (camel.hasComponent("kamelet") instanceof KameletComponent component) {
      Map<String, Properties> routeProps = component.getRouteProperties();
      if (routeProps != null) {
        routeProps.remove(routeId(ingestionId));
      }
    }
  }

  /** Clears resolved parameter values held by a stopped {@link KameletEndpoint}. */
  static void clearEndpointProperties(@Nullable Endpoint endpoint) {
    if (endpoint instanceof KameletEndpoint ke && ke.getKameletProperties() != null) {
      try {
        ke.getKameletProperties().clear();
      } catch (UnsupportedOperationException ignored) {
        // Unmodifiable map: nothing to clear.
      }
    }
  }

  /** The route id given to the Kamelet's instantiated template route for {@code ingestionId}. */
  static String routeId(String ingestionId) {
    return ingestionId + IngestionRoute.SOURCE_ROUTE;
  }

  private static ClassLoader effectiveClassLoader(CamelContext camel) {
    ClassLoader loader = camel.getApplicationContextClassLoader();
    return loader != null ? loader : Kamelets.class.getClassLoader();
  }

  /**
   * Adapts a {@link KameletDefinition} into an {@link IngestExtension} so it uses the exact same
   * validation, secret resolution, rotation, and reporting path as Java extensions.
   */
  static final class SourceExtension implements IngestExtension {

    private final KameletDefinition definition;
    private final @Nullable String requiredPermission;

    SourceExtension(KameletDefinition definition, @Nullable String defaultRequiredPermission) {
      this.definition = definition;
      this.requiredPermission =
          definition.requiredPermission() != null ? definition.requiredPermission() : defaultRequiredPermission;
    }

    KameletDefinition definition() {
      return definition;
    }

    @Nullable String requiredPermission() {
      return requiredPermission;
    }

    @Override
    public ExtensionKind kind() {
      return definition::kind;
    }

    /**
     * Builds the Kamelet endpoint using {@code guard} to verify any absolute URL or JDBC settings
     * before starting the route.
     */
    Endpoint buildEndpoint(ExtensionContext context, Map<String, tools.jackson.databind.JsonNode> rawSettings, OutboundGuard guard) throws Exception {
      Properties props = resolveParameters(context.settings(), rawSettings, guard, null);
      CamelContext camel = context.camel();
      KameletComponent component = configureComponent(camel);
      ensureTemplateLoaded(camel, definition);
      String id = routeId(context.ingestion().id());
      component.getRouteProperties().put(id, props);
      try {
        // Parameters and secrets travel via routeProperties[id], never in the URI.
        return component.createEndpoint("kamelet:" + definition.kameletName() + "/" + id);
      } catch (Exception e) {
        component.getRouteProperties().remove(id);
        throw e;
      }
    }

    /**
     * Validates settings, URL guards, and secret resolution without starting the Kamelet consumer.
     */
    void validateForTest(
        ExtensionContext context, Map<String, tools.jackson.databind.JsonNode> rawSettings, OutboundGuard guard, List<String> steps) {
      int[] secretsResolved = {0};
      resolveParameters(context.settings(), rawSettings, guard, secretsResolved);
      steps.add("Settings for " + definition.kind().type() + " are valid.");
      if (secretsResolved[0] > 0) {
        steps.add(
            "Resolved " + secretsResolved[0] + " bound secret" + (secretsResolved[0] == 1 ? "" : "s") + ".");
      }
      steps.add("Kamelet sources are not run for a connection test.");
    }

    @Override
    public Endpoint endpoint(ExtensionContext context) throws Exception {
      return buildEndpoint(context, Map.of(), OutboundGuard.allowingLoopback());
    }

    private Properties resolveParameters(
        Settings settings,
        Map<String, tools.jackson.databind.JsonNode> rawSettings,
        OutboundGuard guard,
        int @Nullable [] secretCounter) {
      Properties props = new Properties();
      for (SourceKind.Field field : definition.kind().fields()) {
        String fieldName = field.name();
        String kameletProp = definition.fieldToProperty().getOrDefault(fieldName, fieldName);
        boolean given = rawSettings.containsKey(fieldName) && !rawSettings.get(fieldName).isNull();
        switch (field.type()) {
          case SECRET -> {
            Optional<Secret> resolved = settings.secret(fieldName);
            if (resolved.isPresent()) {
              props.setProperty(kameletProp, resolved.get().reveal());
              if (secretCounter != null) {
                secretCounter[0]++;
              }
            }
          }
          case BOOLEAN -> {
            if (given || field.defaultValue() != null) {
              props.setProperty(kameletProp, Boolean.toString(settings.flag(fieldName)));
            }
          }
          case INTEGER -> settings.integer(fieldName).ifPresent(v -> props.setProperty(kameletProp, Long.toString(v)));
          case DURATION -> settings.duration(fieldName).ifPresent(v -> props.setProperty(kameletProp, v.toString()));
          case URL ->
              settings
                  .url(fieldName)
                  .ifPresent(
                      uri -> {
                        checkAddress(fieldName, uri.toString(), guard);
                        props.setProperty(kameletProp, uri.toString());
                      });
          case LIST -> {
            List<String> items = settings.list(fieldName);
            if (!items.isEmpty()) {
              for (String item : items) {
                checkIfAddress(fieldName, item, guard);
              }
              props.setProperty(kameletProp, String.join(",", items));
            }
          }
          case TEXT, MULTILINE, CHOICE ->
              settings
                  .text(fieldName)
                  .ifPresent(
                      text -> {
                        checkIfAddress(fieldName, text, guard);
                        props.setProperty(kameletProp, text);
                      });
        }
      }
      return props;
    }

    private static void checkIfAddress(String fieldName, String value, OutboundGuard guard) {
      String trimmed = value.strip();
      if (trimmed.isEmpty()) {
        return;
      }
      if (trimmed.startsWith("jdbc:")) {
        try {
          guard.checkJdbc(trimmed);
        } catch (UnsupportedIngestionException e) {
          throw new InvalidSettingsException(fieldName + ": " + e.getMessage());
        }
        return;
      }
      if (!trimmed.contains("://")) {
        return;
      }
      checkAddress(fieldName, trimmed, guard);
    }

    private static void checkAddress(String fieldName, String rawUrl, OutboundGuard guard) {
      URI uri;
      try {
        uri = URI.create(rawUrl);
      } catch (IllegalArgumentException e) {
        return;
      }
      String host = uri.getHost();
      if (uri.getScheme() == null || host == null || host.isBlank()) {
        return;
      }
      try {
        guard.check(host, "setting '" + fieldName + "'");
      } catch (UnsupportedIngestionException e) {
        throw new InvalidSettingsException(fieldName + ": " + e.getMessage());
      }
    }
  }

  /**
   * Class loader delegating first to the runtime parent and then to each Kamelet bundle jar so
   * Camel can discover components and data formats packaged inside bundle jars.
   */
  private static final class CompositeClassLoader extends ClassLoader {

    private final List<ClassLoader> delegates;

    CompositeClassLoader(ClassLoader parent, List<ClassLoader> delegates) {
      super(parent);
      this.delegates = List.copyOf(delegates);
    }

    @Override
    protected Class<?> findClass(String name) throws ClassNotFoundException {
      for (ClassLoader delegate : delegates) {
        try {
          return delegate.loadClass(name);
        } catch (ClassNotFoundException ignored) {
          // Try next bundle jar.
        }
      }
      throw new ClassNotFoundException(name);
    }

    @Override
    protected @Nullable URL findResource(String name) {
      for (ClassLoader delegate : delegates) {
        URL resource = delegate.getResource(name);
        if (resource != null) {
          return resource;
        }
      }
      return null;
    }

    @Override
    protected Enumeration<URL> findResources(String name) throws IOException {
      Set<URL> seen = new LinkedHashSet<>();
      for (ClassLoader delegate : delegates) {
        Enumeration<URL> urls = delegate.getResources(name);
        while (urls.hasMoreElements()) {
          seen.add(urls.nextElement());
        }
      }
      return Collections.enumeration(seen);
    }
  }
}
