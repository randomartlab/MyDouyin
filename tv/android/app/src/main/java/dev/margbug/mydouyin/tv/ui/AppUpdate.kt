package dev.margbug.mydouyin.tv.ui

import android.app.PendingIntent
import android.content.ActivityNotFoundException
import android.content.BroadcastReceiver
import android.content.Context
import android.content.Intent
import android.content.pm.PackageInstaller
import android.content.pm.PackageManager
import android.net.Uri
import android.os.Build
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.util.Log
import androidx.core.content.FileProvider
import dev.margbug.mydouyin.tv.BuildConfig
import dev.margbug.mydouyin.tv.core.TvDownload
import dev.margbug.mydouyin.tv.core.TvUpdate
import dev.margbug.mydouyin.tv.core.runningAbi
import java.io.File
import kotlinx.coroutines.flow.MutableSharedFlow
import kotlinx.coroutines.flow.SharedFlow

/**
 * Settings' 版本与更新 (#304). The core checks the release, picks the APK for this box and downloads
 * it with its SHA-256 checked; the app shows where that is and hands the APK to the system installer.
 */
sealed interface UpdateUi {
    data object Idle : UpdateUi
    data object Checking : UpdateUi
    data class Latest(val version: String) : UpdateUi
    data class Found(val update: TvUpdate) : UpdateUi
    data class Downloading(val update: TvUpdate, val done: Long, val total: Long) : UpdateUi
    /**
     * The checked APK; [needsPermission] while the system does not let the app install packages,
     * [installing] while streaming the APK into [PackageInstaller.Session].
     */
    data class Ready(
        val update: TvUpdate,
        val path: String,
        val needsPermission: Boolean = false,
        val installing: Boolean = false,
        val permissionAttempted: Boolean = false,
    ) : UpdateUi
    /** With [update], retrying downloads it again; without, it checks again. */
    data class Failed(val message: String, val update: TvUpdate? = null) : UpdateUi
}

/** The release named by [UpdateUi] states past a check. */
val UpdateUi.release: TvUpdate?
    get() = when (this) {
        is UpdateUi.Found -> update
        is UpdateUi.Downloading -> update
        is UpdateUi.Ready -> update
        is UpdateUi.Failed -> update
        else -> null
    }

internal fun checked(r: TvUpdate): UpdateUi = when {
    !r.newer -> UpdateUi.Latest(r.latest)
    r.asset.isEmpty() -> UpdateUi.Failed("新版本 ${r.latest} 没有适合这台设备的安装包")
    else -> UpdateUi.Found(r)
}

/** One poll of the core's download; an empty state is a cancelled one. */
internal fun downloadStep(update: TvUpdate, d: TvDownload): UpdateUi = when (d.state) {
    "downloading" -> UpdateUi.Downloading(update, d.done, d.total)
    "ready" -> UpdateUi.Ready(update, d.path)
    "failed" -> UpdateUi.Failed(d.error.ifEmpty { "下载失败" }, update)
    else -> UpdateUi.Found(update)
}

/** Release notes are the desktop's Markdown: drop the emphasis marks a TV shows as text. */
internal fun plainNotes(notes: String): String = notes.replace("**", "").replace("`", "").trim()

/** 0.2.91 · 标准版 · arm64-v8a */
fun appVersionLine(context: Context): String {
    val variant = if (BuildConfig.APPLICATION_ID.endsWith(".legacy")) "API 22 兼容版" else "标准版"
    return listOfNotNull(BuildConfig.VERSION_NAME.substringBefore('-'), variant, runningAbi(context)).joinToString(" · ")
}

/** Immediate outcome of handing a downloaded APK to Android's installer. */
sealed interface ApkInstallResult {
    /** Streamed into [PackageInstaller.Session]; confirmation/result arrives via [ApkInstallReceiver]. */
    data object SessionCommitted : ApkInstallResult
    /** Fell back to external ACTION_VIEW installer activity. */
    data object StartedFallback : ApkInstallResult
    data class Failed(val message: String) : ApkInstallResult
}

/** Asynchronous status broadcast from [PackageInstaller.Session.commit]. */
sealed interface ApkInstallEvent {
    data object PendingUserAction : ApkInstallEvent
    data object Succeeded : ApkInstallEvent
    data object Aborted : ApkInstallEvent
    data class Failed(val message: String) : ApkInstallEvent
}

internal fun validateApkArchive(
    fileExists: Boolean,
    fileLength: Long,
    expectedPackage: String,
    parsedPackage: String?,
): String? = when {
    !fileExists || fileLength <= 0L -> "安装包文件不存在或为空，请重新下载"
    parsedPackage.isNullOrBlank() -> "安装包无法解析，可能与当前系统不兼容或文件损坏"
    parsedPackage != expectedPackage -> "安装包类型不匹配（当前 $expectedPackage，安装包 $parsedPackage）"
    else -> null
}

internal fun installEventFromStatus(status: Int, statusMessage: String?): ApkInstallEvent = when (status) {
    PackageInstaller.STATUS_PENDING_USER_ACTION -> ApkInstallEvent.PendingUserAction
    PackageInstaller.STATUS_SUCCESS -> ApkInstallEvent.Succeeded
    PackageInstaller.STATUS_FAILURE_ABORTED -> ApkInstallEvent.Aborted
    PackageInstaller.STATUS_FAILURE_STORAGE -> ApkInstallEvent.Failed("存储空间不足，无法安装更新")
    PackageInstaller.STATUS_FAILURE_INCOMPATIBLE -> ApkInstallEvent.Failed("安装包与当前设备不兼容")
    PackageInstaller.STATUS_FAILURE_CONFLICT -> ApkInstallEvent.Failed("与已安装应用签名冲突，请卸载后手动安装")
    PackageInstaller.STATUS_FAILURE_INVALID -> ApkInstallEvent.Failed(withDetail("安装包无效或解析失败", statusMessage))
    PackageInstaller.STATUS_FAILURE_BLOCKED -> ApkInstallEvent.Failed(withDetail("系统禁止安装此更新", statusMessage))
    else -> ApkInstallEvent.Failed(withDetail("安装失败", statusMessage))
}

internal fun applyInstallEvent(current: UpdateUi, event: ApkInstallEvent): Pair<UpdateUi, String?> {
    if (current !is UpdateUi.Ready) return current to null
    return when (event) {
        ApkInstallEvent.PendingUserAction -> current.copy(installing = false) to null
        ApkInstallEvent.Succeeded -> current.copy(installing = false) to "更新安装完成"
        ApkInstallEvent.Aborted -> current.copy(installing = false) to "已取消安装"
        is ApkInstallEvent.Failed -> UpdateUi.Failed(event.message, current.update) to null
    }
}

private fun withDetail(prefix: String, detail: String?): String {
    val clean = detail?.trim().orEmpty()
    return if (clean.isEmpty()) prefix else "$prefix（$clean）"
}

/**
 * Grants world-read on [apk] and world-traverse on every parent directory up through [cacheDir]'s
 * parent (`dataDir`), so Android 6 and older external installers can open `file://` URIs (#410).
 */
@Suppress("SetWorldReadable")
internal fun readableByOthers(cacheDir: File, apk: File) {
    apk.setReadable(true, false)
    val stopAt = cacheDir.parentFile ?: cacheDir
    var dir = apk.parentFile
    while (dir != null) {
        dir.setExecutable(true, false)
        if (dir == stopAt) break
        dir = dir.parentFile
    }
    stopAt.setExecutable(true, false)
}

/**
 * Hands a checked APK to Android's [PackageInstaller.Session] so the full archive is staged inside
 * the system installer before our app leaves the foreground (#410), avoiding LMK process death,
 * cache eviction, and OEM FileProvider/file:// parse failures. Falls back to ACTION_VIEW if session
 * creation or commit throws, or if the committed session never answers (#975).
 */
object ApkInstall {
    private const val TAG = "ApkInstall"
    internal const val ACTION_INSTALL_RESULT = "dev.margbug.mydouyin.tv.action.INSTALL_RESULT"
    internal const val EXTRA_APK_PATH = "apk_path"

    /**
     * How long a committed session may stay silent before ACTION_VIEW takes over. VIDDA's Android 11
     * ROM seals and commits the session but never sends any status, not even PENDING_USER_ACTION (#975).
     */
    internal const val COMMIT_ANSWER_TIMEOUT_MS = 8_000L

    @Volatile
    private var confirmedSessionId: Int = -1

    /** The committed session the watchdog still waits on; set before commit, cleared by its first status. */
    @Volatile
    private var unansweredSessionId: Int = -1

    /** Sessions this app abandoned; their late ABORTED broadcasts are not about the current install. */
    private val abandonedSessionIds: MutableSet<Int> = java.util.Collections.synchronizedSet(HashSet())

    private val main by lazy { Handler(Looper.getMainLooper()) }

    private val _events = MutableSharedFlow<ApkInstallEvent>(extraBufferCapacity = 4)
    val events: SharedFlow<ApkInstallEvent> = _events

    internal fun emitEvent(event: ApkInstallEvent) {
        _events.tryEmit(event)
    }

    internal fun markSessionConfirmed(sessionId: Int) {
        if (sessionId >= 0) confirmedSessionId = sessionId
    }

    internal fun wasSessionConfirmed(sessionId: Int): Boolean =
        sessionId >= 0 && confirmedSessionId == sessionId

    /** Records that [sessionId] answered; false when it is a session this app already abandoned. */
    internal fun answered(sessionId: Int): Boolean {
        if (sessionId in abandonedSessionIds) return false
        if (sessionId == unansweredSessionId) unansweredSessionId = -1
        return true
    }

    /**
     * Android 8 asks the user to let each app install packages. Before it one global 未知来源 switch
     * decides: off, the system installer refuses the APK with the ROM's own words (a Skyworth 5.1 TV
     * sends the user to the maker's website, #1054), so the update asks for the switch first (#1065).
     */
    fun allowed(context: Context): Boolean =
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) {
            @Suppress("DEPRECATION")
            runCatching { Settings.Secure.getInt(context.contentResolver, Settings.Secure.INSTALL_NON_MARKET_APPS, 1) != 0 }.getOrDefault(true)
        } else {
            runCatching { context.packageManager.canRequestPackageInstalls() }.getOrDefault(true)
        }

    /** Whether the app's activity is off screen; set by [MainActivity] (#1065). */
    @Volatile
    private var inBackground = false

    /** The installer screen waiting for the app to come back on screen. */
    @Volatile
    private var deferredLaunch: Intent? = null

    fun onAppBackground() {
        inBackground = true
    }

    /** Opens the installer screen an off-screen install could not open, from the activity now on screen. */
    fun onAppForeground(activity: Context) {
        inBackground = false
        val intent = deferredLaunch ?: return
        deferredLaunch = null
        runCatching { activity.startActivity(intent) }.onFailure { Log.w(TAG, "deferred installer screen failed", it) }
    }

    /**
     * Opens [intent], an installer screen. Android 10+ silently drops an activity start from an app
     * that is off screen, as when a download finishes after the user left (HyperOS on a Xiaomi
     * 22041216C never showed the confirmation, #1065): such a start waits for [onAppForeground].
     */
    internal fun launch(context: Context, intent: Intent, sdkInt: Int = Build.VERSION.SDK_INT) {
        if (sdkInt >= Build.VERSION_CODES.Q && inBackground) {
            Log.i(TAG, "app off screen, installer screen waits for it: ${intent.action}")
            deferredLaunch = intent
            return
        }
        context.startActivity(intent)
    }

    fun start(context: Context, apk: File): ApkInstallResult {
        val archiveErr = validateApkArchive(
            fileExists = apk.isFile,
            fileLength = if (apk.isFile) apk.length() else 0L,
            expectedPackage = context.packageName,
            parsedPackage = if (apk.isFile && apk.length() > 0L) parseArchivePackageName(context, apk) else null,
        )
        if (archiveErr != null) {
            return ApkInstallResult.Failed(archiveErr)
        }
        return try {
            val sessionId = installViaSession(context, apk)
            main.postDelayed({ fallBackIfUnanswered(context, sessionId, apk) }, COMMIT_ANSWER_TIMEOUT_MS)
            ApkInstallResult.SessionCommitted
        } catch (t: Throwable) {
            Log.w(TAG, "PackageInstaller.Session failed, falling back to ACTION_VIEW", t)
            startViaActionView(context, apk)
        }
    }

    private fun parseArchivePackageName(context: Context, apk: File): String? = runCatching {
        val pm = context.packageManager
        val info = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
            pm.getPackageArchiveInfo(apk.absolutePath, PackageManager.PackageInfoFlags.of(0))
        } else {
            @Suppress("DEPRECATION")
            pm.getPackageArchiveInfo(apk.absolutePath, 0)
        }
        info?.packageName
    }.getOrNull()

    /**
     * The #975 watchdog, on the main thread like [ApkInstallReceiver]: a session still silent after
     * [COMMIT_ANSWER_TIMEOUT_MS] is abandoned and the APK goes to the ACTION_VIEW installer instead.
     */
    private fun fallBackIfUnanswered(context: Context, sessionId: Int, apk: File) {
        if (unansweredSessionId != sessionId) return
        unansweredSessionId = -1
        Log.w(TAG, "session $sessionId gave no status in ${COMMIT_ANSWER_TIMEOUT_MS}ms, falling back to ACTION_VIEW")
        abandon(context.packageManager.packageInstaller, sessionId)
        emitEvent(
            when (val fb = startViaActionView(context, apk)) {
                is ApkInstallResult.Failed -> ApkInstallEvent.Failed("系统安装程序没有响应，备用安装方式也失败：${fb.message}")
                else -> ApkInstallEvent.PendingUserAction
            },
        )
    }

    private fun abandon(installer: PackageInstaller, sessionId: Int) {
        abandonedSessionIds += sessionId
        runCatching { installer.abandonSession(sessionId) }
            .onFailure { Log.w(TAG, "abandonSession($sessionId) failed", it) }
    }

    /** Returns the committed session's id. */
    private fun installViaSession(context: Context, apk: File): Int {
        val installer = context.packageManager.packageInstaller
        // Sessions a silent ROM left sealed and committed pile up across attempts (#975).
        runCatching { installer.mySessions }.getOrDefault(emptyList()).forEach { abandon(installer, it.sessionId) }
        val length = apk.length()
        val params = PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL).apply {
            setSize(length)
            setAppPackageName(context.packageName)
        }
        val sessionId = installer.createSession(params)
        abandonedSessionIds -= sessionId
        try {
            installer.openSession(sessionId).use { session ->
                session.openWrite("update.apk", 0, length).use { out ->
                    apk.inputStream().use { input ->
                        input.copyTo(out, bufferSize = 64 * 1024)
                    }
                    session.fsync(out)
                }
                val callback = Intent(context, ApkInstallReceiver::class.java)
                    .setAction(ACTION_INSTALL_RESULT)
                    .putExtra(EXTRA_APK_PATH, apk.absolutePath)
                val flags = PendingIntent.FLAG_UPDATE_CURRENT or
                    if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.S) PendingIntent.FLAG_MUTABLE else 0
                val pi = PendingIntent.getBroadcast(context, sessionId, callback, flags)
                unansweredSessionId = sessionId
                session.commit(pi.intentSender)
            }
        } catch (t: Throwable) {
            abandon(installer, sessionId)
            throw t
        }
        return sessionId
    }

    internal fun startViaActionView(context: Context, apk: File): ApkInstallResult {
        return try {
            val uri = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.N) {
                FileProvider.getUriForFile(context, "${context.packageName}.update", apk)
            } else {
                // Before Android 7 the installer reads file:// URIs directly as another UID.
                readableByOthers(context.cacheDir, apk)
                Uri.fromFile(apk)
            }
            val intent = Intent(Intent.ACTION_VIEW)
                .setDataAndType(uri, "application/vnd.android.package-archive")
                .addFlags(Intent.FLAG_ACTIVITY_NEW_TASK or Intent.FLAG_GRANT_READ_URI_PERMISSION)
            launch(context, intent)
            ApkInstallResult.StartedFallback
        } catch (_: ActivityNotFoundException) {
            ApkInstallResult.Failed("这台设备没有系统安装器，打不开安装包")
        } catch (_: SecurityException) {
            ApkInstallResult.Failed("系统拒绝打开安装包")
        } catch (t: Throwable) {
            ApkInstallResult.Failed(withDetail("无法打开系统安装器", t.message))
        }
    }

    internal fun permissionSettingsIntents(packageName: String, sdkInt: Int = Build.VERSION.SDK_INT): List<Intent> {
        val pkgUri = Uri.parse("package:$packageName")
        // Before Android 8 the 未知来源 switch is in 安全, and app details has none.
        if (sdkInt < Build.VERSION_CODES.O) return listOf(Intent(Settings.ACTION_SECURITY_SETTINGS), Intent(Settings.ACTION_SETTINGS))
        return listOf(
            Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES, pkgUri),
            // Android 8 Leanback TvSettings often omits <data android:scheme="package"/> on its filter.
            Intent(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES),
            // Xiaomi MIUI TV and domestic TV ROMs often omit MANAGE_UNKNOWN_APP_SOURCES and place the
            // install toggle under app details, global security settings, app list, or root settings.
            Intent(Settings.ACTION_APPLICATION_DETAILS_SETTINGS, pkgUri),
            Intent(Settings.ACTION_SECURITY_SETTINGS),
            Intent(Settings.ACTION_MANAGE_APPLICATIONS_SETTINGS),
            Intent(Settings.ACTION_SETTINGS),
        )
    }

    /** The system page that lets this app install packages; false when the box has none. */
    fun openPermissionSettings(context: Context): Boolean =
        permissionSettingsIntents(context.packageName).any { intent ->
            runCatching { context.startActivity(intent.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }.isSuccess
        }
}

/** Receives [PackageInstaller.Session.commit] results and opens the system confirmation UI. */
class ApkInstallReceiver : BroadcastReceiver() {
    override fun onReceive(context: Context, intent: Intent) {
        val status = intent.getIntExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE)
        val sessionId = intent.getIntExtra(PackageInstaller.EXTRA_SESSION_ID, -1)
        val message = intent.getStringExtra(PackageInstaller.EXTRA_STATUS_MESSAGE)
        val apk = intent.getStringExtra(ApkInstall.EXTRA_APK_PATH)?.let(::File)?.takeIf { it.isFile }
        if (!ApkInstall.answered(sessionId)) return
        if (status == PackageInstaller.STATUS_PENDING_USER_ACTION) {
            val confirm: Intent? = runCatching {
                if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.TIRAMISU) {
                    intent.getParcelableExtra(Intent.EXTRA_INTENT, Intent::class.java)
                } else {
                    @Suppress("DEPRECATION")
                    intent.getParcelableExtra(Intent.EXTRA_INTENT)
                }
            }.getOrNull()
            if (confirm != null) {
                val launched = runCatching { ApkInstall.launch(context, confirm.addFlags(Intent.FLAG_ACTIVITY_NEW_TASK)) }.isSuccess
                if (launched) {
                    ApkInstall.markSessionConfirmed(sessionId)
                    ApkInstall.emitEvent(ApkInstallEvent.PendingUserAction)
                    return
                }
            }
            if (apk != null && fallbackToActionView(context, apk)) return
            val err = if (confirm == null) "系统未返回安装确认页面" else "无法打开系统安装确认页面"
            ApkInstall.emitEvent(ApkInstallEvent.Failed(err))
            return
        }
        val unpromptedSessionRejected = !ApkInstall.wasSessionConfirmed(sessionId) &&
            (status == PackageInstaller.STATUS_FAILURE_BLOCKED || status == PackageInstaller.STATUS_FAILURE)
        if (unpromptedSessionRejected && apk != null && fallbackToActionView(context, apk)) return
        ApkInstall.emitEvent(installEventFromStatus(status, message))
    }

    private fun fallbackToActionView(context: Context, apk: File): Boolean =
        when (val fb = ApkInstall.startViaActionView(context, apk)) {
            ApkInstallResult.StartedFallback -> {
                ApkInstall.emitEvent(ApkInstallEvent.PendingUserAction)
                true
            }
            is ApkInstallResult.Failed -> {
                ApkInstall.emitEvent(ApkInstallEvent.Failed(fb.message))
                true
            }
            ApkInstallResult.SessionCommitted -> false
        }
}
