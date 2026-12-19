package dev.margbug.mydouyin.tv.player

import android.content.Context
import android.net.ConnectivityManager
import android.net.NetworkCapabilities
import android.os.Build

/** The quality caps offered for mobile data (#875), in lines; 0 is 不限制. */
internal val MOBILE_DATA_MAX_HEIGHTS = listOf(0, 1080, 720, 480, 360)

internal const val PREF_MOBILE_DATA_MAX_HEIGHT = "mobileDataMaxHeight"

internal fun mobileDataQualityLabel(height: Int): String = if (height <= 0) "不限制" else "${height}P"

/** Whether the phone is on mobile data now: a cellular network, not Wi-Fi or Ethernet. */
internal fun onMobileData(context: Context): Boolean {
    val cm = context.getSystemService(Context.CONNECTIVITY_SERVICE) as? ConnectivityManager ?: return false
    return runCatching {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) {
            val caps = cm.getNetworkCapabilities(cm.activeNetwork ?: return false) ?: return false
            caps.hasTransport(NetworkCapabilities.TRANSPORT_CELLULAR) &&
                !caps.hasTransport(NetworkCapabilities.TRANSPORT_WIFI) &&
                !caps.hasTransport(NetworkCapabilities.TRANSPORT_ETHERNET)
        } else {
            @Suppress("DEPRECATION")
            cm.activeNetworkInfo?.type == ConnectivityManager.TYPE_MOBILE
        }
    }.getOrDefault(false)
}

/** The cap a play asks for: [chosen] on mobile data, else none. */
internal fun mobileDataCap(chosen: Int, onMobileData: Boolean): Int = if (onMobileData && chosen > 0) chosen else 0
