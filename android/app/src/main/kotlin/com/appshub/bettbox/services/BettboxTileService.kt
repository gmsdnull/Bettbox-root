package com.appshub.bettbox.services

import android.os.Build
import android.service.quicksettings.Tile
import android.service.quicksettings.TileService
import androidx.annotation.RequiresApi
import com.appshub.bettbox.GlobalState
import com.appshub.bettbox.RunState
import com.appshub.bettbox.R
import com.appshub.bettbox.plugins.AndroidBackendState
import com.appshub.bettbox.root.RootShortcutControl
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.SupervisorJob
import kotlinx.coroutines.cancel
import kotlinx.coroutines.delay
import kotlinx.coroutines.isActive
import kotlinx.coroutines.launch

@RequiresApi(Build.VERSION_CODES.N)
class BettboxTileService : TileService() {

    companion object {
        @Volatile
        private var activeInstance: BettboxTileService? = null

        fun refreshActive() {
            activeInstance?.apply {
                updateTile(GlobalState.currentRunState)
                if (RootShortcutControl.isRoot(this)) RootShortcutControl.refresh(this)
            }
        }
    }

    private var scope: CoroutineScope? = null

    private fun updateTile(runState: RunState) {
        qsTile?.apply {
            val root = RootShortcutControl.isRoot(this@BettboxTileService)
            val rootState = if (root) RootShortcutControl.snapshot(this@BettboxTileService) else null
            val effectiveState = rootState?.runState ?: runState
            state = if (!root && AndroidBackendState.blocksVpn(this@BettboxTileService)) {
                Tile.STATE_UNAVAILABLE
            } else when (effectiveState) {
                RunState.START -> Tile.STATE_ACTIVE
                RunState.PENDING -> Tile.STATE_UNAVAILABLE
                RunState.STOP -> Tile.STATE_INACTIVE
            }
            if (!root && GlobalState.isSpeedNotificationEnabled && GlobalState.currentProfileName.isNotEmpty()) {
                label = GlobalState.currentProfileName
            } else {
                label = getString(R.string.bett_box)
            }
            if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) subtitle = rootState?.label
            if (rootState != null) contentDescription = rootState.label
            else contentDescription = label
            updateTile()
        }
    }

    override fun onStartListening() {
        super.onStartListening()
        activeInstance = this
        scope?.cancel()
        scope = CoroutineScope(SupervisorJob() + Dispatchers.Main.immediate)
        if (!AndroidBackendState.blocksVpn(this)) GlobalState.syncStatus()
        scope?.launch {
            GlobalState.runState.collect { updateTile(it) }
        }
        scope?.launch {
            RootShortcutControl.state.collect { updateTile(GlobalState.currentRunState) }
        }
        scope?.launch {
            while (isActive) {
                // Listening and polling are strictly read-only.
                if (RootShortcutControl.isRoot(this@BettboxTileService)) {
                    RootShortcutControl.refresh(this@BettboxTileService)
                }
                delay(5000)
            }
        }
    }

    override fun onStopListening() {
        if (activeInstance === this) {
            activeInstance = null
        }
        scope?.cancel()
        scope = null
        super.onStopListening()
    }

    override fun onClick() {
        super.onClick()
        val mode = AndroidBackendState.read(this)
        val toggle: () -> Unit = {
            // Unlocking must not turn an old Root click into a VPN click.
            if (AndroidBackendState.read(this) == mode) {
                when (mode) {
                    AndroidBackendState.ROOT -> RootShortcutControl.perform(this, RootShortcutControl.Action.TOGGLE)
                    AndroidBackendState.VPN -> GlobalState.handleToggle()
                    else -> Unit
                }
            }
        }
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.UPSIDE_DOWN_CAKE && isLocked) {
            unlockAndRun { toggle() }
        } else {
            toggle()
        }
    }

    override fun onDestroy() {
        if (activeInstance === this) {
            activeInstance = null
        }
        scope?.cancel()
        scope = null
        super.onDestroy()
    }
}
