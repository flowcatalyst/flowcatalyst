// registry accumulates every module-top-level declaration (endpoints,
// subscriptions, schedules; config/secret/db/httpAllow/emits are declared
// from config.ts/db.ts/http.ts/event.ts, which push into the same arrays)
// into the data describe.ts and dispatch.ts both read. Registration must
// happen at module top level (the JS analogue of Go's init()); describe.ts
// and dispatch.ts read this registry lazily, on every call, not a snapshot
// taken at import time — so registrations made anywhere in a bundle after
// `import "@flowcatalyst/fn"` are always visible to the engine.
import { compileSegments, splitPattern, type Seg } from "./route";
import type { Handler } from "./types";

export type Auth = "webhook" | "platform" | "none";

export interface CORSConfig {
  origins: string[];
  methods?: string[];
  headers?: string[];
  allowCredentials?: boolean;
}

export interface EndpointOptions {
  timeoutMs?: number;
  maxBodyBytes?: number;
  cors?: CORSConfig;
  /** Platform endpoints only. "client" (the default, never written to describe)
   * answers callers that reach the function's client; "any" answers a token
   * from any client. */
  reach?: "client" | "any";
}

export interface EndpointDef {
  method: string;
  path: string;
  segs: Seg[];
  auth: Auth;
  handler: Handler;
  options: EndpointOptions;
}

export interface SubOptions {
  mode?: string;
  maxRetries?: number;
  dataOnly?: boolean;
  timeoutSeconds?: number;
  /** CODE of the dispatch pool the subscription's jobs run in (lowercase
   * letter first, then lowercase letters, digits, - or _; at most 100),
   * instead of the function's own pool fn-<address>. */
  pool?: string;
  /** CODE of the connection the subscription's deliveries go through
   * (lowercase letter first, then lowercase letters, digits or -; at most
   * 100). Its service account signs the deliveries, so it must be the account
   * the function verifies webhook deliveries with. Pausing the connection
   * holds the jobs; disabling it stops the subscription making them. */
  connection?: string;
}
export interface SubDef {
  eventType: string;
  path: string;
  options: SubOptions;
}

export interface SchedOptions {
  timezone?: string;
  payload?: unknown;
}
export interface SchedDef {
  cron: string;
  path: string;
  options: SchedOptions;
}

export interface Registry {
  endpoints: EndpointDef[];
  subs: SubDef[];
  scheds: SchedDef[];
  config: string[];
  secret: string[];
  db: string[];
  httpAllow: string[];
  emits: string[];
  dispatches: { target: string; path: string; pool?: string; connection: string }[];
  traceContexts: { name: string; description?: string }[];
  platformToken: boolean;
}

export const registry: Registry = {
  endpoints: [],
  subs: [],
  scheds: [],
  config: [],
  secret: [],
  db: [],
  httpAllow: [],
  emits: [],
  dispatches: [],
  traceContexts: [],
  platformToken: false,
};

/** Clears every declaration. Test-only (see testing.ts): production code
 * never calls this — a guest's registrations are made once and last the
 * instance's lifetime. */
export function resetRegistry(): void {
  registry.endpoints = [];
  registry.subs = [];
  registry.scheds = [];
  registry.config = [];
  registry.secret = [];
  registry.db = [];
  registry.httpAllow = [];
  registry.emits = [];
  registry.dispatches = [];
  registry.traceContexts = [];
  registry.platformToken = false;
}

function registerEndpoint(auth: Auth, pattern: string, handler: Handler, options: EndpointOptions = {}): void {
  const { method, path } = splitPattern(pattern);
  if (auth === "webhook" && method !== "POST") {
    throw new Error(`fn: webhook endpoint ${JSON.stringify(pattern)} must be POST-only, got method ${JSON.stringify(method)}`);
  }
  if (options.reach !== undefined && options.reach !== "client" && options.reach !== "any") {
    throw new Error(`fn: endpoint ${JSON.stringify(pattern)} has an invalid reach ${JSON.stringify(options.reach)}, want "client" or "any"`);
  }
  if (options.reach === "any" && auth !== "platform") {
    throw new Error(`fn: reach "any" is valid only on a platform endpoint, got ${JSON.stringify(pattern)} on a ${auth} endpoint`);
  }
  if (typeof handler !== "function") {
    throw new Error(`fn: endpoint ${JSON.stringify(pattern)} registered with a non-function handler`);
  }
  registry.endpoints.push({ method, path, segs: compileSegments(path), auth, handler, options });
}

/** Declares an endpoint with no authentication. */
export function open(pattern: string, handler: Handler, options?: EndpointOptions): void {
  registerEndpoint("none", pattern, handler, options);
}

/** Declares a platform-authenticated endpoint: the runner validates a
 * bearer token against the platform's JWKS before invoking the handler. The
 * runner answers only callers that reach the function's client (anchor callers
 * always) unless the endpoint declares `reach: "any"`, in which case the
 * handler must do its own checks on the caller. */
export function platform(pattern: string, handler: Handler, options?: EndpointOptions): void {
  registerEndpoint("platform", pattern, handler, options);
}

/** Declares a webhook-authenticated endpoint (signature verified by the
 * runner). Must be POST-only; any other method throws. */
export function webhook(pattern: string, handler: Handler, options?: EndpointOptions): void {
  registerEndpoint("webhook", pattern, handler, options);
}

/** Declares that this function handles eventType deliveries at path, which
 * must name a webhook endpoint (plan §5.4 validation, enforced at publish). */
export function subscribe(eventType: string, path: string, options: SubOptions = {}): void {
  registry.subs.push({ eventType, path, options });
}

/** Declares a cron-triggered firing at path, which must name a webhook
 * endpoint. `cron` is 6-field, seconds first ("sec min hour dom month dow",
 * e.g. "0 0 * * * *" for hourly); publish rejects a 5-field expression. */
export function schedule(cron: string, path: string, options: SchedOptions = {}): void {
  registry.scheds.push({ cron, path, options });
}
