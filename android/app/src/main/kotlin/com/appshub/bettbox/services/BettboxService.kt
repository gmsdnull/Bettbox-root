package com.appshub.bettbox.services

import android.annotation.SuppressLint
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.content.SharedPreferences
import android.content.pm.ServiceInfo
import android.os.Binder
import android.os.Build
import android.os.IBinder
import android.os.Looper
import android.os.PowerManager
import android.os.SystemClock
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import com.appshub.bettbox.GlobalState
import com.appshub.bettbox.RunState
import com.appshub.bettbox.R
import com.appshub.bettbox.core.Core
import com.appshub.bettbox.models.VpnOptions
import com.appshub.bettbox.plugins.AndroidBackendState
import com.appshub.bettbox.plugins.VpnPlugin
import com.appshub.bettbox.root.RootCommand
import com.appshub.bettbox.root.RootControlClient
import com.appshub.bettbox.root.RootNotificationOptions
import com.appshub.bettbox.root.RootNotificationPreferences
import com.appshub.bettbox.root.RootShortcutStatus
import kotlinx.coroutines.CancellationException
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.channels.Channel
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext
import kotlinx.coroutines.withTimeoutOrNull
import java.util.Locale
import java.util.concurrent.atomic.AtomicLong

class BettboxService : Service(), BaseServiceInterface {
    companion object {
        private const val ACTION_ROOT_RUNTIME = "com.appshub.bettbox.ROOT_RUNTIME"
        private const val BACKEND_PREFS = "bettbox_android_backend"
        private const val MODE_KEY = "mode"
        private var instance: BettboxService? = null
        private var rootStartPending = false

        private fun isRoot(context: Context) = AndroidBackendState.read(context) == AndroidBackendState.ROOT
        private fun rootService() = instance?.takeIf { it.rootRuntime && !it.closing }

        fun setRootRuntimeState(
            context: Context,
            active: Boolean,
            profileName: String,
            smartStopped: Boolean,
            highPriorityNotification: Boolean? = null,
            networkSpeedNotification: Boolean? = null,
        ) {
            check(Looper.myLooper() == Looper.getMainLooper())
            RootNotificationPreferences.update(context, highPriorityNotification, networkSpeedNotification)
            if (!isRoot(context)) return
            val service = rootService()
            if (service != null) {
                service.reloadRootOptions()
                // Flutter state is a hint. Only authenticated desiredRunning=false
                // may remove a Root notification, including after an IPC failure.
                service.rootWakeups.trySend(Unit)
                return
            }
            if (!active) return
            RootNotificationPreferences.setRequested(context, true, profileName)
            if (rootStartPending) return
            GlobalState.getCurrentAppPlugin()?.requestNotificationsPermission()
            rootStartPending = true
            try {
                ContextCompat.startForegroundService(
                    context,
                    Intent(context, BettboxService::class.java)
                        .setAction(ACTION_ROOT_RUNTIME)
                        .putExtra("profileName", profileName)
                        .putExtra("smartStopped", smartStopped),
                )
            } catch (error: Exception) {
                rootStartPending = false
                throw error
            }
        }

        fun updateRootSpeed(context: Context, profileName: String, speedInfo: String) {
            check(Looper.myLooper() == Looper.getMainLooper())
            if (!isRoot(context)) return
            val service = rootService() ?: return
            if (!service.rootOptions.networkSpeed || service.rootStatus?.connected != true ||
                service.rootStatus?.smartStopped == true || service.rootStatus?.dozeSuspended == true) return
            service.pendingSpeedProfile = profileName.take(256)
            service.pendingSpeedInfo = speedInfo.take(512)
            service.renderRootNotification()
        }

        fun refreshRootNotification(context: Context) {
            check(Looper.myLooper() == Looper.getMainLooper())
            if (!isRoot(context)) return
            rootService()?.let {
                it.reloadRootOptions()
                it.rootWakeups.trySend(Unit)
            }
        }

        fun restoreRootNotification(context: Context) {
            RootNotificationPreferences.update(context, networkSpeed = false)
            refreshRootNotification(context)
        }

        fun setRootNotificationPriority(context: Context, enabled: Boolean) {
            RootNotificationPreferences.update(context, highPriority = enabled)
            refreshRootNotification(context)
        }

        /** Shortcut replies already passed the client's HMAC/deadline/generation checks. */
        internal fun syncRootStatus(context: Context, status: RootShortcutStatus, allowStart: Boolean = true) {
            check(Looper.myLooper() == Looper.getMainLooper())
            if (!isRoot(context)) return
            val service = rootService()
            if (!status.desiredRunning) {
                RootNotificationPreferences.setRequested(context, false)
                service?.stop()
                if (service == null && rootStartPending) {
                    context.stopService(Intent(context, BettboxService::class.java))
                    rootStartPending = false
                }
                return
            }
            if (service == null) {
                if (allowStart) setRootRuntimeState(context, true, status.profileName, status.smartStopped)
            } else {
                // Reject any older status/traffic request still in flight.
                service.rootGeneration.incrementAndGet()
                service.rootPollJob?.cancel()
                service.rootPollJob = null
                service.applyRootStatus(status)
                service.startRootPolling()
            }
        }
    }

    @Volatile private var cachedBuilder: NotificationCompat.Builder? = null
    private var builderState: Pair<Boolean, Boolean>? = null
    private val binder = LocalBinder()
    @Volatile private var hasStartedForeground = false
    @Volatile private var closing = false
    private var rootRuntime = false
    private val scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
    private val rootGeneration = AtomicLong()
    private val rootWakeups = Channel<Unit>(Channel.CONFLATED)
    private var rootPollJob: Job? = null
    private var rootStatus: RootShortcutStatus? = null
    private var rootUnavailable = false
    private var rootOptions = RootNotificationOptions(false, false)
    private val backendPreferences by lazy { getSharedPreferences(BACKEND_PREFS, Context.MODE_PRIVATE) }
    private var modeListener: SharedPreferences.OnSharedPreferenceChangeListener? = null
    private val fairMemoryHelper = FairMemoryHelper("BettboxService")
    private var screenReceiver: BroadcastReceiver? = null
    @Volatile private var lastNotificationText: String? = null
    @Volatile private var pendingSpeedProfile: String? = null
    @Volatile private var pendingSpeedInfo: String? = null

    override fun onCreate() {
        super.onCreate()
        rootRuntime = isRoot(this)
        instance = this
        modeListener = SharedPreferences.OnSharedPreferenceChangeListener { _, key ->
            if (key == MODE_KEY) {
                rootGeneration.incrementAndGet()
                scope.launch {
                    if (rootRuntime != isRoot(this@BettboxService)) stop()
                }
            }
        }.also { backendPreferences.registerOnSharedPreferenceChangeListener(it) }
        screenReceiver = object : BroadcastReceiver() {
            override fun onReceive(context: Context?, intent: Intent?) {
                if (closing) return
                if (rootRuntime) {
                    clearPendingSpeed()
                    renderRootNotification()
                    rootWakeups.trySend(Unit)
                    return
                }
                if (AndroidBackendState.blocksVpn(this@BettboxService)) return
                when (intent?.action) {
                    Intent.ACTION_SCREEN_OFF -> {
                        VpnPlugin.notifyScreenStateChanged(false)
                        VpnPlugin.updateSpeedTicker(false)
                        return
                    }
                    Intent.ACTION_SCREEN_ON -> {
                        VpnPlugin.notifyScreenStateChanged(true)
                        VpnPlugin.updateSpeedTicker(true)
                    }
                }
                if (GlobalState.currentRunState != RunState.START && !GlobalState.isSmartStopped) return
                lastNotificationText = null
                resetNotificationBuilder()
                scope.launch { startForeground() }
            }
        }
        val filter = IntentFilter().apply {
            addAction(Intent.ACTION_USER_PRESENT)
            addAction(Intent.ACTION_SCREEN_ON)
            addAction(Intent.ACTION_SCREEN_OFF)
        }
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            registerReceiver(screenReceiver, filter, Context.RECEIVER_NOT_EXPORTED)
        } else {
            registerReceiver(screenReceiver, filter)
        }
        if (!rootRuntime) {
            fairMemoryHelper.register(
                context = this,
                onTrim = {
                    if (!rootRuntime && !AndroidBackendState.blocksVpn(this)) {
                        VpnPlugin.requestGc()
                        Core.purge(all = true)
                    }
                },
                onKill = {},
            )
        }
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        rootStartPending = false
        if (!isRoot(this)) {
            if (rootRuntime || intent?.action == ACTION_ROOT_RUNTIME) stop()
            return START_NOT_STICKY
        }
        rootRuntime = true
        closing = false
        fairMemoryHelper.unregister(this)
        if (!RootNotificationPreferences.requested(this)) {
            stop()
            return START_NOT_STICKY
        }
        rootOptions = RootNotificationPreferences.read(this)
        GlobalState.isNotificationHighPriority = rootOptions.highPriority
        GlobalState.isSpeedNotificationEnabled = rootOptions.networkSpeed
        // Also for START_STICKY: promote immediately, then authenticate real state.
        // No Flutter service engine, VPN, shell, or in-process Core is started here.
        if (!renderRootNotification()) return START_NOT_STICKY
        startRootPolling()
        return START_STICKY
    }

    private fun reloadRootOptions() {
        val next = RootNotificationPreferences.read(this)
        if (next.highPriority != rootOptions.highPriority) resetNotificationBuilder()
        if (!next.networkSpeed) clearPendingSpeed()
        rootOptions = next
        GlobalState.isNotificationHighPriority = next.highPriority
        GlobalState.isSpeedNotificationEnabled = next.networkSpeed
        renderRootNotification()
    }

    private fun startRootPolling() {
        if (closing || rootPollJob?.isActive == true) return
        val ticket = rootGeneration.get()
        val admitted = { !closing && rootGeneration.get() == ticket && isRoot(this) }
        rootPollJob = scope.launch {
            while (isActive && admitted()) {
                val startedAt = SystemClock.elapsedRealtime()
                val status = readRoot { RootControlClient.request(
                    this@BettboxService, RootCommand.STATUS, SystemClock.elapsedRealtime() + 2000, admitted,
                ) }
                if (!admitted()) break
                if (status == null) {
                    // Unreachable is not stopped. Retain the last authenticated state.
                    rootUnavailable = true
                    clearPendingSpeed()
                    renderRootNotification()
                } else {
                    applyRootStatus(status)
                    if (closing) break
                    if (showRootSpeed()) {
                        val traffic = readRoot { RootControlClient.trafficSnapshot(
                            this@BettboxService, SystemClock.elapsedRealtime() + 1500, admitted,
                        ) }
                        if (!admitted()) break
                        if (showRootSpeed()) {
                            pendingSpeedProfile = status.profileName.ifBlank { RootNotificationPreferences.profileName(this@BettboxService) }
                            pendingSpeedInfo = traffic?.let { "↑ ${formatRate(it.up)}  ↓ ${formatRate(it.down)}" }
                            renderRootNotification()
                        }
                    }
                }
                val interval = if (rootOptions.networkSpeed && isInteractive()) 1000L else 2500L
                val remaining = (interval - (SystemClock.elapsedRealtime() - startedAt)).coerceAtLeast(100L)
                withTimeoutOrNull(remaining) { rootWakeups.receive() }
            }
        }
    }

    private suspend fun <T> readRoot(request: () -> T): T? = withContext(Dispatchers.IO) {
        try {
            request()
        } catch (cancelled: CancellationException) {
            throw cancelled
        } catch (_: Exception) {
            // Never log frames, pairing data, daemon errors, or parser exceptions.
            null
        }
    }

    private fun applyRootStatus(status: RootShortcutStatus) {
        if (!status.desiredRunning) {
            stop()
            return
        }
        val previous = rootStatus
        rootStatus = status
        rootUnavailable = false
        if (previous == null || previous.smartStopped != status.smartStopped || previous.dozeSuspended != status.dozeSuspended ||
            previous.profileName != status.profileName || !status.connected) clearPendingSpeed()
        GlobalState.currentProfileName = status.profileName.ifBlank { RootNotificationPreferences.profileName(this) }
        GlobalState.isSmartStopped = status.smartStopped
        RootNotificationPreferences.setRequested(this, true, GlobalState.currentProfileName)
        renderRootNotification()
    }

    private fun isInteractive(): Boolean = (getSystemService(Context.POWER_SERVICE) as? PowerManager)?.isInteractive != false

    private fun showRootSpeed(): Boolean = rootOptions.networkSpeed && isInteractive() && !rootUnavailable &&
        rootStatus?.let { it.connected && !it.smartStopped && !it.dozeSuspended } == true

    @SuppressLint("ForegroundServiceType")
    private fun renderRootNotification(): Boolean {
        if (!rootRuntime || closing || !isRoot(this)) return false
        return runCatching {
            val status = rootStatus
            val suspended = status?.smartStopped == true || status?.dozeSuspended == true
            val highPriority = rootOptions.highPriority
            ensureNotificationChannel(suspended, highPriority)
            if (builderState != (suspended to highPriority)) resetNotificationBuilder()
            val builder = cachedBuilder ?: run {
                val launch = packageManager.getLaunchIntentForPackage(packageName) ?: Intent().setClassName(
                    packageName, "com.appshub.bettbox.MainActivity",
                )
                launch.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_ACTIVITY_CLEAR_TOP)
                val channel = when {
                    suspended -> GlobalState.NOTIFICATION_CHANNEL_SUSPENDED
                    highPriority -> GlobalState.NOTIFICATION_CHANNEL_HIGH
                    else -> GlobalState.NOTIFICATION_CHANNEL
                }
                NotificationCompat.Builder(this, channel)
                    .setSmallIcon(R.drawable.ic)
                    .setContentIntent(PendingIntent.getActivity(this, 0, launch, PendingIntent.FLAG_IMMUTABLE or PendingIntent.FLAG_UPDATE_CURRENT))
                    .setCategory(NotificationCompat.CATEGORY_SERVICE)
                    .setForegroundServiceBehavior(NotificationCompat.FOREGROUND_SERVICE_IMMEDIATE)
                    .setOngoing(true).setOnlyAlertOnce(true).setShowWhen(false)
                    .setPriority(if (suspended || highPriority) NotificationCompat.PRIORITY_HIGH else NotificationCompat.PRIORITY_LOW)
                    .also { cachedBuilder = it; builderState = suspended to highPriority }
            }
            val speed = pendingSpeedInfo?.takeIf { showRootSpeed() }
            val title = when {
                status == null -> getString(R.string.root_notification_checking)
                suspended -> getString(R.string.core_suspended)
                speed != null -> pendingSpeedProfile ?: GlobalState.currentProfileName
                status.connected -> getString(R.string.core_connected)
                else -> getString(R.string.root_notification_waiting)
            }
            val content = when {
                rootUnavailable -> getString(R.string.root_notification_unavailable)
                status == null -> getString(R.string.root_notification_checking)
                status.smartStopped -> getString(R.string.smart_auto_stop_service_running)
                status.dozeSuspended -> getString(R.string.root_notification_doze)
                speed != null -> speed
                status.connected -> getString(R.string.service_running)
                else -> getString(R.string.root_notification_waiting)
            }
            val text = "$suspended/$highPriority/$title/$content"
            if (hasStartedForeground && lastNotificationText == text) return@runCatching
            val notification = builder.setContentTitle(title).setContentText(content).setStyle(null).build()
            if (!hasStartedForeground) {
                // specialUse remains required when the daemon is intelligently paused.
                if (Build.VERSION.SDK_INT >= 34) {
                    startForeground(GlobalState.NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_SPECIAL_USE)
                } else {
                    startForeground(GlobalState.NOTIFICATION_ID, notification)
                }
                hasStartedForeground = true
            } else {
                getSystemService(NotificationManager::class.java)?.notify(GlobalState.NOTIFICATION_ID, notification)
            }
            lastNotificationText = text
        }.onFailure { stop() }.isSuccess
    }

    private fun formatRate(bytes: Long): String {
        var value = bytes.toDouble()
        val units = arrayOf("B/s", "KiB/s", "MiB/s", "GiB/s", "TiB/s", "PiB/s", "EiB/s")
        var unit = 0
        while (value >= 1024 && unit < units.lastIndex) { value /= 1024; unit++ }
        return if (unit == 0) "$bytes ${units[unit]}" else String.format(Locale.ROOT, "%.1f %s", value, units[unit])
    }

    inner class LocalBinder : Binder() { fun getService() = this@BettboxService }

    override suspend fun start(options: VpnOptions): Int = withContext(Dispatchers.Main.immediate) {
        if (rootRuntime || AndroidBackendState.blocksVpn(this@BettboxService)) -1 else {
            // A VPN/proxy client may reuse its bound instance after stopSelf().
            closing = false
            0
        }
    }

    override fun stop() {
        closing = true
        rootGeneration.incrementAndGet()
        rootPollJob?.cancel()
        rootPollJob = null
        if (rootRuntime) {
            RootNotificationPreferences.setRequested(this, false)
            GlobalState.isSpeedNotificationEnabled = false
            GlobalState.isSmartStopped = false
        }
        clearPendingSpeed()
        removeForegroundNotification()
        stopSelf()
    }

    private fun removeForegroundNotification() {
        if (!hasStartedForeground) return
        hasStartedForeground = false
        lastNotificationText = null
        runCatching { stopForeground(STOP_FOREGROUND_REMOVE) }
        runCatching { getSystemService(NotificationManager::class.java)?.cancel(GlobalState.NOTIFICATION_ID) }
    }

    private fun clearPendingSpeed() {
        pendingSpeedProfile = null
        pendingSpeedInfo = null
        lastNotificationText = null
    }

    fun resetNotificationBuilder() {
        cachedBuilder = null
        builderState = null
        lastNotificationText = null
    }

    private suspend fun notificationBuilder() = cachedBuilder ?: createBettboxNotificationBuilder().also { cachedBuilder = it }

    @SuppressLint("ForegroundServiceType")
    override suspend fun startForeground() = withContext(Dispatchers.Main.immediate) {
        if (closing) return@withContext
        if (rootRuntime) { renderRootNotification(); return@withContext }
        if (AndroidBackendState.blocksVpn(this@BettboxService)) return@withContext
        val suspended = GlobalState.isSmartStopped
        val highPriority = GlobalState.isNotificationHighPriority
        ensureNotificationChannel(suspended, highPriority)
        val profile = pendingSpeedProfile
        val speed = pendingSpeedInfo
        if (hasStartedForeground && !suspended && GlobalState.isSpeedNotificationEnabled && profile != null && speed != null) {
            updateNotificationSpeed(profile, speed)
            return@withContext
        }
        val builder = createBettboxNotificationBuilder(suspended, highPriority)
        if (closing || AndroidBackendState.blocksVpn(this@BettboxService)) return@withContext
        val notification = builder
            .setContentTitle(getString(if (suspended) R.string.core_suspended else R.string.core_connected))
            .setContentText(getString(if (suspended) R.string.smart_auto_stop_service_running else R.string.service_running))
            .setStyle(null).build()
        lastNotificationText = null
        if (!hasStartedForeground) {
            this@BettboxService.startForeground(notification, useSpecialType = !suspended)
            hasStartedForeground = true
        } else {
            getSystemService(NotificationManager::class.java)?.notify(GlobalState.NOTIFICATION_ID, notification)
        }
    }

    internal suspend fun restoreNotification() = withContext(Dispatchers.Main.immediate) {
        clearPendingSpeed()
        if (hasStartedForeground) startForeground()
    }

    @SuppressLint("ForegroundServiceType")
    internal suspend fun updateNotificationSpeed(profileName: String, speedInfo: String) = withContext(Dispatchers.Main.immediate) {
        if (closing || rootRuntime || AndroidBackendState.blocksVpn(this@BettboxService) || !GlobalState.isSpeedNotificationEnabled) return@withContext
        pendingSpeedProfile = profileName
        pendingSpeedInfo = speedInfo
        if (!isInteractive() || GlobalState.isSmartStopped) return@withContext
        val text = "$profileName\n$speedInfo"
        if (text == lastNotificationText) return@withContext
        val builder = notificationBuilder()
        if (closing || AndroidBackendState.blocksVpn(this@BettboxService) || !GlobalState.isSpeedNotificationEnabled) return@withContext
        val notification = builder.setContentTitle(profileName).setContentText(speedInfo).setStyle(null).build()
        if (!hasStartedForeground) {
            this@BettboxService.startForeground(notification, useSpecialType = !GlobalState.isSmartStopped)
            hasStartedForeground = true
        } else {
            getSystemService(NotificationManager::class.java)?.notify(GlobalState.NOTIFICATION_ID, notification)
        }
        lastNotificationText = text
    }

    override fun onTrimMemory(level: Int) {
        super.onTrimMemory(level)
        if (rootRuntime || AndroidBackendState.blocksVpn(this)) return
        if (level == 10 || level == 15 || level >= 40) {
            VpnPlugin.requestGc()
            GlobalState.notifyLowMemory()
            Core.purge(all = false)
        }
    }

    override fun onBind(intent: Intent): IBinder? = if (rootRuntime || AndroidBackendState.blocksVpn(this)) null else binder

    override fun onDestroy() {
        closing = true
        rootGeneration.incrementAndGet()
        rootPollJob?.cancel()
        rootPollJob = null
        rootWakeups.close()
        scope.cancel()
        screenReceiver?.let { runCatching { unregisterReceiver(it) } }
        screenReceiver = null
        modeListener?.let { backendPreferences.unregisterOnSharedPreferenceChangeListener(it) }
        modeListener = null
        fairMemoryHelper.unregister(this)
        clearPendingSpeed()
        removeForegroundNotification()
        if (instance === this) instance = null
        rootStartPending = false
        // Keep requested on an OS teardown so START_STICKY can authenticate again.
        super.onDestroy()
    }
}
