package com.appshub.bettbox.plugins

import android.os.Handler
import android.os.Looper
import android.util.Log
import com.appshub.bettbox.ColdStart
import com.appshub.bettbox.GlobalState
import com.appshub.bettbox.RunState
import com.appshub.bettbox.models.VpnOptions
import com.google.gson.Gson
import io.flutter.embedding.engine.plugins.FlutterPlugin
import io.flutter.plugin.common.MethodCall
import io.flutter.plugin.common.MethodChannel
import com.appshub.bettbox.BettboxApplication

import com.appshub.bettbox.services.BettboxService

import java.util.concurrent.CopyOnWriteArrayList

class ServicePlugin : FlutterPlugin, MethodChannel.MethodCallHandler {

    private lateinit var channel: MethodChannel

    companion object {
        private val activeChannels = CopyOnWriteArrayList<MethodChannel>()
        private val mainHandler = Handler(Looper.getMainLooper())
        private val gson = Gson()
        private const val TAG = "ServicePlugin"
        private val vpnOnlyMethods = setOf(
            "startVpn", "stopVpn", "resumeCore",
            "requestSmartAutoStopCheck", "updateNotificationSpeed", "restoreNotification",
            "setHighPriorityNotification",
        )

        private fun notify(method: String, arguments: Any? = null) {
            mainHandler.post {
                activeChannels.forEach { ch ->
                    runCatching { ch.invokeMethod(method, arguments) }
                        .onFailure { Log.e(TAG, "$method notify error: ${it.message}") }
                }
            }
        }

        fun appWarn(tag: String, message: String) {
            Log.w(tag, message)
            notify("log", mapOf("level" to "warn", "message" to message))
        }

        fun appError(tag: String, message: String) {
            Log.e(tag, message)
            notify("log", mapOf("level" to "error", "message" to message))
        }

        fun notifyNetworkChanged() = notify("networkChanged")
        fun notifyVpnStartFailed() = notify("vpnStartFailed")
        fun notifyScreenStateChanged(isOn: Boolean) = notify("screenStateChanged", isOn)
        fun notifyRunStateChanged(state: RunState) {
            mainHandler.post {
                activeChannels.forEach { ch ->
                    runCatching { ch.invokeMethod("runStateChanged", state.name) }
                        .onFailure { Log.e(TAG, "runStateChanged notify error: ${it.message}") }
                }
            }
        }
    }

    override fun onAttachedToEngine(binding: FlutterPlugin.FlutterPluginBinding) {
        channel = MethodChannel(binding.binaryMessenger, "service").apply {
            setMethodCallHandler(this@ServicePlugin)
        }
        activeChannels.add(channel)
    }

    override fun onDetachedFromEngine(binding: FlutterPlugin.FlutterPluginBinding) {
        channel.setMethodCallHandler(null)
        activeChannels.remove(channel)
    }

    override fun onMethodCall(call: MethodCall, result: MethodChannel.Result) {
        try {
            handleMethodCall(call, result)
        } catch (_: Exception) {
            // Platform/service/storage exceptions must not escape the channel handler.
            result.error("service_error", "Unable to update the Android service.", null)
        }
    }

    private fun handleMethodCall(call: MethodCall, result: MethodChannel.Result) {
        if (AndroidBackendState.blocksVpn() && call.method in vpnOnlyMethods) {
            result.error("vpn_disabled", "Android VPN is disabled in Root mode.", null)
            return
        }
        when (call.method) {
            "startVpn" -> handleStartVpn(call, result)
            "stopVpn" -> {
                VpnPlugin.handleStop(force = true)
                result.success(true)
            }
            "resumeCore" -> {
                Thread {
                    try {
                        VpnPlugin.resumeCore()
                        mainHandler.post { result.success(true) }
                    } catch (_: Exception) {
                        mainHandler.post { result.error("service_error", "Unable to resume the Android service.", null) }
                    }
                }.start()
            }
            "isVpnBlocked" -> result.success(AndroidBackendState.blocksColdStart())
            "isSmartStopped" -> result.success(GlobalState.isSmartStopped)
            "requestSmartAutoStopCheck" -> {
                VpnPlugin.requestSmartAutoStopCheck()
                result.success(true)
            }
            "getLocalIpAddresses" -> result.success(VpnPlugin.getLocalIpAddresses())
            "getLocalGateways" -> result.success(VpnPlugin.getLocalGateways())
            "getNetworkInfo" -> result.success(VpnPlugin.getNetworkInfo())
            "getCurrentDns" -> result.success(VpnPlugin.getCurrentDns())
            "requestNotificationsPermission" -> {
                GlobalState.getCurrentAppPlugin()?.requestNotificationsPermission()
                result.success(true)
            }
            "syncColdStart" -> {
                ColdStart.save(
                    call.argument<String>("data") ?: "",
                    call.argument<String>("scriptProfile"),
                    call.argument<String>("scriptPath"),
                )
                result.success(true)
            }
            "coldStartReady" -> {
                ColdStart.onBuilt()
                result.success(true)
            }
            "status" -> result.success(GlobalState.currentRunState == RunState.START)
            "updateNotificationSpeed" -> {
                VpnPlugin.handleUpdateNotificationSpeed(
                    call.argument<String>("profileName") ?: "",
                    call.argument<String>("speedInfo") ?: ""
                )
                result.success(true)
            }
            "restoreNotification" -> {
                GlobalState.isSpeedNotificationEnabled = false
                VpnPlugin.restoreNotification()
                result.success(true)
            }
            "setHighPriorityNotification" -> {
                val enabled = call.argument<Boolean>("enabled") ?: false
                VpnPlugin.setHighPriorityNotification(enabled)
                result.success(true)
            }
            "rootRuntimeState" -> {
                if (!AndroidBackendState.blocksVpn()) {
                    result.error("root_only", "Root notifications require Root mode.", null)
                    return
                }
                BettboxService.setRootRuntimeState(
                    BettboxApplication.getAppContext(),
                    call.argument<Boolean>("active") == true,
                    call.argument<String>("profileName") ?: "Bettbox",
                    call.argument<Boolean>("smartStopped") == true,
                    call.argument<Boolean>("highPriorityNotification"),
                    call.argument<Boolean>("networkSpeedNotification"),
                )
                result.success(true)
            }
            "rootNotificationSpeed" -> {
                if (!AndroidBackendState.blocksVpn()) {
                    result.error("root_only", "Root notifications require Root mode.", null)
                    return
                }
                BettboxService.updateRootSpeed(
                    BettboxApplication.getAppContext(),
                    call.argument<String>("profileName") ?: "Bettbox",
                    call.argument<String>("speedInfo") ?: "",
                )
                result.success(true)
            }
            "refreshRootNotification" -> {
                if (!AndroidBackendState.blocksVpn()) {
                    result.error("root_only", "Root notifications require Root mode.", null)
                    return
                }
                BettboxService.refreshRootNotification(BettboxApplication.getAppContext())
                result.success(true)
            }
            "restoreRootNotification" -> {
                if (!AndroidBackendState.blocksVpn()) {
                    result.error("root_only", "Root notifications require Root mode.", null)
                    return
                }
                BettboxService.restoreRootNotification(BettboxApplication.getAppContext())
                result.success(true)
            }
            "setRootNotificationPriority" -> {
                if (!AndroidBackendState.blocksVpn()) {
                    result.error("root_only", "Root notifications require Root mode.", null)
                    return
                }
                BettboxService.setRootNotificationPriority(
                    BettboxApplication.getAppContext(), call.argument<Boolean>("enabled") == true,
                )
                result.success(true)
            }
            else -> result.notImplemented()
        }
    }

    private fun handleStartVpn(call: MethodCall, result: MethodChannel.Result) {
        val data = call.argument<String>("data")
        if (data.isNullOrBlank() || data == "null") {
            result.error("INVALID_ARGUMENT", "options data is null", null)
            return
        }
        runCatching { gson.fromJson(data, VpnOptions::class.java) }
            .onSuccess { options ->
                result.success(VpnPlugin.handleStart(options))
            }
            .onFailure { result.error("PARSE_ERROR", it.message, null) }
    }
}
