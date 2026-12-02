package io.flowcatalyst.sdk.webhook;

/** A delivery body that is not a valid {@link Delivery} envelope; {@link #code()} says which part. */
public final class DeliveryParseException extends RuntimeException {

    /** Says exactly what failed. */
    public enum Code {
        /** The body is not JSON. */
        NOT_JSON,
        /** The body is JSON but not an object. */
        NOT_OBJECT,
        /** {@code id} is missing, null or not a string. */
        MISSING_ID,
        /** {@code type} is missing, null or not a string. */
        MISSING_TYPE,
        /** {@code attemptNumber} is missing, null or not an integer. */
        INVALID_ATTEMPT_NUMBER,
        /** An optional member ({@code time}, {@code source}, ...) has the wrong type or format. */
        INVALID_FIELD,
        /** {@code data} cannot be converted to the requested type. */
        INVALID_DATA
    }

    private final Code code;

    public DeliveryParseException(Code code, String message) {
        this(code, message, null);
    }

    public DeliveryParseException(Code code, String message, Throwable cause) {
        super(message, cause);
        this.code = code;
    }

    public Code code() {
        return code;
    }
}
