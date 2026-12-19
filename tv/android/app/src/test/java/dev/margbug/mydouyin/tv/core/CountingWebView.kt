package dev.margbug.mydouyin.tv.core

import android.os.Looper
import android.webkit.WebView
import java.util.concurrent.CopyOnWriteArrayList
import kotlinx.coroutines.CoroutineStart
import kotlinx.coroutines.async
import kotlinx.coroutines.coroutineScope
import kotlinx.coroutines.withTimeout
import org.robolectric.Shadows.shadowOf
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowWebView

/** A WebView that finishes every load at once and records each URL loaded into it. */
@Implements(WebView::class)
class CountingWebView : ShadowWebView() {
    init { performSuccessfulPageLoadClientCallbacks() }

    @Implementation
    override fun loadUrl(url: String) {
        loads += url
        super.loadUrl(url)
    }

    companion object {
        val loads = CopyOnWriteArrayList<String>()
    }
}

/** The bridge's page for [url], as a core call would get it. */
internal suspend fun NativeReverseBridge.loadedPage(url: String): WebView = coroutineScope {
    val page = async(start = CoroutineStart.UNDISPATCHED) { page(url, blank = false, localLogin = true) }
    shadowOf(Looper.getMainLooper()).idle()
    withTimeout(2000) { page.await() }
}
