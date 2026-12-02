/**
 * The body the platform POSTs to a subscription's target for each dispatch
 * job, and a parser for it. Source of truth: the platform's delivery builder
 * (`buildPayloadWithGroup`).
 *
 * A subscription in data-only mode is different: its body is the raw payload
 * with no envelope at all, so `parseDelivery` is NOT for it (read
 * `X-Dispatch-Job-Id` / `X-Event-Type` from the headers instead).
 *
 * Verify the signature first (`verifyDeliverySignature`, over the raw bytes),
 * then hand the same raw body to `parseDelivery`.
 */

export interface Delivery<T = unknown> {
	/** The dispatch job id. The same on every retry: use it as the idempotency key. */
	id: string;
	/** The event type / dispatch-job code, e.g. `orders:sales:order:placed`. */
	type: string;
	/** 1 on the first attempt, then 2, 3, ... */
	attemptNumber: number;
	/** When the job was created, RFC 3339 UTC with milliseconds. */
	time?: string;
	dataContentType?: string;
	source?: string;
	subject?: string;
	correlationId?: string;
	messageGroup?: string;
	clientId?: string;
	/** The client's code; present only together with `clientId`. */
	clientCode?: string;
	/**
	 * The event payload. When the stored payload was not valid JSON this is a
	 * string holding it. `T` is the caller's assertion: it is not validated.
	 */
	data?: T;
}

export type DeliveryParseErrorCode =
	| "invalid_json"
	| "not_an_object"
	| "missing_id"
	| "missing_type"
	| "invalid_attempt_number"
	| "invalid_member";

export class DeliveryParseError extends Error {
	readonly code: DeliveryParseErrorCode;
	constructor(code: DeliveryParseErrorCode, message: string) {
		super(message);
		this.name = "DeliveryParseError";
		this.code = code;
	}
}

const OPTIONAL_STRINGS = [
	"time",
	"dataContentType",
	"source",
	"subject",
	"correlationId",
	"messageGroup",
	"clientId",
	"clientCode",
] as const;

/**
 * Parse and validate a delivery envelope from the raw request body.
 *
 * Validates the envelope's shape only (`id`, `type`, `attemptNumber` present
 * and well-typed; optional members strings when present). It does NOT validate
 * `data`: `T` is your assertion about the payload. Optional members that are
 * absent or `null` are absent on the result; unknown members are dropped.
 *
 * Not for data-only subscriptions: their body is the raw payload, with no
 * envelope.
 *
 * @throws DeliveryParseError on malformed input.
 */
export function parseDelivery<T = unknown>(
	rawBody: string | Uint8Array | ArrayBuffer,
): Delivery<T> {
	const text =
		typeof rawBody === "string"
			? rawBody
			: new TextDecoder().decode(rawBody instanceof ArrayBuffer ? new Uint8Array(rawBody) : rawBody);
	let parsed: unknown;
	try {
		parsed = JSON.parse(text);
	} catch (cause) {
		throw new DeliveryParseError(
			"invalid_json",
			`delivery body is not valid JSON: ${cause instanceof Error ? cause.message : String(cause)}`,
		);
	}
	if (parsed === null || typeof parsed !== "object" || Array.isArray(parsed)) {
		throw new DeliveryParseError("not_an_object", "delivery body is not a JSON object");
	}
	const o = parsed as Record<string, unknown>;
	if (typeof o["id"] !== "string" || o["id"] === "") {
		throw new DeliveryParseError("missing_id", "delivery has no string `id`");
	}
	if (typeof o["type"] !== "string" || o["type"] === "") {
		throw new DeliveryParseError("missing_type", "delivery has no string `type`");
	}
	if (
		typeof o["attemptNumber"] !== "number" ||
		!Number.isInteger(o["attemptNumber"]) ||
		o["attemptNumber"] < 1
	) {
		throw new DeliveryParseError(
			"invalid_attempt_number",
			"delivery `attemptNumber` is not a positive integer",
		);
	}
	const out: Delivery<T> = { id: o["id"], type: o["type"], attemptNumber: o["attemptNumber"] };
	for (const key of OPTIONAL_STRINGS) {
		const v = o[key];
		if (v === undefined || v === null) continue;
		if (typeof v !== "string") {
			throw new DeliveryParseError("invalid_member", `delivery \`${key}\` is not a string`);
		}
		out[key] = v;
	}
	if (o["data"] !== undefined && o["data"] !== null) out.data = o["data"] as T;
	return out;
}
