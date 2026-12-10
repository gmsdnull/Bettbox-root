package com.appshub.bettbox.root

import android.content.Context
import android.content.SharedPreferences
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.widget.Toast
import com.appshub.bettbox.RunState
import com.appshub.bettbox.plugins.AndroidBackendState
import com.appshub.bettbox.services.BettboxService
import com.appshub.bettbox.widget.HomeWidgets
import kotlinx.coroutines.flow.MutableStateFlow
import kotlinx.coroutines.flow.asStateFlow
import java.util.concurrent.Executors
import java.util.concurrent.atomic.AtomicLong

internal data class RootShortcutState(
    val status: RootShortcutStatus? = null,
    val pending: Boolean = false,
    val unavailable: Boolean = false,
) {
    val runState: RunState get() = when {
        pending -> RunState.PENDING
        status == null -> RunState.PENDING
        status.connected -> RunState.START
        status.desiredRunning -> RunState.START
        else -> RunState.STOP
    }
    val label: String get() = when {
        pending -> "Root · 处理中"
        unavailable -> "Root · 状态待确认"
        status == null -> "Root · 状态未确认"
        status.desiredRunning && status.smartStopped -> "Root · 智能暂停"
        status.desiredRunning && status.dozeSuspended -> "Root · 休眠暂停"
        status.connected -> "Root · 已连接"
        status.shouldStop -> "Root · 网络未就绪"
        else -> "Root · 已停止"
    }
}

/** Shared native shortcut lane. No Flutter engine, VPN API, shell, or pairing writes. */
internal object RootShortcutControl {
    enum class Action { START, STOP, TOGGLE }

    private const val BACKEND_PREFS = "bettbox_android_backend"
    private const val MODE_KEY = "mode"
    private const val TIMEOUT_MS = 7000L
    private val main = Handler(Looper.getMainLooper())
    private val worker = Executors.newSingleThreadExecutor { task ->
        Thread(task, "bettbox-root-shortcut").apply { isDaemon = true }
    }
    private val generation = AtomicLong()
    private val mutableState = MutableStateFlow(RootShortcutState())
    val state = mutableState.asStateFlow()
    private var preferences: SharedPreferences? = null
    private var modeListener: SharedPreferences.OnSharedPreferenceChangeListener? = null
    // Accessed on the main looper only: at most one request, without a request queue.
    private var busy = false
    @Volatile
    private var switchingBackend = false
    private var mutationUnconfirmed = false

    val isBackendSwitching: Boolean get() = switchingBackend

    // Called on the platform channel's main looper before the Dart handoff.
    // Reject rather than race a shortcut whose server-side result is unknown.
    fun beginBackendSwitch(context: Context): Boolean {
        check(Looper.myLooper() == Looper.getMainLooper())
        observe(context)
        if (busy || switchingBackend) return false
        if (mutationUnconfirmed) {
            refresh(context)
            return false
        }
        switchingBackend = true
        generation.incrementAndGet()
        return true
    }

    fun endBackendSwitch() {
        check(Looper.myLooper() == Looper.getMainLooper())
        switchingBackend = false
    }

    fun isRoot(context: Context): Boolean = AndroidBackendState.read(context) == AndroidBackendState.ROOT

    @Synchronized
    private fun observe(context: Context) {
        if (preferences != null) return
        val app = context.applicationContext
        val prefs = app.getSharedPreferences(BACKEND_PREFS, Context.MODE_PRIVATE)
        val listener = SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
            if (key == MODE_KEY) {
                generation.incrementAndGet()
                mutableState.value = RootShortcutState()
                main.post { HomeWidgets.refreshAll(app) }
            }
        }
        preferences = prefs
        modeListener = listener // Keep a strong reference for the process lifetime.
        prefs.registerOnSharedPreferenceChangeListener(listener)
    }

    fun snapshot(context: Context): RootShortcutState {
        observe(context)
        return if (isRoot(context)) mutableState.value else RootShortcutState()
    }

    fun refresh(context: Context, finished: () -> Unit = {}) = submit(context, null, finished)

    fun perform(context: Context, action: Action, finished: () -> Unit = {}) =
        submit(context, action, finished)

    private fun submit(context: Context, action: Action?, finished: () -> Unit) {
        val app = context.applicationContext
        if (Looper.myLooper() != Looper.getMainLooper()) {
            main.post { submit(app, action, finished) }
            return
        }
        observe(app)
        if (!isRoot(app) || switchingBackend) {
            finished()
            return
        }
        if (busy) {
            if (action != null) Toast.makeText(app, "正在处理 Root 请求，请稍后再试。", Toast.LENGTH_SHORT).show()
            finished()
            return
        }
        busy = true
        val ticket = generation.get()
        val deadline = SystemClock.elapsedRealtime() + TIMEOUT_MS
        val previous = mutableState.value.status
        mutableState.value = RootShortcutState(status = previous, pending = true)
        HomeWidgets.refreshAll(app, refreshRoot = false)
        worker.execute {
            val admitted = { generation.get() == ticket && isRoot(app) }
            val status = try {
                val command = when (action) {
                    null -> RootCommand.STATUS
                    Action.START -> RootCommand.START
                    Action.STOP -> RootCommand.STOP
                    Action.TOGGLE -> {
                        val current = RootControlClient.request(app, RootCommand.STATUS, deadline, admitted)
                        if (current.shouldStop) RootCommand.STOP else RootCommand.START
                    }
                }
                RootControlClient.request(app, command, deadline, admitted)
            } catch (_: Exception) {
                // Do not log exceptions: parser and storage errors may contain private data.
                null
            }
            main.post {
                busy = false
                try {
                    if (status != null) mutationUnconfirmed = false
                    else if (action != null) mutationUnconfirmed = true
                    if (admitted()) {
                        mutableState.value = RootShortcutState(status ?: previous, unavailable = status == null)
                        if (status != null) {
                            runCatching { BettboxService.syncRootStatus(app, status, allowStart = action != null) }
                                .onFailure {
                                    if (action != null && status.desiredRunning) {
                                        Toast.makeText(app, "Root 已运行，但系统暂未允许显示前台通知，请打开 App。", Toast.LENGTH_LONG).show()
                                    }
                                }
                        }
                        HomeWidgets.refreshAll(app, refreshRoot = false)
                        if (action != null && status == null) {
                            Toast.makeText(
                                app,
                                "Root 请求未确认，请打开 App 检查服务安装、配对和配置。",
                                Toast.LENGTH_LONG,
                            ).show()
                        }
                    } else if (isRoot(app)) {
                        // A Root -> VPN -> Root transition must not reuse the old reply.
                        refresh(app)
                    }
                } finally {
                    finished()
                }
            }
        }
    }
}
