package com.appshub.bettbox.root

import android.content.Context
import org.json.JSONObject

internal data class RootNotificationOptions(
    val highPriority: Boolean,
    val networkSpeed: Boolean,
)

/** App-private notification preferences; never used to decide daemon lifecycle policy. */
internal object RootNotificationPreferences {
    private const val PREFS = "bettbox_root_notification"
    private const val HIGH_PRIORITY = "highPriorityNotification"
    private const val NETWORK_SPEED = "networkSpeedNotification"
    private const val REQUESTED = "requested"
    private const val PROFILE = "profileName"

    private fun preferences(context: Context) = context.getSharedPreferences(PREFS, Context.MODE_PRIVATE)

    fun read(context: Context): RootNotificationOptions {
        val prefs = preferences(context)
        // Legacy config is a JSON string under flutter.config. New Flutter callers
        // explicitly pass the two flags, since current config may live in a file.
        val vpnProps = runCatching {
            context.getSharedPreferences("FlutterSharedPreferences", Context.MODE_PRIVATE)
                .getString("flutter.config", null)?.let { JSONObject(it).optJSONObject("vpnProps") }
        }.getOrNull()
        return RootNotificationOptions(
            prefs.getBoolean(HIGH_PRIORITY, vpnProps?.optBoolean(HIGH_PRIORITY, false) ?: false),
            prefs.getBoolean(NETWORK_SPEED, vpnProps?.optBoolean(NETWORK_SPEED, false) ?: false),
        )
    }

    fun update(context: Context, highPriority: Boolean? = null, networkSpeed: Boolean? = null) {
        if (highPriority == null && networkSpeed == null) return
        preferences(context).edit().apply {
            highPriority?.let { putBoolean(HIGH_PRIORITY, it) }
            networkSpeed?.let { putBoolean(NETWORK_SPEED, it) }
        }.apply()
    }

    fun requested(context: Context): Boolean = preferences(context).getBoolean(REQUESTED, false)

    fun setRequested(context: Context, requested: Boolean, profileName: String? = null) {
        preferences(context).edit().apply {
            putBoolean(REQUESTED, requested)
            profileName?.let { putString(PROFILE, it.take(256)) }
        }.apply()
    }

    fun profileName(context: Context): String = preferences(context).getString(PROFILE, "Bettbox") ?: "Bettbox"
}
