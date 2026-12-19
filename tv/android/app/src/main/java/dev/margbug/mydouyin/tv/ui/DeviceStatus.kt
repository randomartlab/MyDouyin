package dev.margbug.mydouyin.tv.ui

import android.content.Context
import android.content.Intent
import android.content.IntentFilter
import android.os.BatteryManager
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.platform.LocalContext
import java.text.SimpleDateFormat
import java.util.Date
import java.util.Locale
import kotlinx.coroutines.delay

/** The clock (HH:mm) and battery a full-screen page shows in place of the hidden status bar; [level] is -1 when unknown. */
internal data class DeviceStatus(val clock: String = "", val level: Int = -1, val charging: Boolean = false)

/** Reads the clock and battery now and every 15 s while on screen. */
@Composable
internal fun rememberDeviceStatus(): DeviceStatus {
    val context = LocalContext.current
    var status by remember { mutableStateOf(DeviceStatus()) }
    LaunchedEffect(context) {
        val format = SimpleDateFormat("HH:mm", Locale.ROOT)
        val battery = context.getSystemService(Context.BATTERY_SERVICE) as? BatteryManager
        while (true) {
            val sticky = context.registerReceiver(null, IntentFilter(Intent.ACTION_BATTERY_CHANGED))
            status = DeviceStatus(
                clock = format.format(Date()),
                level = battery?.getIntProperty(BatteryManager.BATTERY_PROPERTY_CAPACITY)?.takeIf { it in 1..100 }
                    ?: sticky?.getIntExtra(BatteryManager.EXTRA_LEVEL, -1) ?: -1,
                charging = sticky?.getIntExtra(BatteryManager.EXTRA_STATUS, -1) == BatteryManager.BATTERY_STATUS_CHARGING,
            )
            delay(15_000)
        }
    }
    return status
}
