package dev.margbug.mydouyin.tv.ui

import java.util.Calendar
import java.util.GregorianCalendar
import java.util.TimeZone
import org.junit.Assert.assertEquals
import org.junit.Test

class DailySleepTest {
    private fun time(hour: Int, minute: Int) = GregorianCalendar(TimeZone.getTimeZone("Asia/Shanghai")).apply {
        clear()
        set(2026, Calendar.DECEMBER, 31, hour, minute)
    }

    @Test
    fun midnightAndPastTimesUseTheNextLocalDay() {
        assertEquals(40 * 60_000L, dailySleepDelayMs(time(23, 50), 30, 0))
        assertEquals((23 * 60 + 30) * 60_000L, dailySleepDelayMs(time(1, 0), 30, 0))
    }

    @Test
    fun dueMinuteIsConsumedOnceEvenWhenChangingTheTime() {
        val now = time(0, 30).apply { set(Calendar.SECOND, 10) }
        val today = now.sleepDate
        assertEquals(0L, dailySleepDelayMs(now, 30, 0))
        assertEquals(86_390_000L, dailySleepDelayMs(now, 30, today))
        assertEquals(86_450_000L, dailySleepDelayMs(now, 31, today))
        now.add(Calendar.DAY_OF_MONTH, 1)
        assertEquals(0L, dailySleepDelayMs(now, 30, today))
    }
}
