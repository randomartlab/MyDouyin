package dev.margbug.mydouyin.tv.player

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.app.Service
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.os.Build
import android.os.IBinder
import androidx.annotation.OptIn
import androidx.core.app.NotificationCompat
import androidx.core.content.ContextCompat
import androidx.media3.common.Player
import androidx.media3.common.util.UnstableApi
import androidx.media3.session.MediaSession
import androidx.media3.session.MediaStyleNotificationHelper
import dev.margbug.mydouyin.tv.MainActivity
import dev.margbug.mydouyin.tv.R
import java.lang.ref.WeakReference

/**
 * Foreground service keeping pure-audio Ximalaya playback (#463), or a phone video under
 * 后台播放 (#752), alive when the screen turns off or the user switches away from [MainActivity].
 * When the phone hands it a [Player] ([sessionPlayer]: the audio lane, or Ximalaya on the video
 * player) it also hosts a media3 [MediaSession] on it, so the lock screen, the media notification
 * and headset / Bluetooth buttons reach play/pause, seek, ±15/30s and previous/next with the
 * track's title, artist, album and artwork.
 */
@OptIn(UnstableApi::class)
class AudioPlaybackService : Service() {

    internal interface ControlBridge {
        fun togglePlayPause()
        fun stopFromNotification()
        fun skip(step: Int) = Unit
    }

    /** The session the lock screen and media buttons talk to; null without a [sessionPlayer]. */
    internal var mediaSession: MediaSession? = null
        private set

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        when (intent?.action) {
            ACTION_STOP -> {
                activeBridge?.get()?.stopFromNotification()
                stopForegroundCompat()
                // A later start may still be waiting for its startForeground: stopping under it crashes (#864).
                stopSelf(startId)
                return START_NOT_STICKY
            }
            ACTION_TOGGLE_PLAY_PAUSE -> {
                activeBridge?.get()?.togglePlayPause()
                return START_NOT_STICKY
            }
            ACTION_SEEK_BACK, ACTION_SEEK_FORWARD -> {
                val player = mediaSession?.player ?: return START_NOT_STICKY
                if (intent.action == ACTION_SEEK_BACK) player.seekBack() else player.seekForward()
                return START_NOT_STICKY
            }
            ACTION_PREVIOUS, ACTION_NEXT -> {
                val player = mediaSession?.player
                if (player != null) {
                    if (intent.action == ACTION_PREVIOUS) player.seekToPrevious() else player.seekToNext()
                } else {
                    activeBridge?.get()?.skip(if (intent.action == ACTION_NEXT) 1 else -1)
                }
                return START_NOT_STICKY
            }
            else -> {
                ensureChannel()
                syncSession()
                val title = intent?.getStringExtra(EXTRA_TITLE).orEmpty().ifBlank { DEFAULT_TITLE }
                val subtitle = intent?.getStringExtra(EXTRA_SUBTITLE).orEmpty().ifBlank { DEFAULT_SUBTITLE }
                val isPlaying = intent?.getBooleanExtra(EXTRA_IS_PLAYING, true) ?: true
                val canSkip = intent?.getBooleanExtra(EXTRA_CAN_SKIP, false) ?: false
                val notification = buildNotification(title, subtitle, isPlaying, canSkip)
                // Started with startService, the system may still refuse the foreground from the background.
                val foreground = runCatching { startForegroundCompat(notification) }.isSuccess
                foregroundStartPending = false
                if (!foreground || stopWhenStarted) {
                    stopWhenStarted = false
                    if (foreground) stopForegroundCompat()
                    stopSelf(startId)
                }
                return START_NOT_STICKY
            }
        }
    }

    override fun onDestroy() {
        mediaSession?.release()
        mediaSession = null
        stopForegroundCompat()
        super.onDestroy()
    }

    /** Follows [sessionPlayer]: a session on the player now on air, none when there is none. */
    private fun syncSession() {
        val player = sessionPlayer?.invoke()
        val current = mediaSession
        when {
            player == null -> {
                current?.release()
                mediaSession = null
            }
            current == null -> mediaSession = runCatching {
                MediaSession.Builder(this, player).setId(SESSION_ID).setSessionActivity(contentIntent()).build()
            }.getOrNull()
            current.player !== player -> current.player = player
        }
    }

    private fun contentIntent(): PendingIntent {
        val intent = Intent(this, MainActivity::class.java).apply {
            flags = Intent.FLAG_ACTIVITY_SINGLE_TOP or Intent.FLAG_ACTIVITY_CLEAR_TOP
        }
        return PendingIntent.getActivity(this, REQ_CONTENT, intent, pendingFlags())
    }

    private fun pendingFlags(): Int {
        val immutableFlag = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.M) PendingIntent.FLAG_IMMUTABLE else 0
        return PendingIntent.FLAG_UPDATE_CURRENT or immutableFlag
    }

    private fun serviceAction(action: String, request: Int): PendingIntent =
        PendingIntent.getService(this, request, Intent(this, AudioPlaybackService::class.java).setAction(action), pendingFlags())

    private fun ensureChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val manager = getSystemService(Context.NOTIFICATION_SERVICE) as? NotificationManager ?: return
        // Re-creating an existing channel only renames it, which carries installs past the Ximalaya-only name.
        val channel = NotificationChannel(
            CHANNEL_ID,
            CHANNEL_NAME,
            NotificationManager.IMPORTANCE_LOW,
        ).apply {
            setSound(null, null)
            enableVibration(false)
            setShowBadge(false)
        }
        manager.createNotificationChannel(channel)
    }

    /** [canSkip] trades 停止 for 上一个 and 下一个 when there is no MediaSession: a standard notification shows three actions at most. */
    internal fun buildNotification(title: String, subtitle: String, isPlaying: Boolean, canSkip: Boolean = false): Notification {
        val togglePending = serviceAction(ACTION_TOGGLE_PLAY_PAUSE, REQ_TOGGLE)
        val stopPending = serviceAction(ACTION_STOP, REQ_STOP)

        // API 22 SystemUI cannot reliably inflate vector drawables as status bar small icons.
        val smallIcon = when {
            Build.VERSION.SDK_INT < Build.VERSION_CODES.N -> R.mipmap.ic_launcher
            canSkip -> android.R.drawable.ic_media_play
            else -> R.drawable.mode_ximalaya
        }
        val playPauseIcon = if (isPlaying) android.R.drawable.ic_media_pause else android.R.drawable.ic_media_play
        val playPauseLabel = if (isPlaying) "暂停" else "播放"

        val builder = NotificationCompat.Builder(this, CHANNEL_ID)
            .setSmallIcon(smallIcon)
            .setContentTitle(title)
            .setContentText(subtitle)
            .setContentIntent(contentIntent())
            .setOngoing(true)
            .setOnlyAlertOnce(true)
            .setSilent(true)
            .setCategory(NotificationCompat.CATEGORY_TRANSPORT)
            .setVisibility(NotificationCompat.VISIBILITY_PUBLIC)
        val session = mediaSession
        if (session == null) {
            if (canSkip) {
                builder
                    .addAction(android.R.drawable.ic_media_previous, "上一个", serviceAction(ACTION_PREVIOUS, REQ_PREVIOUS))
                    .addAction(playPauseIcon, playPauseLabel, togglePending)
                    .addAction(android.R.drawable.ic_media_next, "下一个", serviceAction(ACTION_NEXT, REQ_NEXT))
            } else {
                builder
                    .addAction(playPauseIcon, playPauseLabel, togglePending)
                    .addAction(android.R.drawable.ic_menu_close_clear_cancel, "停止", stopPending)
            }
            return builder.build()
        }
        // Media style: previous, -15s, play/pause, +30s, next, the lock screen's transport too.
        return builder
            .addAction(android.R.drawable.ic_media_previous, "上一个", serviceAction(ACTION_PREVIOUS, REQ_PREVIOUS))
            .addAction(android.R.drawable.ic_media_rew, "后退15秒", serviceAction(ACTION_SEEK_BACK, REQ_SEEK_BACK))
            .addAction(playPauseIcon, playPauseLabel, togglePending)
            .addAction(android.R.drawable.ic_media_ff, "前进30秒", serviceAction(ACTION_SEEK_FORWARD, REQ_SEEK_FORWARD))
            .addAction(android.R.drawable.ic_media_next, "下一个", serviceAction(ACTION_NEXT, REQ_NEXT))
            .setDeleteIntent(stopPending)
            .setStyle(MediaStyleNotificationHelper.MediaStyle(session).setShowActionsInCompactView(0, 2, 4))
            .build()
    }

    private fun startForegroundCompat(notification: Notification) {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTIFICATION_ID, notification, ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PLAYBACK)
        } else {
            startForeground(NOTIFICATION_ID, notification)
        }
    }

    private fun stopForegroundCompat() {
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
            stopForeground(STOP_FOREGROUND_REMOVE)
        } else {
            @Suppress("DEPRECATION")
            stopForeground(true)
        }
    }

    companion object {
        const val CHANNEL_ID = "ximalaya_audio_playback"
        const val CHANNEL_NAME = "后台播放"
        const val NOTIFICATION_ID = 46301

        const val ACTION_UPDATE = "dev.margbug.mydouyin.tv.action.AUDIO_UPDATE"
        const val ACTION_TOGGLE_PLAY_PAUSE = "dev.margbug.mydouyin.tv.action.AUDIO_TOGGLE"
        const val ACTION_STOP = "dev.margbug.mydouyin.tv.action.AUDIO_STOP"
        const val ACTION_SEEK_BACK = "dev.margbug.mydouyin.tv.action.AUDIO_SEEK_BACK"
        const val ACTION_SEEK_FORWARD = "dev.margbug.mydouyin.tv.action.AUDIO_SEEK_FORWARD"
        const val ACTION_PREVIOUS = "dev.margbug.mydouyin.tv.action.AUDIO_PREVIOUS"
        const val ACTION_NEXT = "dev.margbug.mydouyin.tv.action.AUDIO_NEXT"
        private const val SESSION_ID = "mydouyin-audio"

        const val EXTRA_TITLE = "extra_title"
        const val EXTRA_SUBTITLE = "extra_subtitle"
        const val EXTRA_IS_PLAYING = "extra_is_playing"
        const val EXTRA_CAN_SKIP = "extra_can_skip"

        private const val DEFAULT_TITLE = "喜马拉雅"
        private const val DEFAULT_SUBTITLE = "正在后台播放"
        private const val REQ_CONTENT = 1
        private const val REQ_TOGGLE = 2
        private const val REQ_STOP = 3
        private const val REQ_SEEK_BACK = 4
        private const val REQ_SEEK_FORWARD = 5
        private const val REQ_PREVIOUS = 6
        private const val REQ_NEXT = 7

        @Volatile
        private var activeBridge: WeakReference<ControlBridge>? = null

        /** A startForegroundService whose onStartCommand has not run yet: stopService under it crashes the app (#974). */
        @Volatile
        private var foregroundStartPending = false

        /** A stop that waits for [foregroundStartPending]'s startForeground. */
        @Volatile
        private var stopWhenStarted = false

        /** The player the MediaSession follows, read on every update; set by the phone app, null on TV. */
        @Volatile
        internal var sessionPlayer: (() -> Player?)? = null

        internal fun attach(bridge: ControlBridge) {
            activeBridge = WeakReference(bridge)
        }

        internal fun detach(bridge: ControlBridge) {
            if (activeBridge?.get() === bridge) {
                activeBridge = null
            }
        }

        /**
         * Starts the service with startService, and it goes foreground itself. startForegroundService
         * obliges a startForeground before any stop, so a pause, a switch or a return to the app that
         * stopped it first crashed the app with ForegroundServiceDidNotStartInTimeException (#864).
         * Only when the system refuses a background startService does it take startForegroundService.
         */
        internal fun startOrUpdate(context: Context, title: String, subtitle: String, isPlaying: Boolean, canSkip: Boolean = false): Boolean {
            val intent = Intent(context, AudioPlaybackService::class.java).apply {
                action = ACTION_UPDATE
                putExtra(EXTRA_TITLE, title)
                putExtra(EXTRA_SUBTITLE, subtitle)
                putExtra(EXTRA_IS_PLAYING, isPlaying)
                putExtra(EXTRA_CAN_SKIP, canSkip)
            }
            return runCatching {
                try {
                    context.startService(intent)
                } catch (_: IllegalStateException) {
                    ContextCompat.startForegroundService(context, intent)
                    foregroundStartPending = true
                }
                stopWhenStarted = false
                true
            }.getOrDefault(false)
        }

        /** Stops the service, or, under a pending startForegroundService, has it stop once it is in the foreground (#974). */
        internal fun stop(context: Context) {
            if (foregroundStartPending) {
                stopWhenStarted = true
                return
            }
            runCatching {
                context.stopService(Intent(context, AudioPlaybackService::class.java))
            }
        }
    }
}
