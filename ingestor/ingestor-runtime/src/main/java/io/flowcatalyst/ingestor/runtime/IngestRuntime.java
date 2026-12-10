package io.flowcatalyst.ingestor.runtime;

import io.flowcatalyst.framework.core.App;
import io.flowcatalyst.framework.core.AppOptions;
import io.flowcatalyst.framework.core.Boot;
import io.flowcatalyst.framework.core.Running;
import io.flowcatalyst.framework.flowcatalyst.FlowCatalyst;
import io.flowcatalyst.framework.http.Http;
import io.flowcatalyst.framework.http.HttpServer;
import io.flowcatalyst.framework.httpclient.module.ServiceClients;
import org.apache.camel.CamelContext;
import org.jspecify.annotations.Nullable;

/** The ingestor runtime application. */
public final class IngestRuntime {

  /** The application name. */
  public static final String NAME = "ingestor";

  /**
   * The running services of an ingestor instance.
   *
   * @param http the HTTP server
   * @param camel the Camel context, or {@code null} when {@code ingest.ingestion-enabled} is false
   * @param extensions the loaded extensions, or {@code null} when {@code ingest.ingestion-enabled} is false
   */
  public record Services(
      HttpServer http, @Nullable CamelContext camel, @Nullable Extensions extensions) {}

  private IngestRuntime() {}

  /**
   * Declares every module the runtime needs on {@code app}.
   *
   * @param app the application being declared
   */
  public static void declare(App app) {
    ServiceClients.declare(app);
    // The platform: its base URL and the runtime's service account, whose token every call to the runtime API carries.
    FlowCatalyst.declare(app);
    RuntimeModule.declare(app);
    // Last: the port opens only once every other module has started.
    Http.declare(app);
  }

  /**
   * Builds and wires the runtime's modules in linear boot order.
   *
   * @param boot the boot context
   * @return the built services
   */
  public static Services build(Boot boot) {
    ServiceClients clients = ServiceClients.builder(boot).build();
    FlowCatalyst.Service fc = FlowCatalyst.builder(boot).build();
    Http.Server http = Http.build(boot);
    RuntimeModule.Built runtime = RuntimeModule.build(boot, clients, fc.client(), http.routes());
    return new Services(http.server(), runtime.camel(), runtime.extensions());
  }

  /**
   * Declares and starts the runtime with the given options.
   *
   * @param options application options
   * @return the running application
   */
  public static Running<Services> start(AppOptions options) {
    App app = App.create(NAME, options);
    declare(app);
    return app.start(IngestRuntime::build);
  }

  /**
   * Starts the runtime and runs until the process is stopped.
   *
   * @param args passed to the framework
   */
  public static void main(String[] args) {
    // A resolved name is kept this long, so the address a source's host is checked at is the one
    // the client connects to (OutboundGuard). Set before any name is resolved; 30 s is also the JDK's default.
    if (java.security.Security.getProperty("networkaddress.cache.ttl") == null) {
      java.security.Security.setProperty("networkaddress.cache.ttl", "30");
    }
    // The framework's HTTP client (Vert.x) has a DNS resolver of its own, which would resolve an API
    // poll's host apart from that check; with this it resolves through the JVM, and its cache.
    if (System.getProperty("vertx.disableDnsResolver") == null) {
      System.setProperty("vertx.disableDnsResolver", "true");
    }
    // Under fcdev: stop when fcdev is gone, however it ended.
    ParentWatch.start();
    App app = App.create(NAME, AppOptions.builder().shutdownHook(true).build());
    declare(app);
    switch (app.launch(args, IngestRuntime::build)) {
      case App.LaunchResult.Ran<Services> ran -> System.exit(ran.exitCode());
      case App.LaunchResult.Started<Services> started -> {}
    }
  }
}
