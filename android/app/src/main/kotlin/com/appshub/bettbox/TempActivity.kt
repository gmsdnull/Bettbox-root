package com.appshub.bettbox

import android.app.Activity
import android.os.Bundle
import com.appshub.bettbox.extensions.wrapAction
import com.appshub.bettbox.root.RootShortcutControl
import com.appshub.bettbox.widget.HomeWidgetRenderer
import com.appshub.bettbox.widget.HomeWidgets

class TempActivity : Activity() {
    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        if (RootShortcutControl.isRoot(this)) {
            val action = when (intent.action) {
                wrapAction("START") -> RootShortcutControl.Action.START
                wrapAction("STOP") -> RootShortcutControl.Action.STOP
                wrapAction("CHANGE") -> RootShortcutControl.Action.TOGGLE
                else -> null
            }
            if (action != null) {
                RootShortcutControl.perform(this, action) { finishAndRemoveTask() }
                return
            }
        }
        when (intent.action) {
            wrapAction("START") -> GlobalState.handleStart()
            wrapAction("STOP") -> GlobalState.handleStop()
            wrapAction("CHANGE") -> GlobalState.handleToggle()
            wrapAction(HomeWidgetRenderer.REFRESH_ACTION) -> HomeWidgets.refresh(this)
        }
        finishAndRemoveTask()
    }
}
