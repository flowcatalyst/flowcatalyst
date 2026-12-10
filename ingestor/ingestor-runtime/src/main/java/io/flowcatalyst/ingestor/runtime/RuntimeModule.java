package io.flowcatalyst.ingestor.runtime;

import io.flowcatalyst.framework.auth.PlatformTokens;
import io.flowcatalyst.framework.config.Config;
import io.flowcatalyst.framework.config.Setting;
import io.flowcatalyst.framework.core.App;
import io.flowcatalyst.framework.core.Boot;
import io.flowcatalyst.framework.core.Declarer;
import io.flowcatalyst.framework.core.LoopOptions;
import io.flowcatalyst.framework.flowcatalyst.FlowCatalyst;
import io.flowcatalyst.framework.flowcatalyst.PlatformClient;
import io.flowcatalyst.framework.http.Routes;
import io.flowcatalyst.framework.http.ratelimit.RateLimiter;
import io.flowcatalyst.framework.httpclient.Auth;
import io.flowcatalyst.framework.httpclient.HttpClients;
import io.flowcatalyst.framework.httpclient.ServiceClient;
import io.flowcatalyst.framework.httpclient.ServiceOptions;
import io.flowcatalyst.framework.httpclient.module.ServiceClients;
import io.flowcatalyst.function.FunctionApi;
import io.flowcatalyst.ingestor.contract.Ingestion;
import io.flowcatalyst.ingestor.extension.ExtensionApi;
import io.flowcatalyst.ingestor.functions.FunctionHost;
import io.flowcatalyst.ingestor.functions.context.DbPools;
import io.flowcatalyst.ingestor.functions.context.LogBudget;
import io.flowcatalyst.ingestor.functions.control.HttpControlPlane;
import io.flowcatalyst.ingestor.functions.trace.FunctionTraceOptions;
import java.net.InetAddress;
import java.net.URI;
import java.net.UnknownHostException;
import java.nio.file.Path;
import java.time.Clock;
import java.time.Duration;
import java.util.List;
import java.util.Optional;
import java.util.concurrent.Executors;
import java.util.concurrent.ScheduledExecutorService;
import java.util.concurrent.TimeUnit;
import java.util.function.BiConsumer;
import java.util.function.Consumer;
import java.util.regex.Pattern;
import org.apache.camel.CamelContext;
import org.apache.camel.ProducerTemplate;
import org.apache.camel.impl.DefaultCamelContext;
import org.jspecify.annotations.Nullable;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;

/**
 * The Camel context, the routes built from ingestions, and the loop that keeps them current. Declare
 * and build {@link ServiceClients} and {@link FlowCatalyst} before it: every call to the platform's
 * runtime API is made as that module's service account, which holds the platform's
 * {@code platform:ingestion-runtime} role.
 */
public final class RuntimeModule {

  /** The module id. */
  public static final String ID = "ingest-runtime";

  /** Names this runtime in its polls and reports. */
  public static final Setting<String> RUNTIME_ID =
      Setting.string("ingest.runtime-id")
          .withDefault(defaultRuntimeId())
          .describedAs("Names this runtime to the platform; two running runtimes must never share one. [A-Za-z0-9._:-], at most 100 characters.");

  /** Where the platform tells to reach this runtime. */
  public static final Setting<URI> ADVERTISED_URL =
      Setting.uri("ingest.advertised-url")
          .describedAs("Where this runtime can be reached; shown by the platform for information, never called.");

  /** How often the runtime polls and reports. */
  public static final Setting<Duration> POLL_INTERVAL =
      Setting.duration("ingest.poll-interval")
          .withDefault(Duration.ofMinutes(1))
          .describedAs("How often the runtime reads the live ingestions and sends its report.");

  /** Where SQS and S3 are, when not AWS itself: a local stand-in, or an S3-compatible store. */
  public static final Setting<URI> AWS_ENDPOINT =
      Setting.uri("ingest.aws.endpoint").describedAs("Overrides the AWS endpoint for SQS and S3 sources; leave unset for AWS.");

  /** A directory of extension jars. */
  public static final Setting<String> EXTENSIONS_DIR =
      Setting.string("ingest.extensions-dir")
          .describedAs("A directory of extension jars, loaded at start in addition to the extensions on the class path; unset for none.");

  /** The pinned manifest of extension jars in S3. */
  public static final Setting<String> EXTENSIONS_MANIFEST =
      Setting.string("ingest.extensions-manifest")
          .describedAs("s3://<bucket>/<key> of a manifest pinning the extension jars to load from the same bucket; exclusive with jars in the extensions directory. Unset for none.");

  /** Whether camel-route ingestions are run. */
  public static final Setting<Boolean> CAMEL_ROUTES_ENABLED =
      Setting.bool("ingest.camel-routes-enabled")
          .withDefault(false)
          .describedAs("Whether the runtime reports the camel-route kind and runs its ingestions. A route runs with this runtime's network, identity and environment.");

  /** Optional platform permission required to author Kamelet source ingestions. */
  public static final Setting<String> KAMELETS_REQUIRED_PERMISSION =
      Setting.string("ingest.kamelets-required-permission")
          .describedAs("Optional platform permission required to create or change Kamelet source ingestions (unset: same as Java extensions).");

  /** Whether this process hosts JVM functions. */
  public static final Setting<Boolean> FUNCTIONS_ENABLED =
      Setting.bool("ingest.functions-enabled")
          .withDefault(true)
          .describedAs(
              "Whether this process hosts JVM functions: it fetches the platform's desired state for its pool, loads the jvm versions in it and serves /fn/. The runtime's service account must also hold platform:function-runner.");

  /** The function pool this process serves. */
  public static final Setting<String> FUNCTIONS_POOL =
      Setting.string("ingest.functions-pool")
          .withDefault("default")
          .describedAs("The function pool this process serves (the pool of its desired-state request); the pool of the Go function runner by default.");

  /** The most database pools the function host keeps open. */
  public static final Setting<Integer> FUNCTIONS_DB_MAX_POOLS =
      Setting.integer("ingest.functions-db-max-pools")
          .withDefault(DbPools.Limits.DEFAULTS.maxPools())
          .describedAs(
              "The most database connection pools the function host keeps open: one per distinct DSN, shared by every function bound to it. A new DSN past the cap closes the pool used longest ago.");

  /** The connections in each of those pools. */
  public static final Setting<Integer> FUNCTIONS_DB_MAX_CONNS =
      Setting.integer("ingest.functions-db-max-conns")
          .withDefault(DbPools.Limits.DEFAULTS.maxConnsPerPool())
          .describedAs("The most connections each function database pool opens.");

  /** How long an unused pool is kept. */
  public static final Setting<Duration> FUNCTIONS_DB_IDLE_TTL =
      Setting.duration("ingest.functions-db-idle-ttl")
          .withDefault(DbPools.Limits.DEFAULTS.idleTtl())
          .describedAs("How long a function database pool nobody has used is kept before it is closed; the next call opens it again.");

  /** The most lines a second one function may write to the log. */
  public static final Setting<Integer> FUNCTIONS_LOG_RATE =
      Setting.integer("ingest.functions-log-rate")
          .withDefault(LogBudget.Limits.DEFAULTS.rate())
          .describedAs(
              "The most log lines a second one function may write; lines over the budget are dropped and counted, and the host reports the count once a minute.");

  /** The most lines one function may write at once. */
  public static final Setting<Integer> FUNCTIONS_LOG_BURST =
      Setting.integer("ingest.functions-log-burst")
          .withDefault(LogBudget.Limits.DEFAULTS.burst())
          .describedAs("The most log lines one function may write in a burst, before the rate applies.");

  /** Whether this process runs ingestions. */
  public static final Setting<Boolean> INGESTION_ENABLED =
      Setting.bool("ingest.ingestion-enabled")
          .withDefault(true)
          .describedAs(
              "Whether this process runs ingestions. Off, it never polls the platform for ingestions, so it takes no ingestion leases, runs no routes and serves no /ingest/ endpoint: a functions-only process.");

  /** How long a revealed secret is kept. */
  public static final Setting<Duration> SECRETS_CACHE_TTL =
      Setting.duration("ingest.secrets-cache-ttl")
          .withDefault(Duration.ofMinutes(1))
          .describedAs(
              "How long a secret revealed by the platform is kept, and how often each running route's secrets are read again (a route whose secret changed is rebuilt); each reveal is audited on the platform.");

  /** How many trace records wait to be shipped. */
  public static final Setting<Integer> TRACE_QUEUE =
      Setting.integer("ingest.trace-queue")
          .withDefault(TraceShipper.DEFAULT_QUEUE)
          .describedAs(
              "How many trace records (and at most 16 MiB of them) wait to be shipped to the platform while an operator has tracing on for an ingestion; when full the oldest are dropped. Tracing is off unless the platform switches it on.");

  /**
   * The system property that makes Camel's own threads (its consumers, timers and scheduled polls)
   * virtual. Every source is I/O bound. Camel reads it once, when its thread code first loads, which
   * is after this module declares.
   */
  static final String CAMEL_VIRTUAL_THREADS = "camel.threads.virtual.enabled";

  /** The name of the runtime's client for the platform's function control plane. */
  static final String FUNCTIONS_CLIENT = "platform-functions";

  /** The background loop that polls the platform; its health check is {@code background:ingest-poll}. */
  public static final String LOOP = "ingest-poll";

  private static final Pattern RUNTIME_NAME = Pattern.compile("[A-Za-z0-9._:-]{1,100}");

  /**
   * The longest stopping every route may take when the runtime stops, when the framework's bound on
   * the module's shutdown ({@code app.shutdown.drain}) leaves that much after the goodbye's reserve.
   */
  static final Duration STOP_WITHIN = Duration.ofSeconds(12);

  /** The longest the last trace records are given to be shipped when the runtime stops. */
  static final Duration TRACE_FLUSH = Duration.ofSeconds(2);

  /**
   * The longest the stop waits for the reconciler, which a round stuck starting a route may hold,
   * before it stops what the routes take without it ({@link Reconciler#shutdown}).
   */
  static final Duration SHUTDOWN_LOCK_WAIT = Duration.ofSeconds(3);

  /** The longest the shutdown waits for the function host to close before it goes on to the routes; the host goes on closing. */
  static final Duration FUNCTIONS_CLOSE_WAIT = Duration.ofSeconds(2);

  /**
   * Kept, at the end of the framework's bound on this module's shutdown, for the goodbye: its call
   * (at most {@link RuntimeLoop#GOODBYE_WITHIN}, at least this less {@link RuntimeLoop#GOODBYE_GRACE})
   * and the grace for it to give up.
   */
  static final Duration GOODBYE_RESERVE = Duration.ofMillis(3_500);

  /** Kept before the end of the framework's bound, which interrupts the shutdown and moves on. */
  static final Duration SHUTDOWN_MARGIN = Duration.ofMillis(500);

  private static final Logger LOG = LoggerFactory.getLogger(RuntimeModule.class);

  /**
   * Services built by {@link #build}.
   *
   * @param camel the Camel context, or {@code null} when {@code ingest.ingestion-enabled} is false
   * @param extensions the loaded extensions, or {@code null} when {@code ingest.ingestion-enabled} is false
   */
  public record Built(@Nullable CamelContext camel, @Nullable Extensions extensions) {}

  private RuntimeModule() {}

  /** {@code runtime-<hostname>}, with anything the platform would refuse in a runtime id made {@code -}. */
  private static String defaultRuntimeId() {
    String host;
    try {
      host = InetAddress.getLocalHost().getHostName();
    } catch (UnknownHostException e) {
      host = "unknown";
    }
    String id = "runtime-" + host.replaceAll("[^A-Za-z0-9._:-]", "-");
    return id.length() > 100 ? id.substring(0, 100) : id;
  }

  /**
   * Declares all {@code ingest.*} settings on {@code app}.
   *
   * @param app the application being declared
   */
  public static void declare(App app) {
    // Unless the JVM was started with it set either way.
    if (System.getProperty(CAMEL_VIRTUAL_THREADS) == null) {
      System.setProperty(CAMEL_VIRTUAL_THREADS, "true");
    }
    Declarer d = app.module(ID);
    d.declare(RUNTIME_ID);
    d.declare(POLL_INTERVAL);
    d.declare(AWS_ENDPOINT);
    d.declare(ADVERTISED_URL);
    d.declare(EXTENSIONS_DIR);
    d.declare(EXTENSIONS_MANIFEST);
    d.declare(CAMEL_ROUTES_ENABLED);
    d.declare(KAMELETS_REQUIRED_PERMISSION);
    d.declare(FUNCTIONS_ENABLED);
    d.declare(FUNCTIONS_POOL);
    d.declare(FUNCTIONS_DB_MAX_POOLS);
    d.declare(FUNCTIONS_DB_MAX_CONNS);
    d.declare(FUNCTIONS_DB_IDLE_TTL);
    d.declare(FUNCTIONS_LOG_RATE);
    d.declare(FUNCTIONS_LOG_BURST);
    d.declare(INGESTION_ENABLED);
    d.declare(SECRETS_CACHE_TTL);
    d.declare(TRACE_QUEUE);
  }

  /**
   * Builds and starts the runtime's ingestion and function roles, mounting their HTTP routes and
   * registering graceful shutdown hooks on {@code boot}.
   *
   * @param boot the boot context
   * @param clients the HTTP service client registry
   * @param platform the platform service-account client
   * @param routes the HTTP server's routes
   * @return the built runtime handles
   */
  public static Built build(
      Boot boot, ServiceClients clients, PlatformClient platform, Routes routes) {
    LOG.info(
        "ingestor runtime {} serves ingestor API {} (function API major {}, extension API major {})",
        RuntimeVersions.runtime(),
        RuntimeVersions.api(),
        FunctionApi.MAJOR,
        ExtensionApi.MAJOR);

    Config config = boot.config();
    String runtimeId = config.get(RUNTIME_ID);
    if (!RUNTIME_NAME.matcher(runtimeId).matches()) {
      throw new IllegalStateException(
          "ingest.runtime-id must match " + RUNTIME_NAME.pattern() + ", was '" + runtimeId + "'");
    }

    IngestionRole ingestion = null;
    if (config.get(INGESTION_ENABLED)) {
      ingestion = buildIngestion(boot, clients, platform, routes, runtimeId);
    } else {
      LOG.info("ingestion is off (ingest.ingestion-enabled): this process takes no ingestion leases");
    }

    FunctionHost functions = null;
    if (config.get(FUNCTIONS_ENABLED)) {
      functions = buildFunctions(boot, clients, platform, routes, runtimeId);
    }

    final IngestionRole activeIngestion = ingestion;
    final FunctionHost activeFunctions = functions;
    // Registered after CamelContext and functionsHttp onClose hooks so reverse-order shutdown
    // drains routes, sends goodbye and flushes traces before those resources close.
    boot.onShutdown(
        ID,
        () -> {
          if (activeIngestion != null) {
            stop(
                new Parts(
                    activeFunctions == null ? null : activeFunctions::close,
                    activeIngestion.watchdog()::shutdownNow,
                    activeIngestion.loop()::close,
                    activeIngestion.reconciler(),
                    activeIngestion.loop()::goodbye,
                    activeIngestion.traces()::close),
                boot.shutdownDrain());
            activeIngestion.producer().stop();
          } else if (activeFunctions != null) {
            activeFunctions.close();
          }
        });

    return new Built(
        activeIngestion == null ? null : activeIngestion.camel(),
        activeIngestion == null ? null : activeIngestion.extensions());
  }

  private record IngestionRole(
      CamelContext camel,
      Extensions extensions,
      ProducerTemplate producer,
      Reconciler reconciler,
      RuntimeLoop loop,
      TraceShipper traces,
      ScheduledExecutorService watchdog) {}

  /**
   * The verifier of platform tokens posted to HTTP ingestions. A platform on plain {@code http} (a
   * local {@code fcdev}) is accepted only while {@code APP_ENV} is {@code local} or {@code test};
   * anywhere else an {@code http} base URL fails start-up.
   */
  private static PlatformTokens platformTokens(Boot boot) {
    Config config = boot.config();
    return PlatformTokens.forEnvironment(
        config.environment(),
        config.get(FlowCatalyst.BASE_URL),
        config.get(FlowCatalyst.TIMEOUT),
        boot.clock());
  }

  /** The function role: the control plane as the runtime's service account, the listener, the reconcile loop. */
  private static FunctionHost buildFunctions(
      Boot boot,
      ServiceClients clients,
      PlatformClient platform,
      Routes routes,
      String runtimeId) {
    Config config = boot.config();
    ServiceClient control =
        clients.register(
            ServiceOptions.builder(FUNCTIONS_CLIENT, config.get(FlowCatalyst.BASE_URL))
                .requestTimeout(config.get(FlowCatalyst.TIMEOUT))
                .maxResponseBytes(HttpControlPlane.MAX_ARTIFACT_BYTES + 1)
                .auth(Auth.bearer(platform::accessToken, platform::clearToken))
                .build());
    HttpClients functionsHttp =
        boot.onClose(
            ID + "-functions-http",
            HttpClients.create(
                new HttpClients.Settings(
                    config.get(ServiceClients.EVENT_LOOPS),
                    config.get(ServiceClients.MAX_CONNECTIONS_PER_HOST),
                    boot.monotonicClock()::nanos,
                    boot.clock())));
    return FunctionHost.start(
        config.get(FUNCTIONS_POOL),
        runtimeId,
        RuntimeVersions.runtime(),
        new HttpControlPlane(control),
        functionsHttp,
        platformTokens(boot),
        routes.forModule(ID),
        Clock.systemUTC(),
        new DbPools.Limits(
            config.get(FUNCTIONS_DB_MAX_POOLS),
            config.get(FUNCTIONS_DB_MAX_CONNS),
            config.get(FUNCTIONS_DB_IDLE_TTL)),
        new LogBudget.Limits(config.get(FUNCTIONS_LOG_RATE), config.get(FUNCTIONS_LOG_BURST)),
        FunctionTraceOptions.fromEnvironment(System::getenv),
        boot.metrics());
  }

  private static IngestionRole buildIngestion(
      Boot boot,
      ServiceClients clients,
      PlatformClient platform,
      Routes routes,
      String runtimeId) {
    Config config = boot.config();

    // Loaded now, so that an extension that cannot be carried stops the runtime from starting.
    Path directory = config.find(EXTENSIONS_DIR).map(Path::of).orElse(null);
    Optional<String> manifest = config.find(EXTENSIONS_MANIFEST);
    String kameletPermission = config.find(KAMELETS_REQUIRED_PERMISSION).map(String::strip).filter(s -> !s.isEmpty()).orElse(null);
    Extensions extensions =
        manifest.isEmpty()
            ? Extensions.load(directory, config.get(CAMEL_ROUTES_ENABLED), kameletPermission)
            : Extensions.load(
                directory,
                manifest.get(),
                new S3ExtensionObjects(config.find(AWS_ENDPOINT).orElse(null)),
                config.get(CAMEL_ROUTES_ENABLED),
                kameletPermission);

    // As the runtime's service account: its token carries platform:ingestion:runtime:operate.
    ServiceClient platformClient =
        clients.register(
            ServiceOptions.builder(Capture.PLATFORM_CLIENT, config.get(FlowCatalyst.BASE_URL))
                .requestTimeout(config.get(FlowCatalyst.TIMEOUT))
                .auth(Auth.bearer(platform::accessToken, platform::clearToken))
                .build());
    PlatformApi platformApi =
        new PlatformApi(
            platformClient,
            runtimeId,
            config.find(ADVERTISED_URL).map(URI::toString).orElse(null),
            extensions.kinds(),
            platform::clearToken);

    OutboundGuard outboundGuard = OutboundGuard.forEnvironment(config.environment());
    // One breaker for every ingestion's jobs (docs/ingestor-failure-pacing.md, R2).
    JobSink sink = new HoldingJobSink(platformApi);
    Secrets secrets = new Secrets(platformApi, System::getenv, config.get(SECRETS_CACHE_TTL), System::nanoTime);
    RateLimiter limiter = HttpIngest.limiter(boot.monotonicClock());
    SourceEndpoints endpoints =
        new CamelSourceEndpoints(
            secrets,
            platformApi,
            config.find(AWS_ENDPOINT).orElse(null),
            clients,
            extensions,
            outboundGuard);
    TraceShipper traceShipper = new TraceShipper(platformApi, config.get(TRACE_QUEUE));
    traceShipper.start();
    TraceWindows traces = new TraceWindows(boot.clock(), traceShipper, secrets::valuesOf, secrets::conceal);
    ExchangeCounters counters = new ExchangeCounters(boot.clock());
    SourceHealth health = new SourceHealth();

    DefaultCamelContext camel = new DefaultCamelContext();
    Kamelets.configureBeforeStart(camel, extensions);
    // A route stopped is given this long to finish its exchange in flight, then cut off; a
    // stop of the whole runtime stops them all at once (RuntimeModule.stop).
    camel.getShutdownStrategy().setTimeout(Reconciler.ROUTE_STOP.toSeconds());
    boot.onClose(ID + "-camel", camel);
    camel.start();
    Kamelets.verifyAndLoadTemplates(camel, extensions);
    ProducerTemplate template = camel.createProducerTemplate();

    Reconciler reconciler =
        new Reconciler(
            camel,
            ingestion -> new IngestionRoute(ingestion, endpoints, sink, counters, health, traces, Pacing.system(), platformApi),
            health,
            secrets::forget);
    TestRunner testRunner =
        new TestRunner(secrets, clients, extensions, camel, System::nanoTime, outboundGuard);
    RuntimeLoop loop =
        new RuntimeLoop(
            runtimeId,
            config.get(POLL_INTERVAL),
            platformApi,
            reconciler,
            counters,
            testRunner,
            boot.clock(),
            boot.monotonicClock(),
            config.get(FlowCatalyst.TIMEOUT),
            secrets,
            config.get(SECRETS_CACHE_TTL),
            traces);

    PlatformTokens tokens = platformTokens(boot);
    HttpIngest http =
        new HttpIngest(reconciler, secrets, limiter, template, tokens, boot.monotonicClock());
    Routes own = routes.forModule(ID);
    own.post(HttpIngest.PATTERN, http::handle);
    own.post(HttpIngest.PATTERN_WITH_APPLICATION, http::handleWithApplication);

    LOG.info("runtime {} is instance {} (sent with every poll)", runtimeId, platformApi.instanceId());
    // Also fails while the platform refuses the polls because another live process holds this runtime's id.
    boot.health().add("platform", loop::requireRecentPoll);
    // Begins once every module has started, and is stopped before any module's shutdown.
    boot.background().loop(LOOP, LoopOptions.every(config.get(POLL_INTERVAL)), tick -> loop.tick());
    // Apart from the loop, so a round stuck on the platform cannot keep a lapsed lease's routes running.
    ScheduledExecutorService dog =
        Executors.newSingleThreadScheduledExecutor(Thread.ofPlatform().daemon().name("ingest-lease-watchdog").factory());
    dog.scheduleWithFixedDelay(loop::watch, 1, 1, TimeUnit.SECONDS);

    return new IngestionRole(camel, extensions, template, reconciler, loop, traceShipper, dog);
  }

  /**
   * What a shutdown stops, in the order it stops them.
   *
   * @param functions closes the function host; null when this process hosts none
   * @param watchdog stops the lease watchdog
   * @param loop stops the round's work still running (its connection tests)
   * @param routes the routes
   * @param goodbye gives back the leases of the routes that stopped cleanly and says goodbye, within a bound
   * @param traces ships the last trace records, within a bound
   */
  record Parts(
      @Nullable Runnable functions,
      Runnable watchdog,
      Runnable loop,
      Reconciler routes,
      BiConsumer<List<Ingestion>, Duration> goodbye,
      Consumer<Duration> traces) {}

  /**
   * Stops in order: the function host (waited for at most {@link #FUNCTIONS_CLOSE_WAIT}), the
   * watchdog, the loop's work, the routes, then the goodbye with the routes that stopped cleanly,
   * then the last trace records; all within {@code bound}, the framework's bound on this module's
   * shutdown, after which it interrupts the shutdown and moves on. The routes get at most {@link
   * #STOP_WITHIN}, and never so long that the goodbye, kept {@link #GOODBYE_RESERVE} at the end, would
   * be cut off; the reconciler is waited for at most {@link #SHUTDOWN_LOCK_WAIT} of that ({@link
   * Reconciler#shutdown}). With the image's bound of 20 s, the routes get their 12 s, the goodbye
   * its 5 s and the traces their 2 s; with fcdev's 10 s, the routes get 6 s, the goodbye at least 2.5 s and
   * the traces what is left.
   *
   * @param parts what is stopped
   * @param bound the longest the whole shutdown may take
   */
  static void stop(Parts parts, Duration bound) {
    long end = System.nanoTime() + bound.minus(SHUTDOWN_MARGIN).toNanos();
    Runnable functions = parts.functions();
    if (functions != null) {
      Thread closing = Thread.ofVirtual().name("function-host-close").start(functions);
      try {
        if (!closing.join(min(FUNCTIONS_CLOSE_WAIT, left(end)))) {
          LOG.warn("the function host has not closed within {}; stopping the routes while it goes on closing", FUNCTIONS_CLOSE_WAIT);
        }
      } catch (InterruptedException e) {
        Thread.currentThread().interrupt();
      }
    }
    parts.watchdog().run();
    parts.loop().run();
    Duration routes = min(STOP_WITHIN, left(end).minus(GOODBYE_RESERVE));
    Reconciler.Stopped stopped = parts.routes().shutdown(routes, min(SHUTDOWN_LOCK_WAIT, routes));
    if (stopped.count() > 0) {
      LOG.info("stopped {} ingestion route(s), {} of them cleanly", stopped.count(), stopped.clean().size());
    }
    parts.goodbye().accept(stopped.clean(), min(RuntimeLoop.GOODBYE_WITHIN, left(end).minus(RuntimeLoop.GOODBYE_GRACE)));
    // After the routes: what their last exchanges recorded is shipped, within what is left.
    parts.traces().accept(min(TRACE_FLUSH, left(end)));
  }

  /** The time until {@code end}, never negative. */
  private static Duration left(long end) {
    return Duration.ofNanos(Math.max(0, end - System.nanoTime()));
  }

  /** The shorter of the two, never negative. */
  private static Duration min(Duration a, Duration b) {
    Duration shorter = a.compareTo(b) < 0 ? a : b;
    return shorter.isNegative() ? Duration.ZERO : shorter;
  }
}
