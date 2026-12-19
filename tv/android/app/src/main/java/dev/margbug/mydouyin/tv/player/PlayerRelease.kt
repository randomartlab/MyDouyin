package dev.margbug.mydouyin.tv.player

import android.content.Context
import android.os.Build
import androidx.annotation.OptIn
import androidx.media3.common.util.UnstableApi
import androidx.media3.exoplayer.ExoPlayer

/**
 * Media3 gives a player 500 ms to release and a codec 2 s to let go of a surface. A HiSilicon
 * hi3751 on Android 5.1 with lowRamDevice=true takes longer to free its one hardware decoder: the
 * release gave up with ERROR_CODE_TIMEOUT while the old codec was still going, and the next
 * video's decoder never started (#1054). Android 6 and older, and low-RAM devices, wait longer.
 */
internal fun slowCodecRelease(sdkInt: Int, lowRam: Boolean): Boolean =
    sdkInt <= Build.VERSION_CODES.M || lowRam

/** Each wait blocks the main thread, so it stays under Android's 5 s input ANR. */
internal const val SLOW_CODEC_RELEASE_TIMEOUT_MS = 4_000L

@OptIn(UnstableApi::class)
internal fun ExoPlayer.Builder.waitForSlowCodecRelease(
    context: Context,
    sdkInt: Int = Build.VERSION.SDK_INT,
): ExoPlayer.Builder =
    if (!slowCodecRelease(sdkInt, context.isLowRamDevice())) this
    else setReleaseTimeoutMs(SLOW_CODEC_RELEASE_TIMEOUT_MS).setDetachSurfaceTimeoutMs(SLOW_CODEC_RELEASE_TIMEOUT_MS)
