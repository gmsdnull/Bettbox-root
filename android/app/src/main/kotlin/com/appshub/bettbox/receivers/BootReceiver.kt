package com.appshub.bettbox.receivers

import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.util.Log
import com.appshub.bettbox.ColdStart
import com.appshub.bettbox.plugins.AndroidBackendState
import java.util.concurrent.TimeUnit

class BootReceiver : BroadcastReceiver() {
    companion object {
        private const val TAG = "BootReceiver"
        private const val PREFS_NAME = "FlutterSharedPreferences"
        private const val AUTO_LAUNCH_KEY = "flutter.autoLaunch"
        private const val ROOT_HOME = "/data/adb/bettbox"
    }

    override fun onReceive(context: Context, intent: Intent) {
        if (intent.action != Intent.ACTION_BOOT_COMPLETED) return

        if (AndroidBackendState.blocksVpn(context)) {
            // Root mode owns its lifecycle outside the Android VPN service. The
            // detached supervisor dies with the device and must be relaunched
            // from the active, root-owned release after every boot.
            recoverRootRuntime()
            return
        }

        Log.d(TAG, "Device boot completed, checking autoLaunch setting")
        runCatching {
            val prefs = context.getSharedPreferences(PREFS_NAME, Context.MODE_PRIVATE)
            val autoLaunch = prefs.getBoolean(AUTO_LAUNCH_KEY, false)

            if (autoLaunch) {
                Log.d(TAG, "AutoLaunch enabled, triggering silent background boot")
                val pending = goAsync()
                ColdStart.boot(pending::finish)
            } else {
                Log.d(TAG, "AutoLaunch disabled, skipping background boot")
            }
        }.onFailure { Log.e(TAG, "Error in BootReceiver", it) }
    }

    private fun recoverRootRuntime() {
        val pending = goAsync()
        Thread {
            try {
                val command = """
                    set -u
                    r=${'$'}(cat '$ROOT_HOME/app-runtime/active' 2>/dev/null) || exit 1
                    case "${'$'}r" in
                        ????????????????????????????????) ;;
                        *) exit 1 ;;
                    esac
                    case "${'$'}r" in
                        *[!0-9a-f]*) exit 1 ;;
                    esac
                    exec '$ROOT_HOME/app-runtime/releases/'${'$'}r'/bettboxd' app-run --data-dir '$ROOT_HOME' --network-script '$ROOT_HOME/app-runtime/releases/'${'$'}r'/network.sh'
                """.trimIndent()
                val process = ProcessBuilder("su", "-c", command)
                    .redirectErrorStream(true)
                    .start()
                val finished = process.waitFor(30, TimeUnit.SECONDS)
                if (!finished) {
                    process.destroyForcibly()
                    process.inputStream.close()
                    Log.e(TAG, "Root runtime recovery timed out")
                } else {
                    val output = process.inputStream.bufferedReader().use { it.readText() }
                    if (process.exitValue() != 0) {
                        Log.e(TAG, "Root runtime recovery failed: ${output.take(512)}")
                    } else {
                        Log.d(TAG, "Root runtime recovery requested")
                    }
                }
            } catch (error: Exception) {
                Log.e(TAG, "Root runtime recovery failed", error)
            } finally {
                pending.finish()
            }
        }.start()
    }
}
