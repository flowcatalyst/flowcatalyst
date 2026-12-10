package io.flowcatalyst.ingestor.runtime;

import io.flowcatalyst.framework.httpclient.module.ServiceClients;
import io.flowcatalyst.ingestor.contract.CamelRoutes;
import io.flowcatalyst.ingestor.contract.ExtensionKind;
import io.flowcatalyst.ingestor.contract.Ingestion;
import io.flowcatalyst.ingestor.contract.RuntimeKind;
import io.flowcatalyst.ingestor.contract.SecretRef;
import io.flowcatalyst.ingestor.contract.Source;
import io.flowcatalyst.ingestor.contract.SourceKind;
import io.flowcatalyst.ingestor.extension.ExtensionApi;
import io.flowcatalyst.ingestor.extension.ExtensionContext;
import io.flowcatalyst.ingestor.extension.IngestExtension;
import io.flowcatalyst.ingestor.extension.InvalidSettingsException;
import io.flowcatalyst.ingestor.extension.Settings;
import java.io.IOException;
import java.io.InputStream;
import java.net.JarURLConnection;
import java.net.MalformedURLException;
import java.net.URISyntaxException;
import java.net.URL;
import java.net.URLClassLoader;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.ArrayList;
import java.util.Collection;
import java.util.Comparator;
import java.util.Enumeration;
import java.util.LinkedHashMap;
import java.util.LinkedHashSet;
import java.util.List;
import java.util.Map;
import java.util.Optional;
import java.util.ServiceConfigurationError;
import java.util.ServiceLoader;
import java.util.Set;
import java.util.function.Function;
import java.util.jar.JarEntry;
import java.util.jar.JarFile;
import java.util.jar.Manifest;
import java.util.stream.Stream;
import org.apache.camel.CamelContext;
import org.apache.camel.Endpoint;
import org.jspecify.annotations.Nullable;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import tools.jackson.databind.JsonNode;

/**
 * The extensions this runtime carries: Java {@link IngestExtension}s and Apache Camel source
 * Kamelets ({@code .kamelet.yaml}, standalone or bundled in jars under {@code META-INF/kamelets/})
 * on the class path, in the extensions directory, or from an S3 manifest, plus the {@code
 * camel-route} kind when routes are enabled. The runtime reports their kinds to the platform with
 * every poll, builds a {@code custom} source's endpoint with the extension of its type, and runs
 * its "test connection".
 */
final class Extensions {

  private static final Logger LOG = LoggerFactory.getLogger(Extensions.class);

  /** Where the extensions that are not from a jar or file come from. */
  static final String CLASS_PATH = "the class path";

  /** File name suffix of standalone and bundled Kamelet definitions. */
  static final String KAMELET_SUFFIX = ".kamelet.yaml";

  /** Resource directory scanned inside bundle jars and on the class path for source Kamelets. */
  static final String KAMELET_RESOURCE_DIR = "META-INF/kamelets/";

  private final Map<String, Loaded> byType;
  private final Map<String, KameletDefinition> kamelets;
  private final boolean camelRoutes;

  private record Loaded(
      IngestExtension extension,
      ExtensionKind definition,
      String origin,
      @Nullable String requiredPermission) {
    SourceKind kind() {
      return definition.kind();
    }
  }

  /** An extension found, and where. */
  record Found(IngestExtension extension, String origin) {}

  private Extensions(Map<String, Loaded> byType, Map<String, KameletDefinition> kamelets, boolean camelRoutes) {
    this.byType = byType;
    this.kamelets = kamelets;
    this.camelRoutes = camelRoutes;
  }

  /** No extensions, and no camel routes. */
  static Extensions none() {
    return new Extensions(Map.of(), Map.of(), false);
  }

  /**
   * The extensions given, from the class path.
   *
   * @param extensions the extensions
   * @return them, checked
   * @throws IllegalStateException when a type is malformed, built in, or taken twice, or a kind's
   *     fields are malformed: the runtime does not start with a broken extension
   */
  static Extensions of(List<IngestExtension> extensions) {
    return of(extensions.stream().map(e -> new Found(e, CLASS_PATH)).toList(), false);
  }

  /**
   * The extensions given.
   *
   * @param found the extensions and where each came from
   * @param camelRoutes whether the {@code camel-route} kind is carried
   * @return them, checked
   * @throws IllegalStateException as {@link #of(List)}; the message names where the extension came from
   */
  static Extensions of(List<Found> found, boolean camelRoutes) {
    Map<String, Loaded> byType = new LinkedHashMap<>();
    Map<String, KameletDefinition> kamelets = new LinkedHashMap<>();
    for (Found each : found) {
      IngestExtension extension = each.extension();
      String from = each.origin() + ": " + extension.getClass().getName();
      ExtensionKind definition;
      SourceKind kind;
      try {
        definition = extension.kind();
        // SourceKind checks the type (its form, not a built-in kind's) and the settings' names.
        kind = definition.kind();
      } catch (IllegalArgumentException e) {
        throw new IllegalStateException(from + ": " + e.getMessage(), e);
      }
      String type = kind.type();
      if (type.equals(CamelRoutes.TYPE)) {
        throw new IllegalStateException(from + ": the type '" + type + "' is the runtime's own");
      }
      if (byType.containsKey(type)) {
        throw new IllegalStateException(
            from
                + ": the type '"
                + type
                + "' is taken by "
                + byType.get(type).origin()
                + ": "
                + byType.get(type).extension().getClass().getName());
      }
      Map<String, JsonNode> defaults = kind.withDefaults(Map.of());
      for (SourceKind.Field field : kind.fields()) {
        if (field.type() == SourceKind.Type.CHOICE && field.choiceList().isEmpty()) {
          throw new IllegalStateException(from + ": the choice '" + field.name() + "' has no choices");
        }
        JsonNode fallback = defaults.get(field.name());
        String problem = fallback == null ? null : field.problem(fallback);
        if (problem != null) {
          throw new IllegalStateException(from + ": the default of '" + field.name() + "' " + problem);
        }
      }
      @Nullable String requiredPermission = null;
      if (extension instanceof Kamelets.SourceExtension ke) {
        requiredPermission = ke.requiredPermission();
        kamelets.put(type, ke.definition());
      }
      byType.put(type, new Loaded(extension, definition, each.origin(), requiredPermission));
    }
    return new Extensions(Map.copyOf(byType), Map.copyOf(kamelets), camelRoutes);
  }

  /**
   * The extensions on the class path and in the directory.
   *
   * @param directory a directory of extension jars and/or {@code .kamelet.yaml} files, or null for none
   * @param camelRoutes whether the {@code camel-route} kind is carried
   * @return them, checked
   */
  static Extensions load(@Nullable Path directory, boolean camelRoutes) {
    return load(directory, camelRoutes, null);
  }

  /**
   * The extensions on the class path and in the directory, with an optional default permission for
   * Kamelet kinds.
   *
   * @param directory a directory of extension jars and/or {@code .kamelet.yaml} files, or null for none
   * @param camelRoutes whether the {@code camel-route} kind is carried
   * @param kameletPermission optional default platform permission required by Kamelet kinds
   * @return them, checked
   * @throws IllegalStateException when the directory cannot be read, a jar was built for another
   *     extension API or lists no extension/kamelet, a Kamelet is invalid, or {@link #of(List,
   *     boolean)} refuses one: the message names the jar or file
   */
  static Extensions load(@Nullable Path directory, boolean camelRoutes, @Nullable String kameletPermission) {
    return loadFiles(directory == null ? List.of() : extensionFiles(directory), camelRoutes, kameletPermission);
  }

  /**
   * The extensions on the class path and in the jars given, which come from a directory or from a
   * downloaded manifest: the checks are the same either way.
   *
   * @param jars the extension jars (and/or standalone {@code .kamelet.yaml} files)
   * @param camelRoutes whether the {@code camel-route} kind is carried
   * @return them, checked
   */
  static Extensions loadJars(List<Path> jars, boolean camelRoutes) {
    return loadFiles(jars, camelRoutes, null);
  }

  static Extensions loadFiles(List<Path> files, boolean camelRoutes, @Nullable String kameletPermission) {
    ClassLoader parent = Extensions.class.getClassLoader();
    List<Found> found = new ArrayList<>();
    ServiceLoader.load(IngestExtension.class, parent).forEach(e -> found.add(new Found(e, CLASS_PATH)));
    found.addAll(kameletsFromClassPath(parent, kameletPermission));
    for (Path file : files) {
      String name = file.getFileName().toString();
      if (name.endsWith(KAMELET_SUFFIX)) {
        found.add(fromKameletFile(file, name, kameletPermission));
      } else {
        found.addAll(fromJar(file, parent, kameletPermission));
      }
    }
    Extensions extensions = of(found, camelRoutes);
    if (!extensions.byType.isEmpty()) {
      LOG.info("extensions: {}", String.join(", ", extensions.byType.keySet()));
    }
    if (camelRoutes) {
      LOG.warn("camel routes are enabled: a camel-route ingestion runs with this runtime's network, identity and environment");
    }
    return extensions;
  }

  /**
   * The extensions on the class path and those a pinned manifest in S3 lists.
   *
   * @param directory the extensions directory; it must hold no jar or Kamelet file, because
   *     extensions come from the manifest or the directory, not both. Null, absent or empty is fine
   * @param manifest {@code s3://bucket/key} of the manifest
   * @param objects where the manifest and its files are read from
   * @param camelRoutes whether the {@code camel-route} kind is carried
   * @return them, checked; only the class path's when the manifest does not exist yet
   */
  static Extensions load(@Nullable Path directory, String manifest, ExtensionObjects objects, boolean camelRoutes) {
    return load(directory, manifest, objects, camelRoutes, null);
  }

  /**
   * The extensions on the class path and those a pinned manifest in S3 lists, with an optional
   * default permission for Kamelet kinds.
   */
  static Extensions load(
      @Nullable Path directory,
      String manifest,
      ExtensionObjects objects,
      boolean camelRoutes,
      @Nullable String kameletPermission) {
    if (directory != null && Files.isDirectory(directory) && !extensionFiles(directory).isEmpty()) {
      throw new IllegalStateException(
          "extensions come from the manifest "
              + manifest
              + " or from the directory "
              + directory
              + ", not both: the directory holds jars");
    }
    ExtensionManifest pinned = ExtensionManifest.fetch(manifest, objects);
    return loadFiles(pinned == null ? List.of() : pinned.download(objects), camelRoutes, kameletPermission);
  }

  private static List<Path> extensionFiles(Path directory) {
    if (!Files.isDirectory(directory)) {
      throw new IllegalStateException("the extensions directory " + directory + " is not a directory");
    }
    try (Stream<Path> files = Files.list(directory)) {
      return files
          .filter(
              file -> {
                String name = file.getFileName().toString();
                return name.endsWith(".jar") || name.endsWith(KAMELET_SUFFIX);
              })
          .sorted()
          .toList();
    } catch (IOException e) {
      throw new IllegalStateException("the extensions directory " + directory + " cannot be read: " + e.getMessage(), e);
    }
  }

  private static Found fromKameletFile(Path file, String name, @Nullable String kameletPermission) {
    String yaml;
    try {
      yaml = Files.readString(file, StandardCharsets.UTF_8);
    } catch (IOException e) {
      throw new IllegalStateException("kamelet " + name + " cannot be read: " + e.getMessage(), e);
    }
    KameletDefinition def = KameletDefinition.parse(yaml, name, null);
    return new Found(new Kamelets.SourceExtension(def, kameletPermission), name);
  }

  /**
   * Scans {@code META-INF/kamelets/*.kamelet.yaml} on the runtime's class path (both directory
   * resources and jars).
   */
  private static List<Found> kameletsFromClassPath(ClassLoader loader, @Nullable String kameletPermission) {
    List<Found> found = new ArrayList<>();
    Set<String> seenEntries = new LinkedHashSet<>();
    String dirPath = KAMELET_RESOURCE_DIR.substring(0, KAMELET_RESOURCE_DIR.length() - 1);
    Enumeration<URL> urls;
    try {
      urls = loader.getResources(dirPath);
    } catch (IOException e) {
      throw new IllegalStateException("cannot scan class path for " + KAMELET_RESOURCE_DIR + ": " + e.getMessage(), e);
    }
    while (urls.hasMoreElements()) {
      URL url = urls.nextElement();
      if ("file".equals(url.getProtocol())) {
        try {
          Path dir = Path.of(url.toURI());
          if (Files.isDirectory(dir)) {
            try (Stream<Path> files = Files.list(dir)) {
              for (Path file : files.filter(f -> f.getFileName().toString().endsWith(KAMELET_SUFFIX)).sorted().toList()) {
                String key = KAMELET_RESOURCE_DIR + file.getFileName();
                if (seenEntries.add(key)) {
                  String yaml = Files.readString(file, StandardCharsets.UTF_8);
                  KameletDefinition def = KameletDefinition.parse(yaml, CLASS_PATH + " (" + key + ")", null);
                  found.add(new Found(new Kamelets.SourceExtension(def, kameletPermission), CLASS_PATH));
                }
              }
            }
          }
        } catch (URISyntaxException | IOException e) {
          throw new IllegalStateException("cannot read Kamelets from " + url + ": " + e.getMessage(), e);
        }
      } else if ("jar".equals(url.getProtocol())) {
        try {
          JarURLConnection conn = (JarURLConnection) url.openConnection();
          try (JarFile jarFile = conn.getJarFile()) {
            for (JarEntry entry : kameletEntries(jarFile)) {
              if (seenEntries.add(entry.getName())) {
                String yaml = readJarEntry(jarFile, entry);
                KameletDefinition def = KameletDefinition.parse(yaml, CLASS_PATH + " (" + entry.getName() + ")", null);
                found.add(new Found(new Kamelets.SourceExtension(def, kameletPermission), CLASS_PATH));
              }
            }
          }
        } catch (IOException e) {
          throw new IllegalStateException("cannot read Kamelets from " + url + ": " + e.getMessage(), e);
        }
      }
    }
    return found;
  }

  /**
   * The extensions and/or Kamelets in one jar, loaded apart from every other jar's: the jar sees
   * the runtime's classes (the contract, the extension API, Camel) and its own, and not the other
   * jars'.
   */
  private static List<Found> fromJar(Path jar, ClassLoader parent, @Nullable String kameletPermission) {
    String name = jar.getFileName().toString();
    checkApi(jar, name);
    URLClassLoader loader;
    try {
      // Open for the life of the process: the extension's classes (and any bundled Camel components) load on demand.
      loader = new URLClassLoader(name, new URL[] {jar.toUri().toURL()}, parent);
    } catch (MalformedURLException e) {
      throw new IllegalStateException("extension " + name + " cannot be opened: " + e.getMessage(), e);
    }
    List<Found> found = new ArrayList<>();
    try {
      ServiceLoader.load(IngestExtension.class, loader).stream()
          // The parent's own providers are found too: they are the class path's, already loaded.
          .filter(provider -> provider.type().getClassLoader() == loader)
          .forEach(provider -> found.add(new Found(provider.get(), name)));
    } catch (ServiceConfigurationError e) {
      throw new IllegalStateException("extension " + name + " cannot be loaded: " + e.getMessage(), e);
    }
    try (JarFile jarFile = new JarFile(jar.toFile())) {
      for (JarEntry entry : kameletEntries(jarFile)) {
        String yaml = readJarEntry(jarFile, entry);
        KameletDefinition def = KameletDefinition.parse(yaml, name + "!" + entry.getName(), loader);
        found.add(new Found(new Kamelets.SourceExtension(def, kameletPermission), name));
      }
    } catch (IOException e) {
      throw new IllegalStateException("extension " + name + " cannot be read as a jar: " + e.getMessage(), e);
    }
    if (found.isEmpty()) {
      throw new IllegalStateException(
          "extension "
              + name
              + " lists no "
              + IngestExtension.class.getName()
              + " in META-INF/services and no Kamelets in "
              + KAMELET_RESOURCE_DIR);
    }
    return found;
  }

  private static List<JarEntry> kameletEntries(JarFile jarFile) {
    List<JarEntry> entries = new ArrayList<>();
    Enumeration<JarEntry> all = jarFile.entries();
    while (all.hasMoreElements()) {
      JarEntry entry = all.nextElement();
      if (!entry.isDirectory()
          && entry.getName().startsWith(KAMELET_RESOURCE_DIR)
          && entry.getName().endsWith(KAMELET_SUFFIX)) {
        entries.add(entry);
      }
    }
    entries.sort(Comparator.comparing(JarEntry::getName));
    return entries;
  }

  private static String readJarEntry(JarFile jarFile, JarEntry entry) throws IOException {
    try (InputStream in = jarFile.getInputStream(entry)) {
      return new String(in.readAllBytes(), StandardCharsets.UTF_8);
    }
  }

  /** Refuses a jar built for another major version of the extension API, or one that does not say. */
  private static void checkApi(Path jar, String name) {
    String declared;
    try (JarFile file = new JarFile(jar.toFile())) {
      Manifest manifest = file.getManifest();
      declared = manifest == null ? null : manifest.getMainAttributes().getValue(ExtensionApi.MANIFEST_ATTRIBUTE);
    } catch (IOException e) {
      throw new IllegalStateException("extension " + name + " cannot be read as a jar: " + e.getMessage(), e);
    }
    if (declared == null) {
      throw new IllegalStateException(
          "extension "
              + name
              + " does not declare the extension API it was built against: its manifest needs "
              + ExtensionApi.MANIFEST_ATTRIBUTE
              + ": "
              + ExtensionApi.MAJOR);
    }
    int major;
    try {
      major = Integer.parseInt(declared.strip().split("\\.", 2)[0]);
    } catch (NumberFormatException e) {
      throw new IllegalStateException(
          "extension " + name + " declares extension API '" + declared + "', which is not a version number");
    }
    if (major != ExtensionApi.MAJOR) {
      throw new IllegalStateException(
          "extension "
              + name
              + " was built for extension API "
              + declared
              + "; this runtime speaks "
              + ExtensionApi.MAJOR
              + ". Rebuild it against ingestor-extension "
              + ExtensionApi.MAJOR
              + ".x");
    }
  }

  /**
   * The kinds to report with every poll: the extensions' (including Kamelets), and camel-route when
   * enabled.
   *
   * @return the kinds, extensions in type order
   */
  List<RuntimeKind> kinds() {
    List<RuntimeKind> kinds = new ArrayList<>();
    byType.values().stream()
        .sorted(Comparator.comparing(l -> l.kind().type()))
        .forEach(loaded -> kinds.add(RuntimeKind.of(loaded.kind(), loaded.requiredPermission())));
    if (camelRoutes) {
      kinds.add(CamelRoutes.kind());
    }
    return List.copyOf(kinds);
  }

  /** Whether this runtime runs {@code camel-route} ingestions. */
  boolean camelRoutes() {
    return camelRoutes;
  }

  /** All loaded Kamelet source definitions. */
  Collection<KameletDefinition> kamelets() {
    return kamelets.values();
  }

  /** The Kamelet definition for {@code type}, or null when {@code type} is not a Kamelet kind. */
  @Nullable KameletDefinition kamelet(String type) {
    return kamelets.get(type);
  }

  /** Distinct bundle jar class loaders carrying Kamelets and their Camel components. */
  List<ClassLoader> kameletClassLoaders() {
    Set<ClassLoader> loaders = new LinkedHashSet<>();
    for (KameletDefinition def : kamelets.values()) {
      ClassLoader loader = def.classLoader();
      if (loader != null) {
        loaders.add(loader);
      }
    }
    return List.copyOf(loaders);
  }

  /**
   * The endpoint for a custom source, allowing loopback addresses (for tests).
   *
   * @throws UnsupportedIngestionException when no extension has the type, or the settings cannot be used
   */
  Endpoint endpoint(
      CamelContext camel, Ingestion ingestion, Source.Custom custom, Secrets secrets, StateStore state, @Nullable ServiceClients http) {
    return endpoint(camel, ingestion, custom, secrets, state, http, OutboundGuard.allowingLoopback());
  }

  /**
   * The endpoint for a custom source, enforcing {@code guard} on Kamelet URL/JDBC settings.
   *
   * @throws UnsupportedIngestionException when no extension has the type, or the settings cannot be used
   */
  Endpoint endpoint(
      CamelContext camel,
      Ingestion ingestion,
      Source.Custom custom,
      Secrets secrets,
      StateStore state,
      @Nullable ServiceClients http,
      OutboundGuard guard) {
    Loaded loaded = loaded(custom);
    Context context =
        context(
            camel,
            ingestion,
            custom,
            loaded,
            secrets,
            state,
            http,
            prefix -> ApiPollClient.name(prefix, ingestion.id(), "v" + ingestion.version()));
    try {
      if (loaded.extension() instanceof Kamelets.SourceExtension ke) {
        return ke.buildEndpoint(context, custom.settingMap(), guard);
      }
      return loaded.extension().endpoint(context);
    } catch (InvalidSettingsException e) {
      throw new UnsupportedIngestionException(String.valueOf(e.getMessage()));
    } catch (UnsupportedIngestionException e) {
      throw e;
    } catch (Exception e) {
      throw new IllegalStateException("the " + custom.type() + " extension could not make its endpoint: " + e.getMessage(), e);
    }
  }

  /**
   * Tries a custom source once (Test connection), adding to the steps as it goes.
   */
  IngestExtension.@Nullable Tested test(
      CamelContext camel, Ingestion ingestion, Source.Custom custom, Secrets secrets, @Nullable ServiceClients http, long test, List<String> steps)
      throws Exception {
    return test(camel, ingestion, custom, secrets, http, test, steps, OutboundGuard.allowingLoopback());
  }

  /**
   * Tries a custom source once (Test connection), enforcing {@code guard} on Kamelet settings.
   */
  IngestExtension.@Nullable Tested test(
      CamelContext camel,
      Ingestion ingestion,
      Source.Custom custom,
      Secrets secrets,
      @Nullable ServiceClients http,
      long test,
      List<String> steps,
      OutboundGuard guard)
      throws Exception {
    Loaded loaded = loaded(custom);
    // A test keeps no state: it never reads or moves the ingestion's.
    StateStore none =
        new StateStore() {
          @Override
          public Optional<String> get(String ingestionId, String key) {
            return Optional.empty();
          }

          @Override
          public void put(String ingestionId, String key, String value) {}
        };
    Context context = context(camel, ingestion, custom, loaded, secrets, none, http, prefix -> ApiPollClient.name(prefix, "test", test));
    try {
      if (loaded.extension() instanceof Kamelets.SourceExtension ke) {
        ke.validateForTest(context, custom.settingMap(), guard, steps);
        return null;
      }
      return loaded.extension().test(context, steps);
    } catch (InvalidSettingsException e) {
      throw new UnsupportedIngestionException(String.valueOf(e.getMessage()));
    }
  }

  private Loaded loaded(Source.Custom custom) {
    Loaded loaded = byType.get(custom.type());
    if (loaded == null) {
      throw new UnsupportedIngestionException("this runtime has no extension for the source type '" + custom.type() + "'");
    }
    return loaded;
  }

  private static Context context(
      CamelContext camel,
      Ingestion ingestion,
      Source.Custom custom,
      Loaded loaded,
      Secrets secrets,
      StateStore state,
      @Nullable ServiceClients http,
      Function<String, String> names) {
    Map<String, String> problems = loaded.definition().check(custom.settingMap(), ingestion.split());
    if (!problems.isEmpty()) {
      List<String> each = new ArrayList<>();
      problems.forEach((name, problem) -> each.add(name + " " + problem));
      throw new UnsupportedIngestionException("the settings of " + custom.type() + " cannot be used: " + String.join("; ", each));
    }
    Settings settings =
        new Settings(
            loaded.kind(),
            custom.settingMap(),
            name -> {
              try {
                return secrets.require(ingestion, new SecretRef(name));
              } catch (UnsupportedIngestionException e) {
                throw new InvalidSettingsException(String.valueOf(e.getMessage()));
              }
            });
    return new Context(camel, ingestion, settings, state, http, names, value -> secrets.conceal(ingestion.id(), value));
  }

  private record Context(
      CamelContext camel,
      Ingestion ingestion,
      Settings settings,
      StateStore store,
      @Nullable ServiceClients clients,
      Function<String, String> names,
      java.util.function.Consumer<String> concealer)
      implements ExtensionContext {

    @Override
    public void conceal(String value) {
      concealer.accept(value);
    }

    @Override
    public ServiceClients http() {
      ServiceClients engine = clients;
      if (engine == null) {
        throw new UnsupportedIngestionException("this runtime was built without an HTTP client");
      }
      return engine;
    }

    @Override
    public String clientName(String prefix) {
      return names.apply(prefix);
    }

    @Override
    public State state() {
      String id = ingestion.id();
      return new State() {
        @Override
        public Optional<String> get(String key) throws IOException, InterruptedException {
          return store.get(id, key);
        }

        @Override
        public void put(String key, String value) throws IOException, InterruptedException {
          store.put(id, key, value);
        }
      };
    }
  }
}
