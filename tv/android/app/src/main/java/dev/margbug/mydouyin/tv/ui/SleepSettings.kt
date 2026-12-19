package dev.margbug.mydouyin.tv.ui

import android.content.SharedPreferences
import java.util.Calendar
import java.util.Locale

internal data class SleepSettings(
    val autoExit: Boolean = false,
    val daily: Boolean = false,
    val minuteOfDay: Int = 30,
) {
    val timeLabel get() = String.format(Locale.ROOT, "%02d:%02d", minuteOfDay / 60, minuteOfDay % 60)

    fun save(prefs: SharedPreferences) {
        prefs.edit().putBoolean("autoExit", autoExit).putBoolean("daily", daily)
            .putInt("minuteOfDay", minuteOfDay).apply()
    }

    companion object {
        fun load(prefs: SharedPreferences) = SleepSettings(
            prefs.getBoolean("autoExit", false),
            prefs.getBoolean("daily", false),
            prefs.getInt("minuteOfDay", 30).takeIf { it in 0 until 1440 } ?: 30,
        )
    }
}

internal val Calendar.sleepDate: Int get() = get(Calendar.YEAR) * 1000 + get(Calendar.DAY_OF_YEAR)

/** Zero throughout the selected local minute until today's trigger has been recorded. */
internal fun dailySleepDelayMs(now: Calendar, minuteOfDay: Int, lastDate: Int): Long {
    val current = now.get(Calendar.HOUR_OF_DAY) * 60 + now.get(Calendar.MINUTE)
    val fired = lastDate == now.sleepDate
    if (!fired && current == minuteOfDay) return 0
    val target = (now.clone() as Calendar).apply {
        if (fired || current > minuteOfDay) add(Calendar.DAY_OF_MONTH, 1)
        set(Calendar.HOUR_OF_DAY, minuteOfDay / 60)
        set(Calendar.MINUTE, minuteOfDay % 60)
        set(Calendar.SECOND, 0)
        set(Calendar.MILLISECOND, 0)
    }
    return target.timeInMillis - now.timeInMillis
}
