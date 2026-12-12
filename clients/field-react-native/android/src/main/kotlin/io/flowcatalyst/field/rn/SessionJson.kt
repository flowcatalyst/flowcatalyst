package io.flowcatalyst.field.rn

import io.flowcatalyst.field.FieldAuthException
import io.flowcatalyst.field.FieldConfig
import io.flowcatalyst.field.UnlockPolicy
import io.flowcatalyst.field.DeviceInfo
import io.flowcatalyst.field.DeviceRecord
import io.flowcatalyst.field.Session
import io.flowcatalyst.field.LogoutScope
import io.flowcatalyst.field.FieldState
import io.flowcatalyst.field.FieldEvent
import io.flowcatalyst.field.LoginCredentials
import io.flowcatalyst.field.ActAsTarget
import io.flowcatalyst.field.UnlockKeyInfo
import io.flowcatalyst.field.UnlockKeyPrompt
import com.facebook.react.bridge.Arguments
import com.facebook.react.bridge.ReadableMap
import com.facebook.react.bridge.ReadableType
import com.facebook.react.bridge.WritableArray
import com.facebook.react.bridge.WritableMap
import kotlin.time.Duration
import kotlin.time.Duration.Companion.milliseconds

/** Conversions between the JS shapes (field-js Session etc.) and field-android's models. Nothing here logs. */
internal object SessionJson {

    fun session(s: Session): WritableMap = Arguments.createMap().apply {
        putMap("worker", Arguments.createMap().apply {
            putString("id", s.worker.id)
            putString("workerCode", s.worker.workerCode)
            putString("name", s.worker.name)
            if (s.worker.photoVersion == null) putNull("photoVersion") else putString("photoVersion", s.worker.photoVersion)
            putBoolean("canSetOwnPhoto", s.worker.canSetOwnPhoto)
        })
        val a = s.actor
        if (a == null) putNull("actor") else putMap("actor", Arguments.createMap().apply {
            putString("id", a.id)
            putString("type", a.type)
            putString("name", a.name)
        })
        putBoolean("test", s.test)
        putBoolean("shared", s.shared)
        putString("deviceMode", s.deviceMode.name)
        if (s.deviceId == null) putNull("deviceId") else putString("deviceId", s.deviceId)
        putString("appCode", s.appCode)
        putDouble("expiresAt", s.expiresAt.toDouble())
        putDouble("idleExpiresAt", s.idleExpiresAt.toDouble())
        putDouble("refreshExpiresAt", s.refreshExpiresAt.toDouble())
        putBoolean("pinChangeRequired", s.pinChangeRequired)
        if (s.clientId == null) putNull("clientId") else putString("clientId", s.clientId)
        if (s.clientIdentifier == null) putNull("clientIdentifier") else putString("clientIdentifier", s.clientIdentifier)
        putArray("amr", array(s.amr))
        val k = s.unlockKeys
        if (k == null) putNull("unlockKeys") else putMap("unlockKeys", Arguments.createMap().apply {
            putBoolean("allowed", k.allowed)
            putBoolean("attestationRequired", k.attestationRequired)
            val at = k.registerExpiresAt
            if (at == null) putNull("registerExpiresAt") else putDouble("registerExpiresAt", at.toDouble())
        })
    }

    /** UnlockKeyInfo: times as ms numbers, pinRequiredBy null when there is none. */
    fun unlockKey(k: UnlockKeyInfo): WritableMap = Arguments.createMap().apply {
        putString("unlockKeyId", k.unlockKeyId)
        putString("workerId", k.workerId)
        putString("workerCode", k.workerCode)
        putString("workerName", k.workerName)
        putString("deviceId", k.deviceId)
        putDouble("createdAt", k.createdAt.toDouble())
        val by = k.pinRequiredBy
        if (by == null) putNull("pinRequiredBy") else putDouble("pinRequiredBy", by.toDouble())
        putString("attestationVerdict", k.attestationVerdict)
    }

    /** `{ key: UnlockKeyInfo | null }`. */
    fun unlockKeyOrNull(k: UnlockKeyInfo?): WritableMap = Arguments.createMap().also {
        if (k == null) it.putNull("key") else it.putMap("key", unlockKey(k))
    }

    /** `{ title, cancel, subtitle? }`; title and cancel are required (BiometricPrompt needs its button text). */
    fun unlockKeyPrompt(m: ReadableMap): UnlockKeyPrompt = UnlockKeyPrompt(
        title = m.str("title")?.takeIf { it.isNotBlank() } ?: throw FieldAuthException("INVALID_REQUEST", "the prompt needs a title"),
        cancel = m.str("cancel")?.takeIf { it.isNotBlank() } ?: throw FieldAuthException("INVALID_REQUEST", "the prompt needs a cancel label"),
        subtitle = m.str("subtitle"),
    )

    /** `{ photo: null }` or `{ photo: { bytes: base64url | null, contentType, version, notModified } }`. */
    fun photo(p: io.flowcatalyst.field.WorkerPhoto?, encode: (ByteArray) -> String): WritableMap = Arguments.createMap().apply {
        if (p == null) {
            putNull("photo")
            return@apply
        }
        putMap("photo", Arguments.createMap().apply {
            val b = p.bytes
            if (b == null) putNull("bytes") else putString("bytes", encode(b))
            if (p.contentType == null) putNull("contentType") else putString("contentType", p.contentType)
            if (p.version == null) putNull("version") else putString("version", p.version)
            putBoolean("notModified", p.notModified)
        })
    }

    fun sessionOrNull(s: Session?): WritableMap? = s?.let { session(it) }

    fun device(d: DeviceRecord): WritableMap = Arguments.createMap().apply {
        putString("deviceId", d.deviceId)
        putString("mode", d.mode)
        putString("clientId", d.clientId)
        putArray("appCodes", Arguments.createArray().also { arr -> d.appCodes.forEach { arr.pushString(it) } })
        putString("platformUrl", d.platformUrl)
    }

    fun state(st: FieldState, device: DeviceRecord? = null): WritableMap = Arguments.createMap().apply {
        when (st) {
            is FieldState.SignedOut -> { putString("state", "SignedOut"); putNull("session") }
            is FieldState.SignedIn -> { putString("state", "SignedIn"); putMap("session", session(st.session)) }
            is FieldState.Locked -> { putString("state", "Locked"); putMap("session", session(st.session)) }
        }
        if (device == null) putNull("device") else putMap("device", device(device))
    }

    fun headers(h: Map<String, String>): WritableMap = Arguments.createMap().also { m ->
        h.forEach { (k, v) -> m.putString(k, v) }
    }

    fun event(e: FieldEvent): Pair<String, WritableMap> = when (e) {
        is FieldEvent.SessionChanged -> "SessionChanged" to Arguments.createMap().also {
            val s = sessionOrNull(e.session)
            if (s == null) it.putNull("session") else it.putMap("session", s)
        }
        is FieldEvent.SessionEnded -> "SessionEnded" to Arguments.createMap().also { it.putString("reason", e.reason) }
        is FieldEvent.PinChangeRequired -> "PinChangeRequired" to Arguments.createMap().also { it.putMap("session", session(e.session)) }
        is FieldEvent.ExpiryWarning -> "ExpiryWarning" to Arguments.createMap().also {
            it.putDouble("remainingMs", e.remaining.inWholeMilliseconds.toDouble())
        }
        is FieldEvent.Locked -> "Locked" to Arguments.createMap().also { it.putMap("session", session(e.session)) }
        is FieldEvent.WorkerLocked -> "WorkerLocked" to Arguments.createMap().also {
            it.putBoolean("hard", e.hard)
            e.retryAfterSeconds?.let { s -> it.putInt("retryAfterSeconds", s) }
        }
        is FieldEvent.UnlockKeyChanged -> "UnlockKeyChanged" to unlockKeyOrNull(e.key)
    }

    // ── JS -> Kotlin ─────────────────────────────────────────────────────

    private fun ReadableMap.str(k: String): String? =
        if (hasKey(k) && !isNull(k) && getType(k) == ReadableType.String) getString(k) else null

    private fun ReadableMap.num(k: String): Double? =
        if (hasKey(k) && !isNull(k) && getType(k) == ReadableType.Number) getDouble(k) else null

    private fun ReadableMap.bool(k: String): Boolean? =
        if (hasKey(k) && !isNull(k) && getType(k) == ReadableType.Boolean) getBoolean(k) else null

    fun config(m: ReadableMap): FieldConfig {
        val platformUrl = m.str("platformUrl") ?: throw FieldAuthException("INVALID_REQUEST", "platformUrl is required")
        val appCode = m.str("appCode") ?: throw FieldAuthException("INVALID_REQUEST", "appCode is required")
        val unlock = if (m.hasKey("requireUnlock") && !m.isNull("requireUnlock")) {
            val u = m.getMap("requireUnlock")!!
            UnlockPolicy(
                afterColdStart = u.bool("afterColdStart") ?: false,
                afterBackground = u.num("afterBackgroundMs")?.let { it.toLong().milliseconds },
            )
        } else UnlockPolicy.NEVER
        val defaults = FieldConfig(platformUrl, appCode)
        val warnings: List<Duration> = if (m.hasKey("expiryWarningsMs") && !m.isNull("expiryWarningsMs")) {
            val a = m.getArray("expiryWarningsMs")!!
            (0 until a.size()).map { a.getDouble(it).toLong().milliseconds }
        } else defaults.expiryWarnings
        return FieldConfig(
            platformUrl = platformUrl,
            appCode = appCode,
            clientIdentifier = m.str("clientIdentifier"),
            requireUnlock = unlock,
            expiryWarnings = warnings,
            keepAliveLead = m.num("keepAliveLeadMs")?.let { it.toLong().milliseconds } ?: defaults.keepAliveLead,
            allowedPlatformOrigins = if (m.hasKey("allowedPlatformOrigins") && !m.isNull("allowedPlatformOrigins")) {
                val a = m.getArray("allowedPlatformOrigins")!!
                (0 until a.size()).mapNotNull { if (a.getType(it) == ReadableType.String) a.getString(it) else null }
            } else emptyList(),
        )
    }

    fun deviceInfo(m: ReadableMap): DeviceInfo {
        val d = DeviceInfo()
        return DeviceInfo(
            platform = m.str("platform") ?: d.platform,
            model = m.str("model") ?: d.model,
            label = m.str("label"),
        )
    }

    fun credentials(m: ReadableMap): LoginCredentials = LoginCredentials(
        workerCode = m.str("workerCode"),
        badgeToken = m.str("badgeToken"),
        pin = m.str("pin"),
        clientIdentifier = m.str("clientIdentifier"),
    )

    fun actAsTarget(m: ReadableMap): ActAsTarget = ActAsTarget(
        workerCode = m.str("workerCode"),
        workerId = m.str("workerId"),
        pin = m.str("pin") ?: throw FieldAuthException("INVALID_REQUEST", "the supervisor PIN is required"),
    )

    fun logoutScope(s: String): LogoutScope = when (s) {
        "session" -> LogoutScope.SESSION
        "device-all" -> LogoutScope.DEVICE_ALL
        else -> throw FieldAuthException("INVALID_REQUEST", "unknown logout scope")
    }

    fun array(l: List<String>): WritableArray = Arguments.createArray().also { a -> l.forEach { a.pushString(it) } }
}
