package com.appshub.bettbox.plugins

import android.content.Context
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.util.AtomicFile
import com.appshub.bettbox.BettboxApplication
import com.appshub.bettbox.GlobalState
import com.appshub.bettbox.root.RootShortcutControl
import com.appshub.bettbox.widget.HomeWidgets
import io.flutter.embedding.engine.plugins.FlutterPlugin
import io.flutter.plugin.common.MethodCall
import io.flutter.plugin.common.MethodChannel
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.launch
import java.io.ByteArrayOutputStream
import java.io.File
import java.io.FileNotFoundException
import java.io.IOException
import java.io.InputStream
import java.util.concurrent.Executors
import java.util.concurrent.FutureTask
import java.util.concurrent.TimeUnit
import java.util.concurrent.TimeoutException
import kotlin.concurrent.withLock

/** A native, durable VPN admission gate, independent of Flutter preferences. */
object AndroidBackendState {
    private const val PREFS = "bettbox_android_backend"
    private const val KEY = "mode"
    const val VPN = "vpn"
    const val ROOT = "root"

    fun read(context: Context = BettboxApplication.getAppContext()): String =
        context.getSharedPreferences(PREFS, Context.MODE_PRIVATE).getString(KEY, VPN) ?: VPN

    fun blocksVpn(context: Context = BettboxApplication.getAppContext()): Boolean =
        read(context) != VPN

    // Background/cold entrypoints must not touch the shared JNI core while
    // Dart is shutting it down or preparing a replacement backend.
    fun blocksColdStart(context: Context = BettboxApplication.getAppContext()): Boolean =
        blocksVpn(context) || RootShortcutControl.isBackendSwitching

    fun write(context: Context, mode: String): Boolean = GlobalState.runLock.withLock {
        val prefs = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)
        val previous = prefs.getString(KEY, VPN) ?: VPN
        if (!prefs.edit().putString(KEY, mode).commit()) {
            prefs.edit().putString(KEY, previous).commit()
            return@withLock false
        }
        if (mode == ROOT) GlobalState.getCurrentAppPlugin()?.cancelPendingVpnPermission()
        true
    }
}

/** Registered only on the UI engine. Root is requested only by explicit user actions. */
class AndroidBackendPlugin : FlutterPlugin, MethodChannel.MethodCallHandler {
    private lateinit var context: Context
    private lateinit var channel: MethodChannel
    private val worker = Executors.newSingleThreadExecutor()
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val handler = Handler(Looper.getMainLooper())

    override fun onAttachedToEngine(binding: FlutterPlugin.FlutterPluginBinding) {
        context = binding.applicationContext
        channel = MethodChannel(binding.binaryMessenger, "bettbox/android_backend")
        channel.setMethodCallHandler(this)
    }

    override fun onDetachedFromEngine(binding: FlutterPlugin.FlutterPluginBinding) {
        channel.setMethodCallHandler(null)
        RootShortcutControl.endBackendSwitch()
        worker.shutdownNow()
        scope.cancel()
    }

    override fun onMethodCall(call: MethodCall, result: MethodChannel.Result) {
        when (call.method) {
            "getMode" -> result.success(if (AndroidBackendState.blocksVpn(context)) "root" else "vpn")
            "beginBackendSwitch" -> {
                if (RootShortcutControl.beginBackendSwitch(context)) result.success(null)
                else result.error("root_shortcut_busy", "Root 快捷操作尚未确认，请稍后再切换连接方式。", null)
            }
            "endBackendSwitch" -> {
                RootShortcutControl.endBackendSwitch()
                result.success(null)
            }
            "setMode" -> {
                val mode = call.arguments as? String
                if (mode != AndroidBackendState.ROOT && mode != AndroidBackendState.VPN) {
                    result.error("invalid_mode", "Android 连接模式无效。", null)
                    return
                }
                if (!AndroidBackendState.write(context, mode)) {
                    result.error("mode_cache_error", "无法保存 Android 连接模式。", null)
                    return
                }
                GlobalState.requestTileUpdate()
                HomeWidgets.refreshAll(context)
                result.success(null)
            }
            "quiesceVpn" -> {
                scope.launch {
                    if (!AndroidBackendState.blocksVpn(context)) {
                        result.error("vpn_enabled", "切换连接方式前必须先禁用 VPN。", null)
                        return@launch
                    }
                    val stopped = runCatching { VpnPlugin.quiesceForRoot() }.getOrDefault(false)
                    if (stopped) result.success(null)
                    else result.error("vpn_not_stopped", "无法确认 VPN 已停止。", null)
                }
            }
            "cachedToken" -> runWorker(result) { readToken() }
            "pair" -> runWorker(result) {
                saveToken(pairWithAppRuntime())
                null
            }
            "rootRuntimeInfo" -> runWorker(result) { runtimeInfo().toMap() }
            "installRootRuntime" -> runWorker(result) { installRootRuntime().toMap() }
            "uninstallRootRuntime" -> runWorker(result) { uninstallRootRuntime().toMap() }
            else -> result.notImplemented()
        }
    }

    private fun tokenFile() = AtomicFile(File(context.noBackupFilesDir, "bettbox_root_pairing"))

    private fun readToken(): String? {
        val bytes = try {
            tokenFile().readFully()
        } catch (_: FileNotFoundException) {
            return null
        }
        return String(bytes, Charsets.US_ASCII).takeIf(TOKEN::matches)
    }

    private fun saveToken(token: String) {
        val cache = tokenFile()
        val output = cache.startWrite()
        try {
            output.write(token.toByteArray(Charsets.US_ASCII))
            cache.finishWrite(output)
        } catch (error: IOException) {
            cache.failWrite(output)
            throw error
        }
    }

    private fun clearToken() {
        tokenFile().delete()
    }

    private fun runWorker(result: MethodChannel.Result, action: () -> Any?) {
        worker.execute {
            try {
                val value = action()
                handler.post { result.success(value) }
            } catch (error: RootOperationError) {
                handler.post { result.error(error.code, error.message, null) }
            } catch (_: Exception) {
                handler.post { result.error("root_storage_error", "无法访问 Bettbox Root 管理数据。", null) }
            }
        }
    }

    private fun appRootCommand(command: String, timeoutMs: Long): Pair<Int, String> {
        val result = runRoot(command, timeoutMs)
        return result.exitCode to result.stdout
    }

    private fun pairWithAppRuntime(): String = try {
        AppRootRuntime.pair(context, ::appRootCommand)
    } catch (error: RootRuntimeException) {
        throw RootOperationError(error.code, error.message ?: "Bettbox App Root 配对失败。")
    }

    private fun installRootRuntime(): RuntimeInfo {
        try {
            val (_, token) = AppRootRuntime.install(context, ::appRootCommand)
            saveToken(token)
        } catch (error: RootRuntimeException) {
            throw RootOperationError(error.code, error.message ?: "Bettbox App Root 安装失败。")
        }
        return runtimeInfo()
    }

    private fun uninstallRootRuntime(): RuntimeInfo {
        try {
            AppRootRuntime.uninstall(context, ::appRootCommand)
        } catch (error: RootRuntimeException) {
            throw RootOperationError(error.code, error.message ?: "Bettbox App Root 卸载失败。")
        }
        clearToken()
        if (!AndroidBackendState.write(context, AndroidBackendState.VPN)) {
            throw RootOperationError("mode_cache_error", "App Root 服务已卸载，但未能自动恢复 Android VPN 模式。")
        }
        GlobalState.requestTileUpdate()
        HomeWidgets.refreshAll(context)
        return runtimeInfo()
    }

    private fun runtimeInfo(): RuntimeInfo {
        val state = AppRootRuntime.inspect(context, ::appRootCommand)
        return RuntimeInfo(
            payloadAvailable = state.payloadAvailable,
            bundledVersion = state.version,
            installed = state.installed,
            installedVersion = state.installedVersion,
            manager = if (state.payloadAvailable || state.installed) "App Root" else "",
            serviceStarted = state.serviceStarted,
        )
    }

    private fun runRoot(command: String, timeoutMs: Long): CommandResult {
        val child = try {
            ProcessBuilder("su", "-c", command).start()
        } catch (_: IOException) {
            throw RootOperationError("root_denied", "Root 不可用，请确认设备已获得 Root 权限并为 Bettbox 授权。")
        }
        val deadline = SystemClock.elapsedRealtime() + timeoutMs
        val stdout = drain(child.inputStream)
        val stderr = drain(child.errorStream)
        try {
            child.outputStream.close()
            val exit = waitFor(child, deadline)
            return CommandResult(
                exit,
                stdout.get(remaining(deadline), TimeUnit.MILLISECONDS),
                stderr.get(remaining(deadline), TimeUnit.MILLISECONDS),
            )
        } catch (_: TimeoutException) {
            throw RootOperationError("root_timeout", "Root 操作超时，请确认已为 Bettbox 开启 Root 权限后重试。")
        } finally {
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) child.destroyForcibly() else child.destroy()
            stdout.cancel(true)
            stderr.cancel(true)
        }
    }

    private fun waitFor(child: Process, deadline: Long): Int {
        while (true) {
            try {
                return child.exitValue()
            } catch (_: IllegalThreadStateException) {
                Thread.sleep(remaining(deadline).coerceAtMost(40L))
            }
        }
    }

    private fun remaining(deadline: Long): Long =
        (deadline - SystemClock.elapsedRealtime()).takeIf { it > 0 } ?: throw TimeoutException()

    private fun drain(stream: InputStream): FutureTask<String> {
        val task = FutureTask {
            stream.use { input ->
                val kept = ByteArrayOutputStream()
                val buffer = ByteArray(1024)
                while (true) {
                    val length = input.read(buffer)
                    if (length < 0) break
                    val retain = minOf(length, MAX_OUTPUT_BYTES - kept.size())
                    if (retain > 0) kept.write(buffer, 0, retain)
                }
                kept.toString("UTF-8")
            }
        }
        Thread(task, "bettbox-root-output").apply { isDaemon = true; start() }
        return task
    }

    private data class CommandResult(val exitCode: Int, val stdout: String, val stderr: String)

    private data class RuntimeInfo(
        val payloadAvailable: Boolean,
        val bundledVersion: String,
        val installed: Boolean,
        val installedVersion: String,
        val manager: String,
        val serviceStarted: Boolean,
    ) {
        fun toMap(): Map<String, Any> = mapOf(
            "payloadAvailable" to payloadAvailable,
            "bundledVersion" to bundledVersion,
            "installed" to installed,
            "installedVersion" to installedVersion,
            "manager" to manager,
            "serviceStarted" to serviceStarted,
        )
    }

    private class RootOperationError(val code: String, message: String) : Exception(message)

    companion object {
        private const val MAX_OUTPUT_BYTES = 65_536
        private val TOKEN = Regex("[0-9a-f]{64}")
    }
}
