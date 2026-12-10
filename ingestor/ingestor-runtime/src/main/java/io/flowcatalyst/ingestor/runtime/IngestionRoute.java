package io.flowcatalyst.ingestor.runtime;

import io.flowcatalyst.ingestor.contract.CamelRoutes;
import io.flowcatalyst.ingestor.contract.Ingestion;
import io.flowcatalyst.ingestor.contract.JobRecord;
import io.flowcatalyst.ingestor.contract.JobResult;
import io.flowcatalyst.ingestor.contract.JobsAnswer;
import io.flowcatalyst.ingestor.contract.RuntimeReport.Failure;
import io.flowcatalyst.ingestor.contract.SignatureVerification;
import io.flowcatalyst.ingestor.contract.Source;
import io.flowcatalyst.ingestor.contract.Split;
import io.flowcatalyst.ingestor.contract.Text;
import io.flowcatalyst.ingestor.contract.Target;
import io.flowcatalyst.ingestor.contract.VerifySignatureAnswer;
import io.flowcatalyst.ingestor.extension.FailureLog;
import io.flowcatalyst.ingestor.extension.PayloadIdentity;
import io.flowcatalyst.ingestor.extension.PollTrace;
import io.flowcatalyst.ingestor.extension.PolledSource;
import java.io.ByteArrayOutputStream;
import java.io.File;
import java.io.IOException;
import java.io.InputStream;
import java.io.UncheckedIOException;
import java.nio.charset.CharacterCodingException;
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.time.Duration;
import java.time.Instant;
import java.time.InstantSource;
import java.util.ArrayList;
import java.util.Base64;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.ThreadLocalRandom;
import org.apache.camel.CamelContext;
import org.apache.camel.Endpoint;
import org.apache.camel.Exchange;
import org.apache.camel.Expression;
import org.apache.camel.Route;
import org.apache.camel.builder.RouteBuilder;
import org.apache.camel.component.aws2.s3.AWS2S3Constants;
import org.apache.camel.component.aws2.s3.AWS2S3Endpoint;
import org.apache.camel.component.aws2.sqs.Sqs2Constants;
import org.apache.camel.component.aws2.sqs.Sqs2Endpoint;
import org.apache.camel.component.file.FileConstants;
import org.apache.camel.component.file.GenericFile;
import org.apache.camel.component.file.GenericFileEndpoint;
import org.apache.camel.component.file.GenericFileOperationFailedException;
import org.apache.camel.component.file.remote.RemoteFileOperations;
import org.apache.camel.component.file.remote.SftpEndpoint;
import org.apache.camel.component.kamelet.KameletEndpoint;
import org.apache.camel.model.TryDefinition;
import org.apache.camel.support.DefaultExchange;
import org.apache.camel.support.PluginHelper;
import org.apache.camel.support.ResourceHelper;
import org.apache.camel.support.ScheduledPollEndpoint;
import org.apache.camel.support.SynchronizationAdapter;
import org.jspecify.annotations.Nullable;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import software.amazon.awssdk.core.exception.SdkClientException;
import software.amazon.awssdk.services.s3.S3Client;
import software.amazon.awssdk.services.s3.model.GetObjectRequest;
import software.amazon.awssdk.services.s3.model.NoSuchKeyException;
import software.amazon.awssdk.services.s3.model.S3Exception;
import software.amazon.awssdk.services.sqs.model.MessageSystemAttributeName;

/**
 * The route for one ingestion: consume from its source, split the payload into records, and create
 * one dispatch job per record, a batch of records at a time through the platform's runtime API,
 * which builds each job from the ingestion's own target. The route id is the ingestion id.
 *
 * <p>Jobs are created on the thread that consumed the payload, so a batch the platform does not
 * take fails the exchange and the source keeps the payload (the file is not moved, the message is
 * not acknowledged). A payload that cannot be read is rejected instead: the exchange ends, and the
 * source lets go of it. So is one whose jobs the platform refuses for good (a client error it would
 * repeat): kept, it would be offered and refused forever, and nothing behind it would move.
 *
 * <p>Each record carries an idempotency key made from where its payload came from ({@link
 * PayloadIdentity}) and its position in the payload, when the source can say where; the jobs of a
 * payload share a message group made the same way, so a payload read again lands in the same group
 * and makes no new jobs.
 */
final class IngestionRoute extends RouteBuilder {

  private static final Logger LOG = LoggerFactory.getLogger(IngestionRoute.class);

  /** Exchange property: the payload's jobs not yet sent; set when the route begins the exchange. */
  static final String PENDING = "ingest.pending";

  /** Exchange property: why the payload was rejected. Absent when it was not. */
  static final String REJECTED = "ingestRejected";

  /** Exchange property: true when it was rejected because the platform refused its jobs for good. */
  static final String REFUSED = "ingestRefused";

  /** Exchange property: true when it was rejected because its cryptographic signature was missing or invalid. */
  static final String SIGNATURE_REJECTED = "ingestSignatureRejected";

  /** Exchange property: detached cryptographic signature bytes supplied by the source (e.g. HTTP headers). */
  static final String SIGNATURE = "ingestSignature";

  /** Exchange property: optional inbound filename supplied by the source (e.g. HTTP headers). */
  static final String FILENAME = "ingestFilename";

  /** Maximum inbound payload size buffered in memory for signature verification (24 MiB). */
  static final int MAX_SIGNED_PAYLOAD_BYTES = 24 * 1024 * 1024;

  /** Maximum detached signature envelope/sidecar size buffered in memory (512 KiB). */
  static final int MAX_SIGNATURE_BYTES = 512 * 1024;

  /** Exchange property: how many records the payload was split into, once it has been. */
  static final String RECORDS = "ingestRecords";

  /** Exchange property: the folder a file source moves the file into when the exchange ends. */
  static final String FOLDER = "ingestFolder";

  /** Exchange property: the {@code X-Message-Group} an HTTP caller gave; every record's group is the ingestion's id and this. */
  static final String MESSAGE_GROUP = "ingestMessageGroup";

  /** Exchange property: the {@code X-Correlation-Id} an HTTP caller gave; every record's correlation id. */
  static final String CORRELATION_ID = "ingestCorrelationId";

  /**
   * Exchange property: the {@code Content-Type} an HTTP caller sent. It is the record's own type when the
   * payload is not split (the payload is the record): a raw (dataOnly) delivery carries it, and an event
   * target wraps the record only when it is not JSON.
   */
  static final String CONTENT_TYPE = "ingestContentType";

  /** The longest content type the platform keeps for a record (its payloadContentType column). */
  private static final int MAX_CONTENT_TYPE = 100;

  /** Exchange property, set by the route for an HTTP ingestion: the ids the platform made, in record order ({@link Created}). */
  static final String CREATED = "ingestCreated";

  /**
   * What the platform made of an HTTP payload's records.
   *
   * @param events true when the ids are events' and not dispatch jobs'
   * @param ids the id of each record, in record order; null when the platform did not say
   */
  record Created(boolean events, @Nullable List<String> ids) {}

  /** Exchange property: where the payload came from, set by the source ({@link PayloadIdentity#PROPERTY}). */
  static final String IDENTITY = PayloadIdentity.PROPERTY;

  /** Exchange property: a database poll's rows' identities, one per row in the body's order. */
  static final String ROW_IDENTITIES = "ingestRowIdentities";

  /** A camel-route ingestion's own route: its id is the ingestion's with this after it. */
  static final String SOURCE_ROUTE = "-source";

  /** The route a camel-route ingestion's failing steps go to, to be reported. */
  static final String FAILURES_ROUTE = "-failures";

  /** How often a batch the platform did not take is sent before the exchange fails and the source keeps the payload. */
  static final int ATTEMPTS = 3;

  /** The wait before the second attempt; it triples before each one after. */
  static final Duration FIRST_BACKOFF = Duration.ofMillis(500);

  /** The JSON around the records of a jobs request, and the comma between two. */
  private static final int ENVELOPE = 64;

  /** The jobs of one inbound payload not yet sent. Used by one thread at a time. */
  private static final class Pending {
    final String messageGroup;
    /** What the records' correlation id is: the caller's, else the group. */
    final String correlationId;
    final @Nullable String identity;
    final @Nullable List<?> rowIdentities;
    final List<JobRecord> jobs = new ArrayList<>();
    /** The ids of the records sent, kept only for an HTTP source; null once the platform did not give one. */
    @Nullable List<String> ids;
    boolean events;
    /** The bytes of {@code jobs} as JSON, with a comma each. */
    long bytes;
    /** How many records have been read, sent or not. */
    int read;
    boolean rejected;
    /** The record last read, kept only when the ingestion keeps failed payloads. */
    @Nullable String lastRecord;
    /** Jobs created so far. */
    long sent;
    /** The capture this payload is traced in, or null. */
    @Nullable Capture capture;
    /** The first record read, kept only while traced, for a payload held as a stream. */
    @Nullable String firstRecord;

    Pending(String messageGroup, String correlationId, @Nullable String identity, @Nullable List<?> rowIdentities) {
      this.messageGroup = messageGroup;
      this.correlationId = correlationId;
      this.identity = identity;
      this.rowIdentities = rowIdentities;
    }
  }

  private final Ingestion ingestion;
  private final SourceEndpoints endpoints;
  private final JobSink sink;
  private final ExchangeCounters counters;
  private final SourceHealth health;
  private final TraceWindows traces;
  private final PollPacer pacer;
  private final FailureLog failures;
  private final InstantSource clock;
  private final @Nullable SignatureVerifier signatureVerifier;
  /** The endpoint the route consumes from, once configured. */
  private @Nullable Endpoint consumed;
  /** The poll strategy of a source Camel polls, once configured: where a failed commit is reported. */
  private @Nullable ReportingPollStrategy polls;
  /** When an SQS message received again and again was last reported to the platform. */
  private volatile Instant receivesReported = Instant.MIN;

  IngestionRoute(
      Ingestion ingestion, SourceEndpoints endpoints, JobSink sink, ExchangeCounters counters) {
    this(ingestion, endpoints, sink, counters, new SourceHealth());
  }

  IngestionRoute(
      Ingestion ingestion,
      SourceEndpoints endpoints,
      JobSink sink,
      ExchangeCounters counters,
      @Nullable SignatureVerifier signatureVerifier) {
    this(ingestion, endpoints, sink, counters, new SourceHealth(), TraceWindows.disabled(), Pacing.system(), signatureVerifier);
  }

  IngestionRoute(
      Ingestion ingestion, SourceEndpoints endpoints, JobSink sink, ExchangeCounters counters, SourceHealth health) {
    this(ingestion, endpoints, sink, counters, health, TraceWindows.disabled());
  }

  IngestionRoute(
      Ingestion ingestion, SourceEndpoints endpoints, JobSink sink, ExchangeCounters counters, SourceHealth health, TraceWindows traces) {
    this(ingestion, endpoints, sink, counters, health, traces, Pacing.system());
  }

  IngestionRoute(
      Ingestion ingestion,
      SourceEndpoints endpoints,
      JobSink sink,
      ExchangeCounters counters,
      SourceHealth health,
      TraceWindows traces,
      Pacing pacing) {
    this(ingestion, endpoints, sink, counters, health, traces, pacing, SignatureVerifier.unconfigured());
  }

  IngestionRoute(
      Ingestion ingestion,
      SourceEndpoints endpoints,
      JobSink sink,
      ExchangeCounters counters,
      SourceHealth health,
      TraceWindows traces,
      Pacing pacing,
      @Nullable SignatureVerifier signatureVerifier) {
    this.pacer = pacing.pacer();
    this.failures = pacing.failures();
    this.clock = pacing.clock();
    this.traces = traces;
    this.ingestion = ingestion;
    this.endpoints = endpoints;
    this.sink = sink;
    this.counters = counters;
    this.health = health;
    this.signatureVerifier = signatureVerifier;
  }

  /** Where a polled source's failures go: the counts and the ingestion's health, a secret taken out. */
  private PolledSource.Reporter reporter() {
    return new PolledSource.Reporter() {
      @Override
      public void failed(Failure.Kind kind, String message) {
        String clean = ExchangeCounters.clean(message);
        counters.failure(ingestion, kind, clean, null, null);
        health.failing(ingestion, clean);
        // Inside a captured poll (a part of it failed) the failure is part of the trace.
        if (Capture.CURRENT.isBound()) {
          Capture.CURRENT.get().error(clean, kind.name());
        }
      }

      @Override
      public void recovered() {
        health.recovered(ingestion);
      }

      @Override
      public PollTrace pollStarting() {
        return traces.pollStarting(ingestion, counters);
      }
    };
  }

  @Override
  public void configure() {
    // Camel's own error handler logs every exchange it gives up on, with a stack trace. A failed
    // exchange is counted, reported and logged once through the failure log (failedExchange), so the
    // handler's copy is turned off: it would be a second line, with a stack, per failed payload (F12).
    errorHandler(defaultErrorHandler().logExhausted(false).logStackTrace(false).logHandled(false).logRetryAttempted(false).logRetryStackTrace(false));
    Endpoint source = endpoints.endpoint(getContext(), ingestion);
    consumed = source;
    boolean route = CamelRoutes.yaml(ingestion.source()) != null;
    ReportingPollStrategy polls = new ReportingPollStrategy(ingestion, counters, health, endpoints.guard(ingestion), pacer, failures);
    this.polls = polls;
    switch (source) {
      case ScheduledPollEndpoint polled -> {
        polled.setPollStrategy(polls);
        // Camel logs a failed poll again, with its stack trace, through the consumer's exception
        // handler; the strategy reports it once. A file consumer's commit (the move) has its own.
        polled.setExceptionHandler(polls);
        if (polled instanceof GenericFileEndpoint<?> files) {
          files.setOnCompletionExceptionHandler(polls);
        }
      }
      case DatabasePollEndpoint table -> {
        table.pollStrategy(polls);
        table.setExceptionHandler(polls);
      }
      case ApiPollEndpoint api -> {
        api.reportTo(counters, health);
        api.traceTo(traces);
        api.pacedBy(pacer, failures);
      }
      case PolledSource polled -> polled.reportTo(reporter());
      default -> {}
    }
    if (route) {
      from(failures(source)).routeId(ingestion.id() + FAILURES_ROUTE).process(this::sourceFailed);
    }
    TryDefinition work = from(source).routeId(ingestion.id()).process(this::begin).doTry();
    if (ingestion.signatureVerification() != null) {
      work.process(this::verifySignature);
    }
    if (ingestion.source() instanceof Source.DatabasePoll) {
      // The body is already the list of rows.
      each(work, body());
    } else {
      split(work);
    }
    work.process(this::finish)
        .doCatch(Exception.class)
        .onWhen(IngestionRoute::payloadIsAtFault)
        .process(this::reject)
        .end();
  }

  /**
   * Adds this ingestion's routes; for a camel-route ingestion, then its own route from the YAML,
   * which hands each payload to them.
   */
  @Override
  public void addRoutesToCamelContext(CamelContext context) throws Exception {
    super.addRoutesToCamelContext(context);
    Endpoint source = consumed;
    String route = CamelRoutes.yaml(ingestion.source());
    if (route != null && source != null) {
      String tail = source.getEndpointUri();
      String yaml = CamelRoutes.prepare(route, ingestion.id() + SOURCE_ROUTE, tail, failures(tail));
      PluginHelper.getRoutesLoader(context).loadRoutes(ResourceHelper.fromString("ingestion-" + ingestion.id() + ".yaml", yaml));
    }
    if (source instanceof KameletEndpoint && polls != null) {
      Route sourceRoute = context.getRoute(Kamelets.routeId(ingestion.id()));
      if (sourceRoute != null && sourceRoute.getEndpoint() instanceof ScheduledPollEndpoint polled) {
        polled.setPollStrategy(polls);
        polled.setExceptionHandler(polls);
      }
    }
  }

  /** Where a camel-route ingestion's failing steps are sent: beside its tail, as unguessable. */
  private static String failures(Endpoint tail) {
    return failures(tail.getEndpointUri());
  }

  private static String failures(String tail) {
    // Camel writes it direct://ingest-tail-..., so the name is replaced, not the scheme.
    return tail.replace("ingest-tail-", "ingest-failures-");
  }

  /** A step of a camel-route ingestion threw: reported as the source's failure, and the exchange fails. */
  private void sourceFailed(Exchange exchange) throws Exception {
    Throwable cause = exchange.getProperty(Exchange.EXCEPTION_CAUGHT, Throwable.class);
    boolean dispatch = false;
    for (Throwable t = cause; t != null; t = t.getCause()) {
      dispatch |= t instanceof DispatchFailedException;
    }
    // Jobs the platform did not take were reported by the ingestion's route already.
    if (!dispatch) {
      String message = cause == null || cause.getMessage() == null ? "a step of the route failed" : cause.getMessage();
      failures.failed(ingestion.id() + ":poll", "ingestion " + ingestion.id() + ": a step of its route failed: " + ExchangeCounters.clean(message), cause);
      pacer.sourceFailed();
      counters.failure(ingestion, Failure.Kind.SOURCE, message, null, null);
      if (exchange.getProperty(PENDING) == null) {
        // It failed before the ingestion's route began, so nothing counted it.
        counters.exchangeFailed(ingestion);
      }
      health.failing(ingestion, message);
    }
    if (cause instanceof Exception e) {
      throw e;
    }
    throw new IllegalStateException("a step of the route failed", cause);
  }

  private void split(TryDefinition work) {
    switch (ingestion.split()) {
      case Split.None _ -> work.process(this::add);
      case Split.Csv csv -> each(work, body().tokenize("\n", 1, csv.header()));
      case Split.Xml xml -> each(work, body().tokenizeXML(xml.element(), null));
      case Split.Json json -> each(work, new JsonRecords(json.arrayPath()));
    }
  }

  /**
   * Verifies the inbound payload's cryptographic signature before any record is split or dispatched.
   * Fails closed: missing or invalid signatures throw {@link SignatureRejectedException} (payload
   * rejected); platform unavailability or transport errors throw {@link DispatchFailedException} or
   * transient I/O exceptions (exchange fails, source retains payload for retry).
   */
  private void verifySignature(Exchange exchange) throws Exception {
    SignatureVerification sv = ingestion.signatureVerification();
    if (sv == null) {
      return;
    }
    byte[] payloadBytes = readBoundedPayload(exchange);
    @Nullable String filename = resolveFilename(exchange);
    byte @Nullable [] sigBytes = null;
    if (!sv.attached()) {
      sigBytes = exchange.getProperty(SIGNATURE, byte[].class);
      if (sigBytes == null || sigBytes.length == 0) {
        sigBytes = loadDetachedSidecar(exchange, sv);
      }
      if (sigBytes == null || sigBytes.length == 0) {
        throw new SignatureRejectedException("signature is required");
      }
      if (sigBytes.length > MAX_SIGNATURE_BYTES) {
        throw new SignatureRejectedException("signature exceeds maximum allowed size of " + MAX_SIGNATURE_BYTES + " bytes");
      }
    }
    if (signatureVerifier == null) {
      throw new DispatchFailedException(new PlatformUnavailableException("signature verifier is not configured", 0, null, null));
    }
    VerifySignatureAnswer answer;
    try {
      answer = signatureVerifier.verify(ingestion, payloadBytes, sigBytes, filename);
    } catch (PlatformUnavailableException e) {
      throw new DispatchFailedException(e);
    }
    if (!answer.valid()) {
      throw new SignatureRejectedException("signature verification failed");
    }
    String extractedBase64 = answer.contentBase64();
    if (extractedBase64 != null && !extractedBase64.isEmpty()) {
      byte[] extracted;
      try {
        extracted = Base64.getDecoder().decode(extractedBase64);
      } catch (IllegalArgumentException e) {
        throw new DispatchFailedException(
            new PlatformUnavailableException("signature verifier returned malformed contentBase64", 0, null, e));
      }
      exchange.getMessage().setBody(extracted);
    } else {
      // Restore the buffered bytes in case reading the payload consumed a one-shot stream.
      exchange.getMessage().setBody(payloadBytes);
    }
  }

  private static byte[] readBoundedPayload(Exchange exchange) throws IOException, SignatureRejectedException {
    Object raw = exchange.getMessage().getBody();
    if (raw == null) {
      return new byte[0];
    }
    if (raw instanceof byte[] bytes) {
      if (bytes.length > MAX_SIGNED_PAYLOAD_BYTES) {
        throw new SignatureRejectedException("payload exceeds maximum verifiable size of " + MAX_SIGNED_PAYLOAD_BYTES + " bytes");
      }
      return bytes;
    }
    if (raw instanceof String text) {
      byte[] bytes = text.getBytes(StandardCharsets.UTF_8);
      if (bytes.length > MAX_SIGNED_PAYLOAD_BYTES) {
        throw new SignatureRejectedException("payload exceeds maximum verifiable size of " + MAX_SIGNED_PAYLOAD_BYTES + " bytes");
      }
      return bytes;
    }
    InputStream in = exchange.getMessage().getBody(InputStream.class);
    if (in != null) {
      return readBoundedStream(in, MAX_SIGNED_PAYLOAD_BYTES, "payload");
    }
    byte[] converted = exchange.getMessage().getBody(byte[].class);
    if (converted == null) {
      return new byte[0];
    }
    if (converted.length > MAX_SIGNED_PAYLOAD_BYTES) {
      throw new SignatureRejectedException("payload exceeds maximum verifiable size of " + MAX_SIGNED_PAYLOAD_BYTES + " bytes");
    }
    return converted;
  }

  private static byte[] readBoundedStream(InputStream in, int maxBytes, String what) throws IOException, SignatureRejectedException {
    try (InputStream stream = in) {
      ByteArrayOutputStream out = new ByteArrayOutputStream();
      byte[] buf = new byte[8192];
      int total = 0;
      int n;
      while ((n = stream.read(buf)) >= 0) {
        total += n;
        if (total > maxBytes) {
          throw new SignatureRejectedException(what + " exceeds maximum allowed size of " + maxBytes + " bytes");
        }
        out.write(buf, 0, n);
      }
      return out.toByteArray();
    }
  }

  private static @Nullable String resolveFilename(Exchange exchange) {
    String explicit = exchange.getProperty(FILENAME, String.class);
    if (explicit != null && !explicit.isBlank()) {
      return explicit.strip();
    }
    String fileNameOnly = exchange.getMessage().getHeader(FileConstants.FILE_NAME_ONLY, String.class);
    if (fileNameOnly != null && !fileNameOnly.isBlank()) {
      return fileNameOnly.strip();
    }
    String fileName = exchange.getMessage().getHeader(FileConstants.FILE_NAME, String.class);
    if (fileName != null && !fileName.isBlank()) {
      return basename(fileName);
    }
    String s3Key = exchange.getMessage().getHeader(AWS2S3Constants.KEY, String.class);
    if (s3Key != null && !s3Key.isBlank()) {
      return basename(s3Key);
    }
    return null;
  }

  private static String basename(String path) {
    String trimmed = path.strip();
    int slash = Math.max(trimmed.lastIndexOf('/'), trimmed.lastIndexOf('\\'));
    return slash >= 0 ? trimmed.substring(slash + 1) : trimmed;
  }

  /**
   * Loads a detached signature sidecar (<file><detachedSuffix>) from a local file, SFTP, or S3
   * source when no signature property was pre-populated on the exchange.
   */
  private byte @Nullable [] loadDetachedSidecar(Exchange exchange, SignatureVerification sv) throws Exception {
    String suffix = sv.detachedSuffix();
    if (suffix == null || suffix.isBlank()) {
      return null;
    }
    Object fileObj = exchange.getProperty(Exchange.FILE_EXCHANGE_FILE);
    if (fileObj == null) {
      fileObj = exchange.getMessage().getBody();
    }
    if (fileObj instanceof GenericFile<?> gf && gf.getFile() instanceof File localFile) {
      return readLocalSidecar(localFile.toPath(), suffix);
    }
    if (fileObj instanceof File localFile) {
      return readLocalSidecar(localFile.toPath(), suffix);
    }
    Endpoint from = exchange.getFromEndpoint();
    if (from instanceof SftpEndpoint sftpEndpoint) {
      return readSftpSidecar(sftpEndpoint, exchange, suffix);
    }
    if (from instanceof AWS2S3Endpoint s3Endpoint) {
      return readS3Sidecar(s3Endpoint, exchange, suffix);
    }
    return null;
  }

  private static byte[] readLocalSidecar(Path payloadPath, String suffix) throws IOException, SignatureRejectedException {
    Path fileName = payloadPath.getFileName();
    if (fileName == null) {
      throw new SignatureRejectedException("missing detached signature sidecar");
    }
    Path sidecar = payloadPath.resolveSibling(fileName.toString() + suffix);
    if (!Files.isRegularFile(sidecar)) {
      throw new SignatureRejectedException("missing detached signature sidecar: " + sidecar.getFileName());
    }
    long size = Files.size(sidecar);
    if (size > MAX_SIGNATURE_BYTES) {
      throw new SignatureRejectedException("detached signature sidecar exceeds maximum allowed size of " + MAX_SIGNATURE_BYTES + " bytes");
    }
    return Files.readAllBytes(sidecar);
  }

  private byte[] readSftpSidecar(SftpEndpoint sftpEndpoint, Exchange exchange, String suffix) throws Exception {
    String path = exchange.getMessage().getHeader(FileConstants.FILE_ABSOLUTE_PATH, String.class);
    if (path == null || path.isBlank()) {
      path = exchange.getMessage().getHeader(FileConstants.FILE_PATH, String.class);
    }
    if (path == null || path.isBlank()) {
      throw new SignatureRejectedException("missing detached signature sidecar");
    }
    String sidecarPath = path + suffix;
    RemoteFileOperations<?> ops = sftpEndpoint.createRemoteFileOperations();
    Exchange sidecarExchange = new DefaultExchange(getContext());
    boolean connected = false;
    try {
      connected = ops.connect(sftpEndpoint.getConfiguration(), sidecarExchange);
      if (!connected) {
        throw new IOException("could not connect to SFTP server to read signature sidecar");
      }
      if (!ops.existsFile(sidecarPath)) {
        throw new SignatureRejectedException("missing detached signature sidecar: " + basename(sidecarPath));
      }
      boolean retrieved = ops.retrieveFile(sidecarPath, sidecarExchange, -1);
      if (!retrieved) {
        throw new SignatureRejectedException("missing detached signature sidecar: " + basename(sidecarPath));
      }
      InputStream in = sidecarExchange.getIn().getBody(InputStream.class);
      if (in != null) {
        return readBoundedStream(in, MAX_SIGNATURE_BYTES, "detached signature sidecar");
      }
      byte[] bytes = sidecarExchange.getIn().getBody(byte[].class);
      if (bytes == null || bytes.length == 0) {
        throw new SignatureRejectedException("detached signature sidecar is empty: " + basename(sidecarPath));
      }
      if (bytes.length > MAX_SIGNATURE_BYTES) {
        throw new SignatureRejectedException("detached signature sidecar exceeds maximum allowed size of " + MAX_SIGNATURE_BYTES + " bytes");
      }
      return bytes;
    } finally {
      try {
        ops.releaseRetrievedFileResources(sidecarExchange);
      } catch (Exception ignored) {
        // Best-effort cleanup of retrieved stream resources.
      }
      if (connected) {
        try {
          ops.disconnect();
        } catch (Exception ignored) {
          // Best-effort SFTP disconnect.
        }
      }
    }
  }

  private static byte[] readS3Sidecar(AWS2S3Endpoint s3Endpoint, Exchange exchange, String suffix) throws IOException, SignatureRejectedException {
    String bucket = exchange.getMessage().getHeader(AWS2S3Constants.BUCKET_NAME, String.class);
    String key = exchange.getMessage().getHeader(AWS2S3Constants.KEY, String.class);
    if (bucket == null || bucket.isBlank() || key == null || key.isBlank()) {
      throw new SignatureRejectedException("missing detached signature sidecar");
    }
    String sidecarKey = key + suffix;
    S3Client client = s3Endpoint.getS3Client();
    if (client == null) {
      throw new IOException("S3 client is not available to read signature sidecar");
    }
    try (InputStream in = client.getObject(GetObjectRequest.builder().bucket(bucket).key(sidecarKey).build())) {
      return readBoundedStream(in, MAX_SIGNATURE_BYTES, "detached signature sidecar");
    } catch (NoSuchKeyException e) {
      throw new SignatureRejectedException("missing detached signature sidecar: " + basename(sidecarKey), e);
    } catch (S3Exception e) {
      if (e.statusCode() == 404) {
        throw new SignatureRejectedException("missing detached signature sidecar: " + basename(sidecarKey), e);
      }
      throw new IOException("failed to read detached signature sidecar from S3: " + e.getMessage(), e);
    }
  }

  /** Splits in order on the consuming thread; the first failing record fails the payload. */
  private void each(TryDefinition work, Expression records) {
    work.split(records).streaming().stopOnException().process(this::add).end();
  }

  /**
   * Whether a failure is the payload's and not the platform's or the connection's. A payload that
   * cannot be read will not read better next time, so it is rejected and the source lets go of it;
   * so is one whose jobs the platform refused for good. A batch the platform did not take, or a
   * connection that broke while the payload was read, fails the exchange, and the source keeps the
   * payload to try again.
   */
  private static boolean payloadIsAtFault(Exchange exchange) {
    // While the catch is being chosen the exception is still on the exchange; afterwards it is a property.
    Throwable thrown = exchange.getException();
    if (thrown == null) {
      thrown = exchange.getProperty(Exchange.EXCEPTION_CAUGHT, Throwable.class);
    }
    for (Throwable t = thrown; t != null; t = t.getCause()) {
      if (t instanceof SignatureRejectedException) {
        return true;
      }
      if (t instanceof PlatformRefusedException) {
        return true;
      }
      if (t instanceof DispatchFailedException
          || t instanceof PlatformUnavailableException
          || t instanceof InterruptedException
          || transientRead(t)) {
        return false;
      }
    }
    return true;
  }

  /**
   * A read that failed for the connection's sake, not the content's: an I/O error (a reset, a
   * timeout, a stream cut off), a remote file operation that failed, an AWS client error. A payload
   * in an encoding it does not declare is the content's.
   */
  static boolean transientRead(Throwable t) {
    if (t instanceof CharacterCodingException) {
      return false;
    }
    return t instanceof IOException
        || t instanceof UncheckedIOException
        || t instanceof GenericFileOperationFailedException
        || t instanceof SdkClientException;
  }

  /** Jobs already sent for earlier records of the payload stay sent; the rest are dropped. */
  private void reject(Exchange exchange) {
    Throwable cause = exchange.getProperty(Exchange.EXCEPTION_CAUGHT, Throwable.class);
    PlatformRefusedException refused = null;
    SignatureRejectedException signatureRejected = null;
    for (Throwable t = cause; t != null; t = t.getCause()) {
      if (refused == null && t instanceof PlatformRefusedException p) {
        refused = p;
      }
      if (signatureRejected == null && t instanceof SignatureRejectedException s) {
        signatureRejected = s;
      }
    }
    Throwable said = signatureRejected != null ? signatureRejected : refused != null ? refused : cause;
    String reason = said == null || said.getMessage() == null ? "the payload could not be read" : said.getMessage();
    Pending pending = pending(exchange);
    pending.rejected = true;
    pending.jobs.clear();
    pending.bytes = 0;
    exchange.setProperty(RECORDS, (long) pending.read);
    exchange.setProperty(REJECTED, reason);
    if (signatureRejected != null) {
      exchange.setProperty(SIGNATURE_REJECTED, true);
    }
    if (refused != null) {
      exchange.setProperty(REFUSED, true);
    }
    exchange.setProperty(FOLDER, ".rejected");
    LOG.warn("ingestion {} rejected a payload after {} record(s): {}", ingestion.id(), pending.read, reason);
    counters.failure(
        ingestion,
        Failure.Kind.REJECTED,
        reason,
        (long) pending.read,
        excerpt(exchange, pending),
        refused != null ? Failure.Category.REJECTED : Failure.Category.PAYLOAD);
  }

  /** The record read last, or else the payload when it is text; only asked for when payloads are kept. */
  private @Nullable String excerpt(Exchange exchange, Pending pending) {
    if (!ingestion.keepFailedPayloads()) {
      return null;
    }
    if (pending.lastRecord != null) {
      return pending.lastRecord;
    }
    Object body = exchange.getMessage().getBody();
    return switch (body) {
      case String text -> text;
      case byte[] bytes -> new String(bytes, 0, Math.min(bytes.length, ExchangeCounters.EXCERPT * 4), StandardCharsets.UTF_8);
      case null, default -> null;
    };
  }

  private void begin(Exchange exchange) {
    String identity = identity(exchange);
    List<?> rows = exchange.getProperty(ROW_IDENTITIES, List.class);
    String given = exchange.getProperty(MESSAGE_GROUP, String.class);
    String group = ingestion.id() + ":" + (given != null ? given : groupOf(exchange, identity, rows));
    String correlation = exchange.getProperty(CORRELATION_ID, String.class);
    Pending pending = new Pending(group, correlation != null ? correlation : group, identity, rows);
    if (ingestion.source() instanceof Source.Http) {
      pending.ids = new ArrayList<>();
    }
    Capture capture = captureFor();
    pending.capture = capture;
    Map<String, String> sourceHeaders = capture == null ? Map.of() : sourceHeaders(exchange);
    Object heldBody = capture == null ? null : exchange.getMessage().getBody();
    exchange.setProperty(PENDING, pending);
    exchange.setProperty(FOLDER, ".done");
    // An SQS message the route deletes itself, from the component's queue (a stand-in endpoint has nothing to delete).
    @Nullable Runnable delete =
        ingestion.source() instanceof Source.Sqs sqs && exchange.getFromEndpoint() instanceof Sqs2Endpoint ? received(exchange, sqs) : null;
    exchange
        .getExchangeExtension()
        .addOnCompletion(
            new SynchronizationAdapter() {
              @Override
              public void onComplete(Exchange done) {
                if (pending.rejected) {
                  counters.exchangeFailed(ingestion);
                } else {
                  counters.exchangeCompleted(ingestion);
                }
                traced(capture, pending, sourceHeaders, heldBody, done, pending.rejected ? "rejected" : "completed", done.getProperty(REJECTED, String.class));
                if (delete != null) {
                  delete.run();
                }
              }

              @Override
              public void onFailure(Exchange done) {
                counters.exchangeFailed(ingestion);
                // Camel wraps it; the platform's own reason is under the DispatchFailedException.
                Throwable cause = done.getException();
                boolean dispatch = false;
                for (Throwable t = cause; t != null; t = t.getCause()) {
                  if (t instanceof DispatchFailedException) {
                    dispatch = true;
                    if (t.getCause() != null) {
                      cause = t.getCause();
                    }
                    break;
                  }
                }
                failedExchange(cause, dispatch);
                counters.failure(
                    ingestion,
                    // Not taken by the platform, or a read cut off: either way the source keeps the payload.
                    dispatch ? Failure.Kind.NOT_DISPATCHED : Failure.Kind.SOURCE,
                    cause == null ? "the payload was not taken" : cause.getMessage(),
                    (long) pending.read,
                    excerpt(done, pending));
                traced(capture, pending, sourceHeaders, heldBody, done, "failed", cause == null ? "the payload was not taken" : cause.getMessage());
              }
            });
  }

  /**
   * An SQS message has been received: one received more than {@link
   * CamelSourceEndpoints#SQS_RECEIVES_WARN} times is reported, and what deletes it once its exchange
   * ends without failing is returned (taken now, while the exchange holds the message's headers).
   */
  private Runnable received(Exchange exchange, Source.Sqs sqs) {
    int receives = receiveCount(exchange);
    if (receives > CamelSourceEndpoints.SQS_RECEIVES_WARN) {
      receivedOften(sqs, receives);
    }
    String receipt = exchange.getMessage().getHeader(Sqs2Constants.RECEIPT_HANDLE, String.class);
    Endpoint from = exchange.getFromEndpoint();
    return () -> {
      try {
        deleteMessage(from, receipt);
      } catch (CommitFailedException e) {
        commitFailed(e);
      }
    };
  }

  /** How many times SQS says the message has been received, 0 when it does not say. */
  private static int receiveCount(Exchange exchange) {
    Object count = null;
    if (exchange.getMessage().getHeader(Sqs2Constants.ATTRIBUTES) instanceof Map<?, ?> attributes) {
      count = attributes.get(MessageSystemAttributeName.APPROXIMATE_RECEIVE_COUNT);
    }
    if (count == null) {
      count = exchange.getMessage().getHeader(MessageSystemAttributeName.APPROXIMATE_RECEIVE_COUNT.toString());
    }
    try {
      return count == null ? 0 : Integer.parseInt(count.toString().strip());
    } catch (NumberFormatException e) {
      return 0;
    }
  }

  /**
   * A message keeps coming back: its exchange keeps failing, or it is not deleted. Logged through the
   * failure log (a line a minute for the ingestion, not one a message) and reported to the platform
   * at most once a minute; the source is not failing for it, and it is not paced for it.
   */
  private void receivedOften(Source.Sqs sqs, int receives) {
    String message =
        "a message on the sqs queue " + sqs.queue() + " (" + sqs.region() + ") has been received " + receives + " times (more than "
            + CamelSourceEndpoints.SQS_RECEIVES_WARN + "): it keeps failing, or it is not being deleted; give the queue a dead-letter queue (maxReceiveCount)";
    failures.failed(ingestion.id() + ":receives", "ingestion " + ingestion.id() + ": " + message, null);
    Instant now = clock.instant();
    if (!now.isBefore(receivesReported.plus(RECEIVES_REPORTED_EVERY))) {
      receivesReported = now;
      counters.failure(ingestion, Failure.Kind.SOURCE, message, null, null);
    }
  }

  /** How often a message received again and again is reported to the platform, at most. */
  private static final Duration RECEIVES_REPORTED_EVERY = Duration.ofMinutes(1);

  /**
   * Deletes an SQS message whose exchange ended without failing: its jobs are made, or it was
   * rejected. The same point a file is moved or a row marked (R4).
   *
   * @throws CommitFailedException when it could not be deleted; it comes back after its visibility
   *     timeout and its identity keeps that from making new jobs
   */
  private static void deleteMessage(@Nullable Endpoint from, @Nullable String receipt) throws CommitFailedException {
    // The queue's address is set on the endpoint when it is built (CamelSourceEndpoints).
    String url = from instanceof Sqs2Endpoint queue ? queue.getConfiguration().getQueueUrl() : null;
    if (!(from instanceof Sqs2Endpoint queue) || url == null || receipt == null) {
      throw new CommitFailedException(DELETED, new IllegalStateException("the message carries no receipt handle, or the queue no address"));
    }
    try {
      queue.getClient().deleteMessage(request -> request.queueUrl(url).receiptHandle(receipt));
    } catch (RuntimeException e) {
      throw new CommitFailedException(DELETED, e);
    }
  }

  private static final String DELETED = "deleted from the queue";

  /** A payload read and sent could not be marked done: a failed commit, reported and paced as the poll strategy does. */
  private void commitFailed(CommitFailedException e) {
    ReportingPollStrategy strategy = polls;
    if (strategy != null) {
      strategy.commitFailed(e.getMessage(), e);
    } else {
      failures.failed(ingestion.id() + ":commit", "ingestion " + ingestion.id() + ": " + ExchangeCounters.clean(e.getMessage()), e);
      counters.failure(ingestion, Failure.Kind.SOURCE, e.getMessage(), null, null);
      health.failing(ingestion, String.valueOf(e.getMessage()));
      pacer.sourceFailed();
    }
  }

  /**
   * An exchange failed: the payload stays with its source. The poll counts as failed for pacing (R1),
   * and the failure is logged through the failure log (R3): a platform that did not take the jobs
   * without a stack trace (R2), anything else in full once. An HTTP source's caller is answered and
   * {@link HttpIngest} logs it.
   */
  private void failedExchange(@Nullable Throwable cause, boolean dispatch) {
    if (dispatch) {
      pacer.dispatchFailed();
    } else {
      pacer.sourceFailed();
    }
    if (ingestion.source() instanceof Source.Http) {
      return;
    }
    String why = cause == null || cause.getMessage() == null ? "the payload was not taken" : ExchangeCounters.clean(cause.getMessage());
    if (dispatch) {
      failures.failed(ingestion.id() + ":dispatch", "ingestion " + ingestion.id() + ": the platform did not take a payload's jobs; the source keeps it: " + why, null);
    } else {
      failures.failed(ingestion.id() + ":poll", "ingestion " + ingestion.id() + ": a payload failed and the source keeps it: " + why, cause);
    }
  }

  /**
   * The capture this payload is traced in: the poll's, when it is dispatched inside a captured poll;
   * none when it is dispatched inside a poll the sampler passed over (a capture is a whole poll or one
   * exchange); else a capture of its own if the sampler starts one.
   */
  private @Nullable Capture captureFor() {
    try {
      if (Capture.CURRENT.isBound()) {
        Capture polled = Capture.CURRENT.get();
        return polled.recording() ? polled : null;
      }
      return traces.begin(ingestion);
    } catch (RuntimeException e) {
      LOG.debug("ingestion {}: tracing an exchange failed to start", ingestion.id(), e);
      return null;
    }
  }

  /** Writes the exchange's record into its capture; tracing never changes the exchange's outcome. */
  private void traced(
      @Nullable Capture capture,
      Pending pending,
      Map<String, String> source,
      @Nullable Object heldBody,
      Exchange done,
      String outcome,
      @Nullable String error) {
    if (capture == null) {
      return;
    }
    try {
      byte[] body =
          switch (heldBody) {
            case String text -> text.getBytes(StandardCharsets.UTF_8);
            case byte[] bytes -> bytes;
            case null, default -> pending.firstRecord == null ? null : pending.firstRecord.getBytes(StandardCharsets.UTF_8);
          };
      long size = -1;
      if (heldBody instanceof String text) {
        size = text.getBytes(StandardCharsets.UTF_8).length;
      } else if (heldBody instanceof byte[] bytes) {
        size = bytes.length;
      } else if (source.get("fileLength") != null) {
        try {
          size = Long.parseLong(source.get("fileLength"));
        } catch (NumberFormatException e) {
          // Not a number: the size is not known.
        }
      }
      capture.exchange(source, done.getProperty(IDENTITY, String.class), body, size, pending.read, pending.sent, outcome, error);
    } catch (RuntimeException e) {
      LOG.debug("ingestion {}: an exchange could not be traced", ingestion.id(), e);
    }
  }

  /** What the source says about the payload: the file, the object, the message; no credentials. */
  private static Map<String, String> sourceHeaders(Exchange exchange) {
    Map<String, String> out = new LinkedHashMap<>();
    var message = exchange.getMessage();
    put(out, "fileName", message.getHeader(FileConstants.FILE_NAME));
    put(out, "filePath", message.getHeader(FileConstants.FILE_ABSOLUTE_PATH));
    put(out, "fileLength", message.getHeader(FileConstants.FILE_LENGTH));
    put(out, "fileLastModified", message.getHeader(FileConstants.FILE_LAST_MODIFIED));
    put(out, "bucket", message.getHeader(AWS2S3Constants.BUCKET_NAME));
    put(out, "object", message.getHeader(AWS2S3Constants.KEY));
    put(out, "etag", message.getHeader(AWS2S3Constants.E_TAG));
    put(out, "messageId", message.getHeader(Sqs2Constants.MESSAGE_ID));
    put(out, "contentType", message.getHeader(Exchange.CONTENT_TYPE));
    return out;
  }

  private static void put(Map<String, String> out, String name, @Nullable Object value) {
    if (value instanceof CharSequence || value instanceof Number) {
      out.put(name, Text.cut(value.toString(), 500));
    }
  }

  /**
   * Where the exchange's payload came from, as the source says it, or as its headers say for the
   * Camel components: the same each time the payload is read, or null when the source cannot say.
   */
  private @Nullable String identity(Exchange exchange) {
    String given = exchange.getProperty(IDENTITY, String.class);
    if (given != null && !given.isBlank()) {
      return given;
    }
    return switch (ingestion.source()) {
      case Source.Sftp sftp -> {
        String path = exchange.getMessage().getHeader(FileConstants.FILE_ABSOLUTE_PATH, String.class);
        Object modified = exchange.getMessage().getHeader(FileConstants.FILE_LAST_MODIFIED);
        Object length = exchange.getMessage().getHeader(FileConstants.FILE_LENGTH);
        yield path == null ? null : sftp.host() + ":" + path + "@" + modified + "|" + length;
      }
      case Source.S3 _ -> {
        String bucket = exchange.getMessage().getHeader(AWS2S3Constants.BUCKET_NAME, String.class);
        String key = exchange.getMessage().getHeader(AWS2S3Constants.KEY, String.class);
        String etag = exchange.getMessage().getHeader(AWS2S3Constants.E_TAG, String.class);
        yield key == null ? null : bucket + "/" + key + "@" + etag;
      }
      case Source.Sqs sqs -> {
        String id = exchange.getMessage().getHeader(Sqs2Constants.MESSAGE_ID, String.class);
        String queue = exchange.getFromEndpoint() instanceof Sqs2Endpoint endpoint ? endpoint.getConfiguration().getQueueUrl() : null;
        yield id == null ? null : (queue == null ? sqs.region() + "/" + sqs.queue() : queue) + "|" + id;
      }
      default -> evaluatePayloadIdentity(exchange);
    };
  }

  private @Nullable String evaluatePayloadIdentity(Exchange exchange) {
    String expr = endpoints.payloadIdentityExpression(ingestion);
    if (expr == null || expr.isBlank()) {
      return null;
    }
    try {
      String evaluated =
          exchange.getContext().resolveLanguage("simple").createExpression(expr).evaluate(exchange, String.class);
      if (evaluated == null || evaluated.isBlank()) {
        return null;
      }
      // Require at least one alphanumeric character so missing headers ("||" / "@|") never produce a colliding key.
      boolean meaningful = false;
      for (int i = 0; i < evaluated.length(); i++) {
        if (Character.isLetterOrDigit(evaluated.charAt(i))) {
          meaningful = true;
          break;
        }
      }
      if (!meaningful) {
        return null;
      }
      exchange.setProperty(IDENTITY, evaluated);
      return evaluated;
    } catch (RuntimeException e) {
      LOG.debug("ingestion {}: payload identity expression '{}' failed: {}", ingestion.id(), expr, e.getMessage());
      return null;
    }
  }

  /**
   * The message group of the payload's jobs: from where it came from, so it is the same each time
   * it is read; else from its content when it is held whole (an HTTP body, a message); else the
   * exchange's, as before.
   */
  private static String groupOf(Exchange exchange, @Nullable String identity, @Nullable List<?> rows) {
    if (identity != null) {
      return Identities.sha256(identity).substring(0, 32);
    }
    if (rows != null && !rows.isEmpty() && rows.getFirst() != null) {
      return Identities.sha256(String.valueOf(rows.getFirst())).substring(0, 32);
    }
    return switch (exchange.getMessage().getBody()) {
      case byte[] bytes -> "c" + Identities.sha256(bytes).substring(0, 31);
      case String text -> "c" + Identities.sha256(text).substring(0, 31);
      case null, default -> exchange.getExchangeId();
    };
  }

  /** The record's idempotency key, or null when the source cannot say where its payload came from. */
  private static @Nullable String externalId(Exchange exchange, Pending pending, int record) {
    List<?> rows = pending.rowIdentities;
    if (rows != null) {
      // A database poll: each row is a payload of one record.
      Integer index = exchange.getProperty(Exchange.SPLIT_INDEX, Integer.class);
      if (index == null || index < 0 || index >= rows.size() || rows.get(index) == null) {
        return null;
      }
      return Identities.externalId(String.valueOf(rows.get(index)), 0);
    }
    return pending.identity == null ? null : Identities.externalId(pending.identity, record);
  }

  private void add(Exchange exchange) throws Exception {
    String record = exchange.getMessage().getBody(String.class);
    if (record == null || record.isBlank()) {
      return;
    }
    Pending pending = pending(exchange);
    if (ingestion.keepFailedPayloads()) {
      pending.lastRecord = record;
    }
    if (pending.capture != null && pending.firstRecord == null) {
      pending.firstRecord = Text.cut(record, TraceRedactor.BODY_LIMIT);
    }
    Target target = ingestion.target();
    int position = pending.read;
    pending.read++;
    JobRecord job =
        new JobRecord(record.strip(), contentType(exchange), pending.messageGroup, externalId(exchange, pending, position), pending.correlationId, null);
    long size = Identities.encodedSize(job) + 1L;
    if (size + ENVELOPE > JobRecord.MAX_REQUEST_BYTES) {
      throw new IllegalArgumentException(
          "record " + pending.read + " is " + size + " bytes as JSON; the platform takes at most " + JobRecord.MAX_REQUEST_BYTES + " in one request");
    }
    // Within the size the platform takes, measured as it is sent; a record past the target goes on its own.
    if (!pending.jobs.isEmpty() && pending.bytes + size + ENVELOPE > JobRecord.TARGET_REQUEST_BYTES) {
      flush(pending);
    }
    pending.jobs.add(job);
    pending.bytes += size;
    if (pending.jobs.size() >= Math.clamp(target.batchSize(), 1, JobRecord.MAX_PER_REQUEST)) {
      flush(pending);
    }
  }

  /**
   * The type of a record: what the split makes of the payload, or, for a payload that is not split, the type
   * its HTTP caller sent (JSON when there is none, or it is longer than the platform keeps).
   */
  private String contentType(Exchange exchange) {
    return switch (ingestion.split()) {
      case Split.Csv _ -> "text/csv";
      case Split.Xml _ -> "application/xml";
      case Split.Json _ -> "application/json";
      case Split.None _ -> {
        String sent = exchange.getProperty(CONTENT_TYPE, String.class);
        yield sent == null || sent.isBlank() || sent.strip().length() > MAX_CONTENT_TYPE ? "application/json" : sent.strip();
      }
    };
  }

  private void finish(Exchange exchange) throws Exception {
    Pending pending = pending(exchange);
    flush(pending);
    exchange.setProperty(RECORDS, (long) pending.read);
    if (ingestion.source() instanceof Source.Http) {
      exchange.setProperty(CREATED, new Created(pending.events, pending.ids));
    }
    if (CamelRoutes.yaml(ingestion.source()) != null) {
      // A payload made it through the route's steps: it is no longer failing.
      health.recovered(ingestion);
    }
  }

  /**
   * Sends the batch. One the platform did not take is sent again after a pause, {@link #ATTEMPTS}
   * times in all (its records' keys make that safe where the source gives them); one it refused for
   * good is not sent again.
   */
  private void flush(Pending pending) throws Exception {
    if (pending.jobs.isEmpty()) {
      return;
    }
    List<JobRecord> batch = List.copyOf(pending.jobs);
    pending.jobs.clear();
    pending.bytes = 0;
    Duration wait = FIRST_BACKOFF;
    Exception lastFailure = null;
    for (int attempt = 1; ; attempt++) {
      try {
        // Held while the platform is not taking jobs: fails at once, without calling it (R2).
        sink.admit();
        JobsAnswer answer = sink.submit(ingestion, batch);
        sink.settled(null);
        recorded(pending, batch, answer);
        break;
      } catch (InterruptedException e) {
        throw e;
      } catch (PlatformHeldException e) {
        if (lastFailure instanceof PlatformUnavailableException) {
          // This batch was the probe (or the hold began meanwhile): its own failed attempt ends the probe.
          sink.settled(lastFailure);
        }
        throw new DispatchFailedException(e);
      } catch (RejectedException e) {
        sink.settled(e);
        throw new PlatformRefusedException(e);
      } catch (Exception e) {
        if (attempt >= ATTEMPTS) {
          sink.settled(e);
          throw new DispatchFailedException(e);
        }
        lastFailure = e;
        LOG.debug("ingestion {}: the platform did not take {} job(s), sending them again in {}: {}", ingestion.id(), batch.size(), wait, e.getMessage());
        // The pause for a single blip, with jitter added so ingestions that failed together do not retry together.
        Thread.sleep(wait.plusMillis(ThreadLocalRandom.current().nextLong(wait.toMillis() / 2 + 1)));
        wait = wait.multipliedBy(3);
      }
    }
    pending.sent += batch.size();
    counters.dispatched(ingestion, batch.size());
  }

  /** Keeps the ids of an HTTP payload's records, in order, to answer the caller with. */
  private static void recorded(Pending pending, List<JobRecord> batch, JobsAnswer answer) {
    List<String> kept = pending.ids;
    if (kept == null) {
      return;
    }
    pending.events |= answer.events();
    if (answer.results().size() != batch.size()) {
      pending.ids = null;
      return;
    }
    List<String> ids = new ArrayList<>(batch.size());
    for (JobResult result : answer.results()) {
      if (result.id() == null) {
        pending.ids = null;
        return;
      }
      ids.add(result.id());
    }
    kept.addAll(ids);
  }

  private static Pending pending(Exchange exchange) {
    Pending pending = exchange.getProperty(PENDING, Pending.class);
    if (pending == null) {
      throw new IllegalStateException("the exchange did not enter through the ingestion route");
    }
    return pending;
  }
}
