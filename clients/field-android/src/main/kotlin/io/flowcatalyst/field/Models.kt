package io.flowcatalyst.field

import java.io.IOException
import kotlin.time.Duration
import kotlin.time.Duration.Companion.minutes

/** When the app (UI) must be unlocked again. Applies to enrolled PERSONAL, non-impersonated sessions only. */
data class UnlockPolicy(
    /** Lock a restored session after a process start. */
    val afterColdStart: Boolean = false,
    /** Lock after the app has been in the background (no started activity) this long; null = never. */
    val afterBackground: Duration? = null,
) {
    companion object {
        val NEVER = UnlockPolicy(afterColdStart = false, afterBackground = null)
    }
}

data class FieldConfig(
    /**
     * The platform's public base URL. An enrolment QR payload for a different origin (scheme + host + port) is
     * refused with `PLATFORM_MISMATCH` unless the origin is in [allowedPlatformOrigins]. With an empty URL the first
     * QR is adopted (first-run provisioning).
     */
    val platformUrl: String,
    val appCode: String,
    /** The client's identifier; needed to sign in by worker code on a device that is not enrolled. */
    val clientIdentifier: String? = null,
    val requireUnlock: UnlockPolicy = UnlockPolicy.NEVER,
    /** Time before the absolute expiry at which an [FieldEvent.ExpiryWarning] fires (once each per family). */
    val expiryWarnings: List<Duration> = listOf(30.minutes, 10.minutes),
    /** keepAlive refreshes this long before the idle deadline. */
    val keepAliveLead: Duration = 2.minutes,
    /** Additional platform origins (e.g. `https://fc-eu.example.com`) an enrolment QR may name. Default: none. */
    val allowedPlatformOrigins: List<String> = emptyList(),
)

data class DeviceInfo(
    val platform: String = "android",
    val model: String = "unknown",
    val label: String? = null,
)

data class DeviceRecord(
    val deviceId: String,
    /** "PERSONAL" or "SHARED". */
    val mode: String,
    val clientId: String,
    val appCodes: List<String>,
    val platformUrl: String,
)

/** How the device is known to the platform; UNENROLLED = a key the platform has not enrolled. */
enum class DeviceMode { PERSONAL, SHARED, UNENROLLED }

data class Worker(
    val id: String,
    val workerCode: String,
    val name: String,
    /**
     * The version of the worker's photo; null when there is none, or photos are off for the client or the platform.
     * It follows the platform's answer at every sign-in and refresh (a [FieldEvent.SessionChanged] is emitted each time),
     * so a photo changed or removed elsewhere shows as a different value: fetch it again with [FieldSession.getPhoto].
     */
    val photoVersion: String? = null,
    /**
     * True only when photos are on for the platform and the client, the client lets a worker set their own, and the
     * session is the worker's own (not a supervisor or an admin acting as them). Show a "change photo" control only then.
     */
    val canSetOwnPhoto: Boolean = false,
)

/** Which rendition of the worker's photo: [THUMB] is at most 128 px on its longest side, [FULL] at most 512 px. */
enum class PhotoSize(internal val wire: String) {
    THUMB("thumb"),
    FULL("full"),
}

/**
 * The signed-in worker's own photo as [FieldSession.getPhoto] reads it. [bytes] is the JPEG, null when [notModified];
 * [version] is the photo's version (also `session.worker.photoVersion`): pass it as `haveVersion` next time.
 */
class WorkerPhoto(
    val bytes: ByteArray?,
    val contentType: String?,
    val version: String?,
    /** True when the platform answered 304 to `haveVersion`: the bytes the device holds are current. */
    val notModified: Boolean,
)

/** Who is acting as the worker (impersonation): a supervisor or a console admin. */
data class Actor(val id: String, val type: String, val name: String)

/** All times are ms since the epoch on the device clock. */
data class Session(
    val worker: Worker,
    /** Non-null while someone else is acting as the worker. */
    val actor: Actor?,
    /** A test identity. */
    val test: Boolean,
    val deviceMode: DeviceMode,
    /** Null on an unenrolled device. */
    val deviceId: String?,
    val appCode: String,
    /** When the access token expires. */
    val expiresAt: Long,
    val idleExpiresAt: Long,
    val refreshExpiresAt: Long,
    val pinChangeRequired: Boolean,
    /**
     * The platform's id of the client the worker belongs to (the access token's `client_id` claim);
     * null when the token does not carry it.
     */
    val clientId: String? = null,
    /**
     * The client's identifier (the access token's `client_identifier` claim, e.g. `acme`); null when the
     * token does not carry it. For building addresses and showing a name only: the application's server
     * takes the client from the verified token, never from what the phone sends.
     */
    val clientIdentifier: String? = null,
    /**
     * How the login family was signed in (the access token's `amr` claim): `["pin"]`, `["badge","pin"]`, `["badge"]`,
     * `["pin","imp"]`, `["code","imp"]`, or `["hwk","uv"]` after [FieldSession.loginWithUnlockKey]. Empty when the token
     * does not carry it (a session stored by an older version of this library, until its next refresh).
     */
    val amr: List<String> = emptyList(),
    /**
     * What this session may do with unlock keys, from the platform's latest token answer (`unlockKeys`, spec 2.3): null
     * when the platform sent none (a platform older than unlock keys). Updated by every sign-in and refresh.
     */
    val unlockKeys: SessionUnlockKeys? = null,
    /** A shared device-pool account (the access token's `shared` claim). */
    val shared: Boolean = false,
)

/**
 * The token answer's `unlockKeys` (advisory: a registration checks everything again). [registerExpiresAt] is when this
 * session's window to register a key closes (device clock, for display; the library counts the window on the monotonic
 * clock); null when the answer carried no `registerExpiresIn`, and after the app restarts until the next refresh.
 */
data class SessionUnlockKeys(
    /** The client's policy has unlock keys on, the session is on its own enrolled PERSONAL device and is the worker's own. */
    val allowed: Boolean,
    /** The policy requires an attested key (Android with an attestation chain; never iOS). */
    val attestationRequired: Boolean,
    val registerExpiresAt: Long? = null,
)

/** Exactly one of [workerCode] / [badgeToken]. The PIN is passed through: never stored, never logged. */
data class LoginCredentials(
    val workerCode: String? = null,
    val badgeToken: String? = null,
    val pin: String? = null,
    val clientIdentifier: String? = null,
) {
    override fun toString(): String = "LoginCredentials(workerCode=$workerCode, badgeToken=***, pin=***)"
}

/** Exactly one of [workerCode] / [workerId]; [pin] is the supervisor's. */
data class ActAsTarget(
    val workerCode: String? = null,
    val workerId: String? = null,
    val pin: String,
) {
    override fun toString(): String = "ActAsTarget(workerCode=$workerCode, workerId=$workerId, pin=***)"
}

enum class LogoutScope(internal val wire: String) {
    SESSION("session"),
    DEVICE_ALL("device-all"),
}

sealed class FieldState {
    object SignedOut : FieldState()
    data class SignedIn(val session: Session) : FieldState()
    /** Signed in, but the app UI must call [FieldSession.unlock]. Tokens and headers still work. */
    data class Locked(val session: Session) : FieldState()
}

sealed class FieldEvent {
    /** [session] is null on sign-out. */
    data class SessionChanged(val session: Session?) : FieldEvent()
    /** [reason] is "logout", "invalid_token" or a platform code (INVALID_GRANT, SESSION_EXPIRED, DEVICE_REVOKED, ...). */
    data class SessionEnded(val reason: String) : FieldEvent()
    data class PinChangeRequired(val session: Session) : FieldEvent()
    data class ExpiryWarning(val remaining: Duration) : FieldEvent()
    /** The app lock engaged (see [UnlockPolicy]). */
    data class Locked(val session: Session) : FieldEvent()
    /** The worker is locked out of sign-in. [retryAfterSeconds] is null for a hard lock. */
    data class WorkerLocked(val hard: Boolean, val retryAfterSeconds: Int?) : FieldEvent()
    /** The phone's unlock key was registered ([key]) or forgotten (null: disabled, revoked, invalidated, policy off). */
    data class UnlockKeyChanged(val key: UnlockKeyInfo?) : FieldEvent()
}

fun interface FieldListener {
    fun onEvent(event: FieldEvent)
}

/**
 * Every failure of the library. [code] is a platform code (INVALID_CREDENTIALS, INVALID_GRANT, SESSION_EXPIRED,
 * DEVICE_REVOKED, ...), a lower-case DPoP code (invalid_token, use_dpop_nonce, invalid_dpop_proof), or one of the
 * library's own (NETWORK, NOT_ENROLLED, IMPERSONATING, ...). An [IOException] so OkHttp interceptors can throw it.
 * The message never contains a PIN or a refresh token.
 */
class FieldAuthException(
    val code: String,
    message: String? = null,
    val status: Int? = null,
    val retryAfterSeconds: Int? = null,
    val violations: List<String> = emptyList(),
) : IOException(message ?: code) {
    /**
     * True for 403 `PIN_RESET_REQUIRED` (from login and actAs): the worker's PIN was set under an app key that has
     * since been removed. Not a wrong PIN; retrying cannot help. Show "Ask your supervisor to reset your PIN". The
     * device stays enrolled, no [FieldEvent.WorkerLocked] is raised and no session ends.
     */
    val isPinResetRequired: Boolean get() = code == PIN_RESET_REQUIRED

    companion object {
        const val PIN_RESET_REQUIRED = "PIN_RESET_REQUIRED"
    }
}

/** The platform codes that end the local session. */
internal val SESSION_ENDING: Set<String> = setOf(
    "INVALID_GRANT", "SESSION_EXPIRED", "DEVICE_REVOKED", "DEVICE_SUSPENDED", "UNKNOWN_DEVICE", "NO_APP_ACCESS",
)
