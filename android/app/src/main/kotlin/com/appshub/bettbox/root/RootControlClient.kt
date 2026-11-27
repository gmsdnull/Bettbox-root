package com.appshub.bettbox.root

import android.content.Context
import android.os.Looper
import android.os.SystemClock
import android.util.AtomicFile
import org.json.JSONObject
import org.json.JSONTokener
import java.io.File
import java.io.IOException
import java.io.InputStream
import java.net.InetSocketAddress
import java.net.Socket
import java.nio.ByteBuffer
import java.nio.charset.CodingErrorAction
import java.security.MessageDigest
import java.security.SecureRandom
import java.util.concurrent.ScheduledThreadPoolExecutor
import java.util.concurrent.TimeUnit
import javax.crypto.Mac
import javax.crypto.spec.SecretKeySpec

/** The existing parameterless shortcut operations; notification reads never mutate runtime state. */
internal enum class RootCommand(val method: String) { STATUS("status"), START("start"), STOP("stop") }

internal data class RootShortcutStatus(
    val coreReady: Boolean,
    val networkReady: Boolean,
    val desiredRunning: Boolean,
    val runningSince: Long,
    val profileName: String = "",
    val smartStopped: Boolean = false,
    val dozeSuspended: Boolean = false,
    val networkMode: String = "",
) {
    val connected: Boolean get() = coreReady && runningSince > 0 && (networkReady || networkMode == "explicit")
    val shouldStop: Boolean get() = coreReady || networkReady || desiredRunning || runningSince > 0
}

internal data class RootTrafficSnapshot(val up: Long, val down: Long)

/** One authenticated request per socket; never pairs, retries, or starts a service. */
internal object RootControlClient {
    private const val MAX_FRAME = 256 * 1024
    private val hex64 = Regex("^[0-9a-f]{64}$")
    private val random = SecureRandom()
    private val watchdog = ScheduledThreadPoolExecutor(1) { task ->
        Thread(task, "bettbox-root-deadline").apply { isDaemon = true }
    }.apply { removeOnCancelPolicy = true }

    fun request(
        context: Context,
        command: RootCommand,
        deadline: Long,
        admitted: () -> Boolean,
    ): RootShortcutStatus {
        val status = exchange(context, command.method, deadline, admitted) as? JSONObject ?: fail()
        fun flag(name: String): Boolean = status.opt(name) as? Boolean ?: fail()
        fun optionalFlag(name: String): Boolean = if (status.has(name)) flag(name) else false
        if (!flag("controlAlive")) fail()
        val runningSince = nonNegativeLong(status.opt("runningSince"))
        val profileName = if (status.has("profileName")) status.opt("profileName") as? String ?: fail() else ""
        val networkMode = if (status.has("networkMode")) status.opt("networkMode") as? String ?: fail() else ""
        remaining(deadline)
        if (!admitted()) fail()
        return RootShortcutStatus(
            flag("coreReady"), flag("networkReady"), flag("desiredRunning"), runningSince,
            profileName.take(256), optionalFlag("smartStopped"), optionalFlag("dozeSuspended"),
            networkMode = networkMode,
        )
    }

    fun trafficSnapshot(
        context: Context,
        deadline: Long,
        admitted: () -> Boolean,
    ): RootTrafficSnapshot {
        // Actions return their JSON payload as a string inside the authenticated envelope.
        val data = exchange(context, "getTrafficSnapshot", deadline, admitted) as? String ?: fail()
        val snapshot = json(data)
        val now = snapshot.opt("now") as? JSONObject ?: fail()
        val total = snapshot.opt("total") as? JSONObject ?: fail()
        val up = nonNegativeLong(now.opt("up"))
        val down = nonNegativeLong(now.opt("down"))
        nonNegativeLong(total.opt("up"))
        nonNegativeLong(total.opt("down"))
        remaining(deadline)
        if (!admitted()) fail()
        return RootTrafficSnapshot(up, down)
    }

    private fun nonNegativeLong(value: Any?): Long {
        if (value !is Int && value !is Long) fail()
        return (value as Number).toLong().takeIf { it >= 0 } ?: fail()
    }

    private fun exchange(
        context: Context,
        method: String,
        deadline: Long,
        admitted: () -> Boolean,
    ): Any {
        check(Looper.myLooper() != Looper.getMainLooper())
        if (!admitted()) fail()
        remaining(deadline)
        // Read only the existing app-private AtomicFile, with a strict size cap.
        val token = AtomicFile(File(context.noBackupFilesDir, "bettbox_root_pairing"))
            .openRead().use { stream ->
                val bytes = ByteArray(65)
                var length = 0
                while (length < bytes.size) {
                    val count = stream.read(bytes, length, bytes.size - length)
                    if (count < 0) break
                    if (count == 0) fail()
                    length += count
                }
                if (length != 64) fail()
                String(bytes, 0, length, Charsets.US_ASCII).also { bytes.fill(0) }
            }
        if (!hex64.matches(token)) fail()
        val key = unhex(token)
        try {
            Socket().use { socket ->
                val expiry = watchdog.schedule(
                    Runnable { runCatching { socket.close() } },
                    remaining(deadline).toLong(),
                    TimeUnit.MILLISECONDS,
                )
                try {
                    socket.connect(InetSocketAddress("127.0.0.1", 17979), minOf(750, remaining(deadline)))
                    val input = socket.getInputStream()
                    val handshakeDeadline = minOf(deadline, SystemClock.elapsedRealtime() + 2000)
                    val clientNonce = ByteArray(32).also(random::nextBytes).toHex()
                    write(socket, JSONObject().put("protocolVersion", 1).put("nonce", clientNonce))
                    val hello = read(socket, input, 1024, handshakeDeadline)
                    only(hello, setOf("protocolVersion", "nonce", "proof"))
                    if (hello.opt("protocolVersion") != 1) fail()
                    val serverNonce = hello.opt("nonce") as? String ?: fail()
                    if (!hex64.matches(serverNonce)) fail()
                    fun mac(label: String, tail: String = ""): ByteArray =
                        Mac.getInstance("HmacSHA256").run {
                            init(SecretKeySpec(key, "HmacSHA256"))
                            doFinal("bettboxd/1/$label\n$clientNonce\n$serverNonce$tail".toByteArray(Charsets.UTF_8))
                        }
                    fun verify(proof: Any?, expected: ByteArray) {
                        if (proof !is String || !hex64.matches(proof) ||
                            !MessageDigest.isEqual(unhex(proof), expected)) fail()
                    }
                    verify(hello.opt("proof"), mac("server"))
                    // Recheck the mode generation after authentication, before any mutation.
                    if (!admitted()) fail()
                    remaining(deadline)
                    val request = JSONObject().put("method", method).put("data", JSONObject.NULL).toString()
                    write(socket, JSONObject().put("request", request).put("proof", mac("request", "\n$request").toHex()))
                    val envelope = read(socket, input, MAX_FRAME, deadline)
                    only(envelope, setOf("response", "proof"))
                    val response = envelope.opt("response") as? String ?: fail()
                    // A single-response exchange always starts at sequence 1.
                    verify(envelope.opt("proof"), mac("response", "\n1\n$response"))
                    val result = json(response)
                    only(result, setOf("ok", "data", "error", "event"))
                    if (result.opt("ok") != true || result.has("event") || result.has("error")) fail()
                    remaining(deadline)
                    if (!admitted()) fail()
                    return result.opt("data") ?: fail()
                } finally {
                    expiry.cancel(false)
                }
            }
        } finally {
            key.fill(0)
        }
    }

    private fun remaining(deadline: Long): Int {
        val value = deadline - SystemClock.elapsedRealtime()
        if (value <= 0) fail()
        return value.coerceAtMost(Int.MAX_VALUE.toLong()).toInt()
    }

    private fun read(socket: Socket, input: InputStream, max: Int, deadline: Long): JSONObject {
        fun exact(length: Int): ByteArray {
            val bytes = ByteArray(length)
            var offset = 0
            while (offset < length) {
                socket.soTimeout = remaining(deadline)
                val count = input.read(bytes, offset, length - offset)
                if (count <= 0) fail()
                offset += count
            }
            return bytes
        }
        val header = exact(4)
        var size = 0L
        for (index in header.indices) size = size or ((header[index].toLong() and 255) shl (8 * index))
        if (size !in 1..max.toLong()) fail()
        val decoder = Charsets.UTF_8.newDecoder()
            .onMalformedInput(CodingErrorAction.REPORT).onUnmappableCharacter(CodingErrorAction.REPORT)
        return json(decoder.decode(ByteBuffer.wrap(exact(size.toInt()))).toString())
    }

    private fun write(socket: Socket, value: JSONObject) {
        val bytes = value.toString().toByteArray(Charsets.UTF_8)
        if (bytes.isEmpty() || bytes.size > MAX_FRAME) fail()
        val header = ByteArray(4) { index -> (bytes.size ushr (index * 8)).toByte() }
        socket.getOutputStream().apply { write(header); write(bytes); flush() }
    }

    private fun json(value: String): JSONObject {
        val parser = JSONTokener(value)
        val result = parser.nextValue() as? JSONObject ?: fail()
        if (parser.nextClean() != '\u0000') fail()
        return result
    }

    private fun only(value: JSONObject, allowed: Set<String>) {
        val keys = value.keys()
        while (keys.hasNext()) if (keys.next() !in allowed) fail()
    }

    private fun unhex(value: String): ByteArray =
        ByteArray(value.length / 2) { index -> value.substring(index * 2, index * 2 + 2).toInt(16).toByte() }

    private fun ByteArray.toHex(): String = joinToString("") { "%02x".format(it.toInt() and 255) }

    // Never include frames, credentials, or daemon error messages in an exception.
    private fun fail(): Nothing = throw IOException("Root shortcut unavailable")
}
