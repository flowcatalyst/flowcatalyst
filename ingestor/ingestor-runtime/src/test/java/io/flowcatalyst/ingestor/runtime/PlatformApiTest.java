package io.flowcatalyst.ingestor.runtime;

import static org.assertj.core.api.Assertions.assertThat;
import static org.assertj.core.api.Assertions.assertThatThrownBy;

import com.sun.net.httpserver.HttpServer;
import io.flowcatalyst.framework.http.Json;
import io.flowcatalyst.framework.httpclient.Auth;
import io.flowcatalyst.framework.httpclient.HttpClients;
import io.flowcatalyst.framework.httpclient.RetryPolicy;
import io.flowcatalyst.framework.httpclient.ServiceOptions;
import io.flowcatalyst.ingestor.contract.CamelRoutes;
import io.flowcatalyst.ingestor.contract.Ingestion;
import io.flowcatalyst.ingestor.contract.JobRecord;
import io.flowcatalyst.ingestor.contract.PollAnswer;
import io.flowcatalyst.ingestor.contract.RuntimeReport;
import io.flowcatalyst.ingestor.contract.Source;
import io.flowcatalyst.ingestor.contract.Split;
import io.flowcatalyst.ingestor.contract.Target;
import io.flowcatalyst.ingestor.contract.TraceRecord;
import io.flowcatalyst.ingestor.contract.VerifySignatureAnswer;
import java.io.IOException;
import java.net.InetAddress;
import java.net.InetSocketAddress;
import java.net.URI;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.ArrayList;
import java.util.Base64;
import java.util.List;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;
import tools.jackson.databind.JsonNode;

/** The runtime API calls against a fake platform that records what it is sent and answers as the platform does. */
class PlatformApiTest {

  static final Duration T = Duration.ofSeconds(5);

  /** One request as the fake platform saw it. */
  record Seen(String method, String target, String authorization, String body) {}

  HttpServer platform;
  final List<Seen> seen = new ArrayList<>();
  final List<Integer> statuses = new ArrayList<>();
  String answer = "";
  String retryAfter;
  HttpClients clients;
  PlatformApi api;
  final Ingestion ingestion =
      SourceHarness.ingestion("ing_1", 1, new Source.Sqs("eu-west-1", "q", null), new Split.None(), SourceHarness.target(Target.Mode.IMMEDIATE, 10), false);

  @BeforeEach
  void start() throws IOException {
    platform = HttpServer.create(new InetSocketAddress(InetAddress.getLoopbackAddress(), 0), 0);
    platform.createContext("/", exchange -> {
      seen.add(
          new Seen(
              exchange.getRequestMethod(),
              exchange.getRequestURI().getRawPath() + (exchange.getRequestURI().getRawQuery() == null ? "" : "?" + exchange.getRequestURI().getRawQuery()),
              exchange.getRequestHeaders().getFirst("Authorization"),
              new String(exchange.getRequestBody().readAllBytes(), StandardCharsets.UTF_8)));
      int status = statuses.isEmpty() ? 200 : statuses.removeFirst();
      byte[] out = answer.getBytes(StandardCharsets.UTF_8);
      exchange.getResponseHeaders().add("Content-Type", "application/json");
      if (retryAfter != null) {
        exchange.getResponseHeaders().add("Retry-After", retryAfter);
      }
      exchange.sendResponseHeaders(status, out.length == 0 ? -1 : out.length);
      if (out.length > 0) {
        exchange.getResponseBody().write(out);
      }
      exchange.close();
    });
    platform.start();
    clients = HttpClients.create();
    api =
        new PlatformApi(
            clients.service(
                ServiceOptions.builder("platform", URI.create("http://127.0.0.1:" + platform.getAddress().getPort()))
                    .requestTimeout(Duration.ofSeconds(5))
                    .retry(RetryPolicy.defaults().withBackoff(Duration.ofMillis(1), Duration.ofMillis(1)))
                    .auth(Auth.bearer(() -> "runtime-token"))
                    .build()),
            "runtime 1",
            "http://runtime-1:8091",
            List.of(CamelRoutes.kind()));
  }

  @AfterEach
  void stop() {
    clients.close();
    platform.stop(0);
  }

  @Test
  void aPollSendsTheRuntimeIdTheContractVersionAndTheKindsAndReadsTheAnswer() throws Exception {
    answer = "{\"asOf\":\"2026-10-24T10:00:00Z\",\"leaseFor\":\"PT3M\",\"ingestions\":[],\"tests\":[]}";

    PollAnswer polled = api.poll(T).answer();

    assertThat(polled.leaseFor()).isEqualTo(Duration.ofMinutes(3));
    Seen poll = seen.getFirst();
    assertThat(poll.method()).isEqualTo("POST");
    assertThat(poll.target()).isEqualTo("/api/ingestion-runtime/v1/poll");
    assertThat(poll.authorization()).isEqualTo("Bearer runtime-token");
    JsonNode body = Json.mapper().readTree(poll.body());
    assertThat(body.get("runtimeId").asString()).isEqualTo("runtime 1");
    assertThat(body.get("contractVersion").asInt()).isEqualTo(2);
    assertThat(body.get("url").asString()).isEqualTo("http://runtime-1:8091");
    assertThat(body.get("kinds").get(0).get("kind").asString()).isEqualTo("camel-route");
    assertThat(body.get("kinds").get(0).get("requiredPermission").asString()).isEqualTo("platform:ingestion:ingestion:route");
  }

  @Test
  void aPollAnswerWithMembersTheRuntimeDoesNotKnowIsStillRead() throws Exception {
    answer = "{\"$schema\":\"http://platform/PollResponse.json\",\"asOf\":\"2026-10-24T10:00:00Z\",\"leaseFor\":\"PT3M\",\"ingestions\":[],\"tests\":[],\"later\":1}";

    assertThat(api.poll(T).answer().leaseFor()).isEqualTo(Duration.ofMinutes(3));
  }

  @Test
  void aPollAnswerListsTheTraceWindowsAndOneWithoutThemIsStillRead() throws Exception {
    answer =
        "{\"asOf\":\"2026-10-24T10:00:00Z\",\"leaseFor\":\"PT3M\",\"ingestions\":[],\"traces\":["
            + "{\"ingestionId\":\"ing_1\",\"windowId\":\"itw_1\",\"windowSecs\":60,\"sampleEverySecs\":5,\"hardStop\":\"2026-10-30T11:30:00Z\"},"
            + "{\"ingestionId\":\"ing_2\",\"windowId\":\"itw_2\",\"windowSecs\":900,\"sampleEverySecs\":1,\"hardStop\":\"2026-10-30T11:31:00Z\",\"later\":true}]}";

    PollAnswer with = api.poll(T).answer();

    assertThat(with.traceList()).hasSize(2);
    assertThat(with.traceList().getFirst().ingestionId()).isEqualTo("ing_1");
    assertThat(with.traceList().getFirst().windowId()).isEqualTo("itw_1");
    assertThat(with.traceList().getFirst().windowSecs()).isEqualTo(60);
    assertThat(with.traceList().getFirst().sampleEverySecs()).isEqualTo(5);
    assertThat(with.traceList().getFirst().hardStop()).isEqualTo(java.time.Instant.parse("2026-10-30T11:30:00Z"));

    answer = "{\"asOf\":\"2026-10-24T10:00:00Z\",\"leaseFor\":\"PT3M\",\"ingestions\":[],\"tests\":[]}";
    assertThat(api.poll(T).answer().traceList()).isEmpty();
  }

  @Test
  void aTraceWindowThatCannotBeReadIsSkippedAndNeverFailsThePoll() throws Exception {
    answer =
        "{\"asOf\":\"2026-10-24T10:00:00Z\",\"leaseFor\":\"PT3M\",\"ingestions\":[],\"traces\":["
            + "{\"ingestionId\":\"ing_1\",\"windowId\":\"itw_1\",\"windowSecs\":\"soon\",\"hardStop\":\"not a time\"},"
            + "{\"windowId\":\"itw_2\"},\"junk\","
            + "{\"ingestionId\":\"ing_3\",\"windowId\":\"itw_3\",\"windowSecs\":60,\"sampleEverySecs\":5,\"hardStop\":\"2026-10-30T11:30:00Z\"}]}";

    assertThat(api.poll(T).answer().traceList()).extracting(w -> w.ingestionId()).containsExactly("ing_3");
  }

  @Test
  void traceRecordsAreSentWithTheRuntimeIdAndTheAnswerCountsAreRead() throws Exception {
    answer = "{\"accepted\":1,\"dropped\":0}";
    statuses.add(202);
    TraceRecord record = new TraceRecord("r1", "ing_1", 3, "itw_1", "c-1", 1761823500123L, "poll", "info", "poll: 1 call, 0 payloads", java.util.Map.of("outcome", "ok"));

    TraceUplink.Result result = api.sendTraces(List.of(record), T);

    assertThat(result.status()).isEqualTo(202);
    assertThat(result.accepted()).isEqualTo(1);
    Seen call = seen.getFirst();
    assertThat(call.method()).isEqualTo("POST");
    assertThat(call.target()).isEqualTo("/api/ingestion-runtime/v1/traces");
    assertThat(call.authorization()).isEqualTo("Bearer runtime-token");
    JsonNode body = Json.mapper().readTree(call.body());
    assertThat(body.get("runtimeId").asString()).isEqualTo("runtime 1");
    JsonNode sent = body.get("records").get(0);
    assertThat(sent.get("id").asString()).isEqualTo("r1");
    assertThat(sent.get("ingestionId").asString()).isEqualTo("ing_1");
    assertThat(sent.get("version").asInt()).isEqualTo(3);
    assertThat(sent.get("windowId").asString()).isEqualTo("itw_1");
    assertThat(sent.get("captureId").asString()).isEqualTo("c-1");
    assertThat(sent.get("at").asLong()).isEqualTo(1761823500123L);
    assertThat(sent.get("kind").asString()).isEqualTo("poll");
    assertThat(sent.get("level").asString()).isEqualTo("info");
    assertThat(sent.get("message").asString()).isEqualTo("poll: 1 call, 0 payloads");
    assertThat(sent.get("data").get("outcome").asString()).isEqualTo("ok");
  }

  @Test
  void aTraceBatchThePlatformDoesNotTakeIsAnswerWithItsStatusAndSentOnce() throws Exception {
    statuses.addAll(List.of(429, 400));
    TraceRecord record = new TraceRecord("r1", "ing_1", 3, "itw_1", "c-1", 1L, "poll", "info", "m", java.util.Map.of());

    assertThat(api.sendTraces(List.of(record), T).status()).isEqualTo(429);
    assertThat(api.sendTraces(List.of(record), T).status()).isEqualTo(400);
    assertThat(seen).hasSize(2);
  }

  @Test
  void aPollOrAReportThatFailsIsSentOnce() {
    statuses.addAll(List.of(503, 503));
    assertThatThrownBy(() -> api.poll(T).answer()).isInstanceOf(IOException.class).hasMessageContaining("503");
    assertThatThrownBy(() -> api.report(new RuntimeReport("runtime 1", List.of(), List.of()), T))
        .isInstanceOf(IOException.class)
        .hasMessageContaining("503");
    assertThat(seen).extracting(Seen::target).containsExactly("/api/ingestion-runtime/v1/poll", "/api/ingestion-runtime/v1/report");
  }

  @Test
  void aContractVersionThePlatformDoesNotServeSaysSoWithItsReason() {
    statuses.add(426);
    answer = "{\"error\":\"CONTRACT_VERSION_UNSUPPORTED\",\"message\":\"contract version 2 is not supported; the platform serves 3 to 4\"}";

    assertThatThrownBy(() -> api.poll(T).answer())
        .isInstanceOf(RejectedException.class)
        .hasMessageContaining("426")
        .hasMessageContaining("CONTRACT_VERSION_UNSUPPORTED")
        .hasMessageContaining("serves 3 to 4");
  }

  @Test
  void aReportThePlatformFindsInvalidIsRejectedAndOneItMightTakeLaterIsNot() {
    statuses.addAll(List.of(422, 401, 429));
    answer = "{\"error\":\"REPORT_WINDOW_INVALID\",\"message\":\"no\"}";
    RuntimeReport report = new RuntimeReport("runtime 1", List.of(), List.of());

    assertThatThrownBy(() -> api.report(report, T)).isInstanceOf(RejectedException.class);
    assertThatThrownBy(() -> api.report(report, T)).isNotInstanceOf(RejectedException.class).isInstanceOf(IOException.class);
    assertThatThrownBy(() -> api.report(report, T)).isNotInstanceOf(RejectedException.class).isInstanceOf(IOException.class);
  }

  @Test
  void aStoredValueIsReadAsThisRuntimeAndMissingOneIsEmpty() throws Exception {
    answer = "{\"value\":\"42\"}";
    assertThat(api.get("ing_1", "watermark")).contains("42");
    assertThat(seen.getFirst().target()).isEqualTo("/api/ingestion-runtime/v1/state/ing_1/watermark?runtimeId=runtime%201");

    statuses.add(404);
    answer = "{\"error\":\"STATE_NOT_FOUND\",\"message\":\"nothing is stored under that key\"}";
    assertThat(api.get("ing_1", "watermark")).isEmpty();

    // An ingestion the platform does not know is not "no value".
    statuses.add(404);
    answer = "{\"error\":\"INGESTION_NOT_FOUND\",\"message\":\"no\"}";
    assertThatThrownBy(() -> api.get("ing_x", "watermark")).isInstanceOf(IOException.class).hasMessageContaining("INGESTION_NOT_FOUND");
  }

  @Test
  void aValueIsStoredAsThisRuntimeAndALostLeaseIsAFailure() throws Exception {
    api.put("ing/1", "water mark", "2026-10-13T10:00:00Z");

    Seen put = seen.getFirst();
    assertThat(put.method()).isEqualTo("PUT");
    assertThat(put.target()).isEqualTo("/api/ingestion-runtime/v1/state/ing%2F1/water%20mark?runtimeId=runtime%201");
    assertThat(Json.mapper().readTree(put.body()).get("value").asString()).isEqualTo("2026-10-13T10:00:00Z");

    statuses.add(409);
    answer = "{\"error\":\"LEASE_NOT_HELD\",\"message\":\"another runtime holds it\"}";
    assertThatThrownBy(() -> api.put("ing_1", "watermark", "5")).isInstanceOf(IOException.class).hasMessageContaining("LEASE_NOT_HELD");
  }

  @Test
  void storingAndReadingAreTriedAgainWhenThePlatformIsBrieflyUnavailable() throws Exception {
    statuses.add(503);
    api.put("ing_1", "watermark", "5");
    assertThat(seen).hasSize(2);
  }

  @Test
  void recordsAreSentToTheIngestionsOwnJobsCallCarryingOnlyTheRecords() throws Exception {
    answer = "{\"created\":2,\"results\":[{\"index\":0,\"id\":\"djb_1\"},{\"index\":1,\"id\":\"djb_2\"}]}";

    api.create(ingestion, List.of(new JobRecord("{\"id\":1}", "application/json", "g1", null, "g1", null), new JobRecord("{\"id\":2}", "application/json", "g1", null, "g1", null)));

    Seen call = seen.getFirst();
    assertThat(call.method()).isEqualTo("POST");
    assertThat(call.target()).isEqualTo("/api/ingestion-runtime/v1/ingestions/ing_1/jobs?runtimeId=runtime%201");
    assertThat(call.authorization()).isEqualTo("Bearer runtime-token");
    JsonNode body = Json.mapper().readTree(call.body());
    assertThat(body.propertyNames()).containsExactly("records");
    JsonNode first = body.get("records").get(0);
    // Nothing that names the target, the client or a signer: the platform refuses a field for any.
    assertThat(first.propertyNames()).containsExactlyInAnyOrder("payload", "payloadContentType", "messageGroup", "correlationId");
    assertThat(first.get("payload").asString()).isEqualTo("{\"id\":1}");
  }

  @Test
  void theAnswerToARecordsCallNamesWhatWasMadeAndOfWhatKind() throws Exception {
    List<JobRecord> one = List.of(new JobRecord("a", "text/plain", null, null, null, null));

    answer = "{\"kind\":\"EVENT\",\"created\":0,\"results\":[{\"index\":0,\"id\":\"evt_9\",\"existing\":true}],\"somethingNew\":1}";
    var events = api.submit(ingestion, one);
    answer = "{\"created\":1,\"results\":[{\"index\":0,\"id\":\"djb_1\"}]}";
    var jobs = api.submit(ingestion, one);

    assertThat(events.events()).isTrue();
    assertThat(events.results()).extracting(r -> r.id()).containsExactly("evt_9");
    assertThat(jobs.events()).isFalse();
    assertThat(jobs.results()).extracting(r -> r.id()).containsExactly("djb_1");
  }

  @Test
  void aRecordTheCallRefusesOrAnAnswerThatDoesNotCoverEveryRecordIsAFailureAndIsNotSentAgain() {
    List<JobRecord> two = List.of(new JobRecord("a", "text/plain", null, null, null, null), new JobRecord("b", "text/plain", null, null, null, null));

    answer = "{\"created\":1,\"results\":[{\"index\":0,\"id\":\"djb_1\"}]}";
    assertThatThrownBy(() -> api.create(ingestion, two)).isInstanceOf(IOException.class);

    answer = "{\"created\":1,\"results\":[{\"index\":0,\"id\":\"djb_1\"},{\"index\":1,\"error\":\"payload is required\"}]}";
    assertThatThrownBy(() -> api.create(ingestion, two)).isInstanceOf(IOException.class).hasMessageContaining("record 1").hasMessageContaining("payload is required");

    statuses.add(409);
    answer = "{\"error\":\"LEASE_NOT_HELD\",\"message\":\"no\"}";
    assertThatThrownBy(() -> api.create(ingestion, two)).hasMessageContaining("LEASE_NOT_HELD");
    assertThat(seen).hasSize(3);
  }

  @Test
  void aSecretIsRevealedForTheIngestionAndOneItDoesNotNameIsEmpty() throws Exception {
    answer = "{\"value\":\"s3cret\",\"updatedAt\":\"2026-10-24T09:00:00Z\"}";
    assertThat(api.reveal(ingestion, "sftp-password")).contains("s3cret");
    assertThat(seen.getFirst().target()).isEqualTo("/api/ingestion-runtime/v1/ingestions/ing_1/secrets/sftp-password?runtimeId=runtime%201");

    statuses.add(404);
    answer = "{\"error\":\"SECRET_NOT_FOUND\",\"message\":\"the ingestion names no secret other\"}";
    assertThat(api.reveal(ingestion, "other")).isEmpty();
  }

  @Test
  void aPollNamesTheBuiltInKindsThisRuntimeRuns() throws Exception {
    answer = "{\"asOf\":\"2026-10-24T10:00:00Z\",\"leaseFor\":\"PT3M\",\"ingestions\":[],\"tests\":[]}";

    api.poll(T);

    JsonNode kinds = Json.mapper().readTree(seen.getFirst().body()).get("builtinKinds");
    assertThat(kinds.valueStream().map(JsonNode::asString).toList())
        .containsExactlyInAnyOrder("sftp", "http", "rabbitmq", "sqs", "s3", "database-poll", "api-poll");
  }

  /** An ingestion as the platform lists it, with the source given. */
  private static String listed(String id, String source) {
    return "{\"id\":\"" + id + "\",\"version\":7,\"clientId\":\"clt_1\",\"clientIdentifier\":\"acme\",\"applicationCode\":\"app\","
        + "\"code\":\"" + id + "\",\"name\":\"\",\"source\":" + source + ",\"split\":{\"kind\":\"none\"},"
        + "\"target\":{\"code\":\"a:b:c:d\",\"targetUrl\":\"https://f.example\",\"pool\":\"p\",\"mode\":\"IMMEDIATE\",\"batchSize\":1},"
        + "\"keepFailedPayloads\":false}";
  }

  @Test
  void anIngestionOrTestWhoseDefinitionCannotBeReadFailsAloneAndTheRestRun() throws Exception {
    String sqs = "{\"kind\":\"sqs\",\"region\":\"eu-west-1\",\"queue\":\"q\"}";
    answer =
        "{\"asOf\":\"2026-10-24T10:00:00Z\",\"leaseFor\":\"PT3M\",\"ingestions\":["
            + listed("ing_ok", sqs) + ","
            + listed("ing_new", "{\"kind\":\"kafka\",\"topic\":\"t\"}") + ","
            + listed("ing_mode", "{\"kind\":\"sqs\",\"region\":\"eu-west-1\",\"queue\":\"q\",\"mode\":{\"kind\":\"fifo-v9\"}}").replace("IMMEDIATE", "SOMETIMES")
            + "],\"tests\":[{\"id\":\"tst_1\",\"expiresAt\":\"2026-10-24T10:05:00Z\",\"ingestion\":" + listed("ing_test", "{\"kind\":\"kafka\"}") + "}]}";

    RuntimeApi.Polled polled = api.poll(T);

    assertThat(polled.answer().ingestions()).extracting(Ingestion::id).containsExactly("ing_ok");
    assertThat(polled.unreadable()).extracting(RuntimeApi.Unreadable::ingestionId).containsExactly("ing_new", "ing_mode");
    assertThat(polled.unreadable().getFirst().version()).isEqualTo(7);
    assertThat(polled.unreadable().getFirst().reason()).isEqualTo("definition not supported by this runtime version (source kind 'kafka')");
    assertThat(polled.unreadable().get(1).reason()).isEqualTo("definition not supported by this runtime version");
    assertThat(polled.unreadableTests()).singleElement().satisfies(t -> {
      assertThat(t.id()).isEqualTo("tst_1");
      assertThat(t.outcome()).isEqualTo(io.flowcatalyst.ingestor.contract.ConnectionTest.Outcome.FAILED);
      assertThat(t.steps().getFirst()).contains("not supported by this runtime version");
    });
  }

  @Test
  void aJobsRequestRefusedForGoodIsRejectedAndOneRefusedForNowIsNot() {
    List<JobRecord> one = List.of(new JobRecord("a", "text/plain", null, null, null, null));
    statuses.addAll(List.of(400, 413, 409, 429, 408));
    answer = "{\"error\":\"VALIDATION\",\"message\":\"records[0]: too long\"}";

    assertThatThrownBy(() -> api.create(ingestion, one)).isInstanceOf(RejectedException.class).hasMessageContaining("too long");
    assertThatThrownBy(() -> api.create(ingestion, one)).isInstanceOf(RejectedException.class).hasMessageContaining("413");
    for (int i = 0; i < 3; i++) {
      assertThatThrownBy(() -> api.create(ingestion, one)).isNotInstanceOf(RejectedException.class).isInstanceOf(IOException.class);
    }
  }

  @Test
  void aForbiddenAnswerDropsTheTokenSoTheNextCallFetchesAnother() {
    int[] forgotten = {0};
    PlatformApi forgetting =
        new PlatformApi(
            clients.service(
                ServiceOptions.builder("platform-2", URI.create("http://127.0.0.1:" + platform.getAddress().getPort()))
                    .requestTimeout(Duration.ofSeconds(5))
                    .retry(RetryPolicy.defaults().withBackoff(Duration.ofMillis(1), Duration.ofMillis(1)))
                    .auth(Auth.bearer(() -> "runtime-token"))
                    .build()),
            "runtime 1",
            null,
            List.of(),
            () -> forgotten[0]++);
    statuses.add(403);

    assertThatThrownBy(() -> forgetting.create(ingestion, List.of(new JobRecord("a", "text/plain", null, null, null, null))))
        .isNotInstanceOf(RejectedException.class)
        .isInstanceOf(IOException.class);
    assertThat(forgotten[0]).isEqualTo(1);
  }

  @Test
  void aPlatformThatIsNotThereIsAFailure() {
    platform.stop(0);
    assertThatThrownBy(() -> api.poll(T).answer()).isInstanceOf(IOException.class);
  }

  // R2 of docs/ingestor-failure-pacing.md: which failures are the platform's.

  @Test
  void aJobsRequestTheEnvironmentFailedIsMarkedAsThePlatformsWithItsRetryAfterAndOnesTheRequestFailedAreNot() {
    List<JobRecord> one = List.of(new JobRecord("a", "text/plain", null, null, null, null));
    statuses.addAll(List.of(503, 429, 500, 403, 409));
    retryAfter = "120";

    assertThatThrownBy(() -> api.create(ingestion, one))
        .isInstanceOfSatisfying(PlatformUnavailableException.class, e -> {
          assertThat(e.status()).isEqualTo(503);
          assertThat(e.retryAfter()).isEqualTo(Duration.ofSeconds(120));
        });
    for (int status : new int[] {429, 500, 403}) {
      assertThatThrownBy(() -> api.create(ingestion, one)).as("status %d", status).isInstanceOf(PlatformUnavailableException.class);
    }
    // A paused target is the ingestion's own.
    assertThatThrownBy(() -> api.create(ingestion, one)).isNotInstanceOf(PlatformUnavailableException.class).isNotInstanceOf(RejectedException.class).isInstanceOf(IOException.class);
  }

  @Test
  void aRetryAfterThatIsADateOrNothingOrNonsenseIsRead() {
    List<JobRecord> one = List.of(new JobRecord("a", "text/plain", null, null, null, null));
    statuses.addAll(List.of(503, 503, 503));
    retryAfter = java.time.format.DateTimeFormatter.RFC_1123_DATE_TIME.format(java.time.ZonedDateTime.now(java.time.ZoneOffset.UTC).plusMinutes(5));
    assertThatThrownBy(() -> api.create(ingestion, one))
        .isInstanceOfSatisfying(PlatformUnavailableException.class, e -> assertThat(e.retryAfter()).isBetween(Duration.ofMinutes(4), Duration.ofMinutes(5)));
    retryAfter = "soon";
    assertThatThrownBy(() -> api.create(ingestion, one)).isInstanceOfSatisfying(PlatformUnavailableException.class, e -> assertThat(e.retryAfter()).isNull());
    retryAfter = null;
    assertThatThrownBy(() -> api.create(ingestion, one)).isInstanceOfSatisfying(PlatformUnavailableException.class, e -> assertThat(e.retryAfter()).isNull());
  }

  @Test
  void aPlatformThatCannotBeReachedIsMarkedAsThePlatformsFailure() {
    platform.stop(0);
    assertThatThrownBy(() -> api.create(ingestion, List.of(new JobRecord("a", "text/plain", null, null, null, null)))).isInstanceOf(PlatformUnavailableException.class);
  }

  // The runtime-id guard and the lease release (ingestor robustness contract, sections 1 and 2).

  @Test
  void everyPollAndReleaseCarriesTheSameInstanceIdMadeOncePerProcess() throws Exception {
    answer = "{\"asOf\":\"2026-10-24T10:00:00Z\",\"leaseFor\":\"PT3M\",\"ingestions\":[]}";
    api.poll(T);
    api.poll(T);
    answer = "{\"released\":0}";
    api.release(List.of(), false, T);

    List<String> sent = seen.stream().map(s -> Json.mapper().readTree(s.body()).get("instanceId").asString()).toList();
    assertThat(sent).hasSize(3).containsOnly(api.instanceId());
    assertThat(api.instanceId()).matches("[A-Za-z0-9-]{8,64}");
    // Another process (another client) is another instance.
    PlatformApi other = new PlatformApi(clients.service(ServiceOptions.builder("platform-other", URI.create("http://127.0.0.1:" + platform.getAddress().getPort())).build()), "runtime 1", null, List.of());
    assertThat(other.instanceId()).isNotEqualTo(api.instanceId());
  }

  @Test
  void aPollRefusedBecauseTheRuntimeIdIsInUseIsItsOwnFailureAndAnyOther409IsNot() {
    statuses.addAll(List.of(409, 409));
    answer = "{\"error\":\"RUNTIME_ID_IN_USE\",\"message\":\"runtime id runtime 1 is in use by another live process\"}";
    assertThatThrownBy(() -> api.poll(T))
        .isInstanceOf(RuntimeIdInUseException.class)
        .hasMessageContaining("409")
        .hasMessageContaining("is in use by another live process");

    answer = "{\"error\":\"LEASE_NOT_HELD\",\"message\":\"no\"}";
    assertThatThrownBy(() -> api.poll(T)).isInstanceOf(IOException.class).isNotInstanceOf(RuntimeIdInUseException.class);
    assertThat(seen).hasSize(2);
  }

  @Test
  void aReleaseNamesTheRuntimeTheInstanceTheIngestionsAndWhetherItIsAGoodbye() throws Exception {
    answer = "{\"released\":2}";

    int released = api.release(List.of("ing_1", "ing_2"), true, T);

    assertThat(released).isEqualTo(2);
    Seen call = seen.getFirst();
    assertThat(call.method()).isEqualTo("POST");
    assertThat(call.target()).isEqualTo("/api/ingestion-runtime/v1/leases/release");
    assertThat(call.authorization()).isEqualTo("Bearer runtime-token");
    JsonNode body = Json.mapper().readTree(call.body());
    assertThat(body.propertyNames()).containsExactlyInAnyOrder("runtimeId", "instanceId", "ingestionIds", "goodbye");
    assertThat(body.get("runtimeId").asString()).isEqualTo("runtime 1");
    assertThat(body.get("instanceId").asString()).isEqualTo(api.instanceId());
    assertThat(body.get("ingestionIds").valueStream().map(JsonNode::asString).toList()).containsExactly("ing_1", "ing_2");
    assertThat(body.get("goodbye").asBoolean()).isTrue();
  }

  @Test
  void aPlatformWithoutTheReleaseIsAskedOnceAndNotAgainUntilARestart() throws Exception {
    statuses.add(404);
    answer = "{\"title\":\"Not Found\",\"status\":404}";

    assertThat(api.release(List.of("ing_1"), false, T)).isZero();
    assertThat(api.release(List.of("ing_2"), true, T)).isZero();

    assertThat(seen).hasSize(1);
  }

  @Test
  void aReleaseThatFailsIsAFailureSentOnceAndAnImposterIsRefused() {
    statuses.addAll(List.of(503, 409));
    assertThatThrownBy(() -> api.release(List.of("ing_1"), false, T)).isInstanceOf(IOException.class).hasMessageContaining("503");

    answer = "{\"error\":\"RUNTIME_ID_IN_USE\",\"message\":\"runtime id runtime 1 is in use by another live process\"}";
    assertThatThrownBy(() -> api.release(List.of("ing_1"), true, T)).isInstanceOf(RuntimeIdInUseException.class);
    assertThat(seen).hasSize(2);
  }

  @Test
  void verifySignatureSendsBase64PayloadAndReadsValidAnswer() throws Exception {
    byte[] payload = "{\"order\":1}".getBytes(StandardCharsets.UTF_8);
    byte[] sig = "{\"version\":\"fc-file-sig/v1\"}".getBytes(StandardCharsets.UTF_8);
    answer =
        "{\"valid\":true,\"format\":\"fcsig-v1\",\"hybrid\":false,\"signerIdentity\":\"kid-1\",\"algorithms\":[\"EdDSA\"],\"contentBase64\":\"aW5uZXI=\"}";

    VerifySignatureAnswer res = api.verify(ingestion, payload, sig, "orders.json");

    assertThat(res.valid()).isTrue();
    assertThat(res.format()).isEqualTo("fcsig-v1");
    assertThat(res.hybrid()).isFalse();
    assertThat(res.signerIdentity()).isEqualTo("kid-1");
    assertThat(res.algorithms()).containsExactly("EdDSA");
    assertThat(res.contentBase64()).isEqualTo("aW5uZXI=");

    Seen call = seen.getFirst();
    assertThat(call.method()).isEqualTo("POST");
    assertThat(call.target()).isEqualTo("/api/ingestion-runtime/v1/ingestions/ing_1/verify-signature?runtimeId=runtime%201");
    assertThat(call.authorization()).isEqualTo("Bearer runtime-token");
    JsonNode body = Json.mapper().readTree(call.body());
    assertThat(body.get("payloadBase64").asString()).isEqualTo(Base64.getEncoder().encodeToString(payload));
    assertThat(body.get("signatureBase64").asString()).isEqualTo(Base64.getEncoder().encodeToString(sig));
    assertThat(body.get("filename").asString()).isEqualTo("orders.json");
  }

  @Test
  void verifySignatureRejects422And400AndValidFalseAndFailsClosedOn503Or404Or409Or403() {
    byte[] payload = "data".getBytes(StandardCharsets.UTF_8);

    statuses.add(422);
    answer = "{\"code\":\"SIGNATURE_INVALID\",\"message\":\"digest mismatch\"}";
    assertThatThrownBy(() -> api.verify(ingestion, payload, "sig".getBytes(StandardCharsets.UTF_8), null))
        .isInstanceOf(SignatureRejectedException.class)
        .hasMessageContaining("SIGNATURE_INVALID")
        .hasMessageContaining("digest mismatch");

    statuses.add(400);
    answer = "{\"error\":\"SIGNATURE_INVALID\",\"message\":\"malformed envelope\"}";
    assertThatThrownBy(() -> api.verify(ingestion, payload, "sig".getBytes(StandardCharsets.UTF_8), null))
        .isInstanceOf(SignatureRejectedException.class)
        .hasMessageContaining("malformed envelope");

    statuses.add(200);
    answer = "{\"valid\":false,\"format\":\"fcsig-v1\"}";
    assertThatThrownBy(() -> api.verify(ingestion, payload, "sig".getBytes(StandardCharsets.UTF_8), null))
        .isInstanceOf(SignatureRejectedException.class);

    statuses.addAll(List.of(503, 404, 409));
    answer = "{\"error\":\"UNAVAILABLE\",\"message\":\"jwks unreachable\"}";
    for (int expected : new int[] {503, 404, 409}) {
      assertThatThrownBy(() -> api.verify(ingestion, payload, null, null))
          .isInstanceOfSatisfying(PlatformUnavailableException.class, e -> assertThat(e.status()).isEqualTo(expected));
    }

    int[] forgotten = {0};
    PlatformApi forgetting =
        new PlatformApi(
            clients.service(
                ServiceOptions.builder("platform-sig-403", URI.create("http://127.0.0.1:" + platform.getAddress().getPort()))
                    .requestTimeout(Duration.ofSeconds(5))
                    .retry(RetryPolicy.defaults().withBackoff(Duration.ofMillis(1), Duration.ofMillis(1)))
                    .auth(Auth.bearer(() -> "runtime-token"))
                    .build()),
            "runtime 1",
            null,
            List.of(),
            () -> forgotten[0]++);
    statuses.add(403);
    assertThatThrownBy(() -> forgetting.verify(ingestion, payload, null, null))
        .isInstanceOfSatisfying(PlatformUnavailableException.class, e -> assertThat(e.status()).isEqualTo(403));
    assertThat(forgotten[0]).isEqualTo(1);
  }
}
