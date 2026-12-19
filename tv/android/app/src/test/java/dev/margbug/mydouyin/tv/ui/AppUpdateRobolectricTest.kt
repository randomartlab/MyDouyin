package dev.margbug.mydouyin.tv.ui

import android.content.Context
import android.content.ContextWrapper
import android.content.Intent
import android.content.IntentSender
import android.content.pm.PackageInfo
import android.content.pm.PackageInstaller
import android.content.pm.PackageManager
import android.provider.Settings
import androidx.core.content.FileProvider
import dev.margbug.mydouyin.tv.core.CoreRuntime
import dev.margbug.mydouyin.tv.core.TvUpdate
import java.io.File
import java.nio.file.Files
import java.util.concurrent.TimeUnit
import kotlinx.coroutines.CoroutineScope
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.Job
import kotlinx.coroutines.launch
import org.junit.Assert.assertEquals
import org.junit.Assert.assertFalse
import org.junit.Assert.assertTrue
import org.junit.Before
import org.junit.Test
import org.junit.runner.RunWith
import org.robolectric.RobolectricTestRunner
import org.robolectric.RuntimeEnvironment
import org.robolectric.Shadows
import org.robolectric.annotation.Config
import org.robolectric.annotation.Implementation
import org.robolectric.annotation.Implements
import org.robolectric.shadows.ShadowPackageInstaller
import org.robolectric.shadows.ShadowLooper

@RunWith(RobolectricTestRunner::class)
class AppUpdateRobolectricTest {

    @Before
    fun resetFileProviderCache() {
        // Robolectric creates a new temp cacheDir per test method without resetting FileProvider.sCache.
        FileProvider::class.java.getDeclaredField("sCache").apply {
            isAccessible = true
            (get(null) as? MutableMap<*, *>)?.clear()
        }
    }

    @Test
    @Config(sdk = [26])
    fun openPermissionSettingsFallsBackWhenManageUnknownSourcesThrowsSecurityException() {
        val base = RuntimeEnvironment.getApplication()
        val attempted = mutableListOf<Pair<String?, String?>>()
        val ctx = object : ContextWrapper(base) {
            override fun startActivity(intent: Intent) {
                attempted += intent.action to intent.dataString
                // Android 8 Leanback TvSettings rejects MANAGE_UNKNOWN_APP_SOURCES carrying a package: URI
                // (or OEM TV ROM throws SecurityException on unexported per-app fragment), while accepting
                // bare MANAGE_UNKNOWN_APP_SOURCES without data URI.
                if (intent.action == Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES && intent.data != null) {
                    throw SecurityException("Not exported with package URI on OEM TV Settings")
                }
            }
        }

        assertTrue(ApkInstall.openPermissionSettings(ctx))
        assertEquals(2, attempted.size)
        assertEquals(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES to "package:${base.packageName}", attempted[0])
        assertEquals(Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES to null, attempted[1])

        val allBlocked = object : ContextWrapper(base) {
            override fun startActivity(intent: Intent) {
                throw SecurityException("Locked down TV box")
            }
        }
        assertFalse(ApkInstall.openPermissionSettings(allBlocked))
    }

    @Test
    @Config(sdk = [26])
    fun openPermissionSettingsWalksXiaomiFallbackChainToRootSettings() {
        val base = RuntimeEnvironment.getApplication()
        val attempted = mutableListOf<Pair<String?, String?>>()
        val xiaomiRom = object : ContextWrapper(base) {
            override fun startActivity(intent: Intent) {
                attempted += intent.action to intent.dataString
                if (intent.action != Settings.ACTION_SETTINGS) {
                    throw android.content.ActivityNotFoundException("Stripped MIUI TV settings: ${intent.action}")
                }
            }
        }

        assertTrue(ApkInstall.openPermissionSettings(xiaomiRom))
        assertEquals(
            listOf(
                Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES to "package:${base.packageName}",
                Settings.ACTION_MANAGE_UNKNOWN_APP_SOURCES to null,
                Settings.ACTION_APPLICATION_DETAILS_SETTINGS to "package:${base.packageName}",
                Settings.ACTION_SECURITY_SETTINGS to null,
                Settings.ACTION_MANAGE_APPLICATIONS_SETTINGS to null,
                Settings.ACTION_SETTINGS to null,
            ),
            attempted,
        )
    }

    @Test
    @Config(sdk = [26])
    fun allowedDoesNotCrashWhenPackageManagerThrowsOnStrippedAndroid8TvRom() {
        val base = RuntimeEnvironment.getApplication()
        val brokenPm = object : PackageManagerWrapper(base.packageManager) {
            override fun canRequestPackageInstalls(): Boolean {
                throw SecurityException("AppOps OP_REQUEST_INSTALL_PACKAGES unavailable")
            }
        }
        val ctx = object : ContextWrapper(base) {
            override fun getPackageManager(): PackageManager = brokenPm
        }
        assertTrue(ApkInstall.allowed(ctx))
    }

    @Test
    @Config(sdk = [23, 26])
    fun startReturnsFailedInsteadOfCrashingWhenArchiveParseOrActionViewThrows() {
        val base = RuntimeEnvironment.getApplication()
        val dir = Files.createTempDirectory("mydouyin-update-test").toFile()
        try {
            val apk = File(dir, "mydouyin-tv-0.3.1-armeabi-v7a.apk").apply {
                writeBytes(ByteArray(1024) { 0x50 })
            }

            val throwingArchivePm = object : PackageManagerWrapper(base.packageManager) {
                @Deprecated("Deprecated in Java")
                override fun getPackageArchiveInfo(archiveFilePath: String, flags: Int): PackageInfo? {
                    throw RuntimeException("OEM PackageParser crash")
                }
            }
            val ctx1 = object : ContextWrapper(base) {
                override fun getPackageManager(): PackageManager = throwingArchivePm
            }
            val res1 = ApkInstall.start(ctx1, apk)
            assertTrue("expected ApkInstallResult.Failed, got $res1", res1 is ApkInstallResult.Failed)

            val validArchivePm = object : PackageManagerWrapper(base.packageManager) {
                @Deprecated("Deprecated in Java")
                override fun getPackageArchiveInfo(archiveFilePath: String, flags: Int): PackageInfo {
                    return PackageInfo().apply { packageName = base.packageName }
                }
                override fun getPackageInstaller(): PackageInstaller {
                    throw IllegalStateException("Session disabled by OEM")
                }
            }
            val ctx2 = object : ContextWrapper(base) {
                override fun getPackageManager(): PackageManager = validArchivePm
                override fun startActivity(intent: Intent) {
                    throw IllegalArgumentException("Bad installer URI on OEM ROM")
                }
            }
            val res2 = ApkInstall.start(ctx2, apk)
            assertTrue("expected ApkInstallResult.Failed, got $res2", res2 is ApkInstallResult.Failed)
        } finally {
            dir.deleteRecursively()
        }
    }

    @Test
    @Config(sdk = [23, 26])
    fun receiverFallsBackToActionViewWhenConfirmActivityBlockedOnTvRom() {
        val base = RuntimeEnvironment.getApplication()
        val updateDir = File(base.cacheDir, "core/update/1").apply { mkdirs() }
        val apk = File(updateDir, "mydouyin-tv-0.3.1-armeabi-v7a.apk").apply {
            writeBytes(ByteArray(512) { 1 })
        }
        val launched = mutableListOf<Intent>()
        val ctx = object : ContextWrapper(base) {
            override fun startActivity(intent: Intent) {
                if (intent.action == "android.content.pm.action.CONFIRM_PERMISSIONS") {
                    throw SecurityException("OEM TV stripped AOSP session confirm UI")
                }
                launched += intent
            }
        }

        val confirm = Intent("android.content.pm.action.CONFIRM_PERMISSIONS")
        val broadcast = Intent(ctx, ApkInstallReceiver::class.java)
            .setAction(ApkInstall.ACTION_INSTALL_RESULT)
            .putExtra(PackageInstaller.EXTRA_SESSION_ID, 42)
            .putExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_PENDING_USER_ACTION)
            .putExtra(Intent.EXTRA_INTENT, confirm)
            .putExtra("apk_path", apk.absolutePath)

        ApkInstallReceiver().onReceive(ctx, broadcast)

        assertEquals("should fall back to ACTION_VIEW installer", 1, launched.size)
        assertEquals(Intent.ACTION_VIEW, launched.single().action)
        assertEquals("application/vnd.android.package-archive", launched.single().type)

        launched.clear()
        val blockedBroadcast = Intent(ctx, ApkInstallReceiver::class.java)
            .setAction(ApkInstall.ACTION_INSTALL_RESULT)
            .putExtra(PackageInstaller.EXTRA_SESSION_ID, 43)
            .putExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE_BLOCKED)
            .putExtra("apk_path", apk.absolutePath)

        ApkInstallReceiver().onReceive(ctx, blockedBroadcast)

        assertEquals("blocked unprompted session should fall back to ACTION_VIEW installer", 1, launched.size)
        assertEquals(Intent.ACTION_VIEW, launched.single().action)
        Shadows.shadowOf(base).clearNextStartedActivities()
    }

    /** A box whose installer parses our APK; [launch] sees every activity start. */
    private fun installerBox(launch: (Intent) -> Unit): Pair<ContextWrapper, File> {
        val base = RuntimeEnvironment.getApplication()
        val pm = object : PackageManagerWrapper(base.packageManager) {
            @Deprecated("Deprecated in Java")
            override fun getPackageArchiveInfo(archiveFilePath: String, flags: Int): PackageInfo =
                PackageInfo().apply { packageName = base.packageName }
        }
        val ctx = object : ContextWrapper(base) {
            override fun getPackageManager(): PackageManager = pm
            override fun startActivity(intent: Intent) = launch(intent)
        }
        val apk = File(File(base.cacheDir, "core/update/1").apply { mkdirs() }, "mydouyin-tv-0.4.2-arm64-v8a.apk")
            .apply { writeBytes(ByteArray(2048) { 7 }) }
        return ctx to apk
    }

    private fun collectInstallEvents(): Pair<MutableList<ApkInstallEvent>, Job> {
        val events = mutableListOf<ApkInstallEvent>()
        val job = CoroutineScope(Dispatchers.Unconfined).launch { ApkInstall.events.collect { events += it } }
        return events to job
    }

    /** Robolectric's session answers its commit at once; VIDDA's Android 11 installer never does (#975). */
    @Implements(PackageInstaller.Session::class)
    class SilentSession : ShadowPackageInstaller.ShadowSession() {
        @Implementation
        override fun commit(statusReceiver: IntentSender) = Unit
    }

    /** #975: 12 sealed, committed sessions had piled up on the VIDDA projector. */
    @Test
    @Config(sdk = [30], shadows = [SilentSession::class])
    fun startAbandonsSessionsEarlierAttemptsLeftBehind() {
        val (ctx, apk) = installerBox { }
        val installer = ctx.packageManager.packageInstaller
        val zombies = List(3) {
            installer.createSession(PackageInstaller.SessionParams(PackageInstaller.SessionParams.MODE_FULL_INSTALL))
        }

        assertEquals(ApkInstallResult.SessionCommitted, ApkInstall.start(ctx, apk))

        val left = installer.mySessions.map { it.sessionId }
        assertEquals(1, left.size)
        assertTrue("zombies $zombies should be gone, left $left", left.none { it in zombies })
    }

    /** #975: VIDDA's Android 11 ROM committed the session and never answered; the UI waited forever. */
    @Test
    @Config(sdk = [26, 30], shadows = [SilentSession::class])
    fun silentSessionFallsBackToActionViewWithFileProvider() {
        val launched = mutableListOf<Intent>()
        val (ctx, apk) = installerBox { launched += it }
        val (events, job) = collectInstallEvents()
        try {
            assertEquals(ApkInstallResult.SessionCommitted, ApkInstall.start(ctx, apk))
            val sessionId = ctx.packageManager.packageInstaller.mySessions.single().sessionId

            ShadowLooper.idleMainLooper(ApkInstall.COMMIT_ANSWER_TIMEOUT_MS - 1, TimeUnit.MILLISECONDS)
            assertTrue("no fallback before the timeout", launched.isEmpty())

            ShadowLooper.idleMainLooper(1, TimeUnit.MILLISECONDS)
            val view = launched.single()
            assertEquals(Intent.ACTION_VIEW, view.action)
            assertEquals("application/vnd.android.package-archive", view.type)
            assertEquals("content", view.data?.scheme)
            assertEquals("${ctx.packageName}.update", view.data?.authority)
            assertTrue(view.flags and Intent.FLAG_GRANT_READ_URI_PERMISSION != 0)
            assertTrue("the silent session is abandoned", ctx.packageManager.packageInstaller.mySessions.isEmpty())
            assertEquals(listOf<ApkInstallEvent>(ApkInstallEvent.PendingUserAction), events)

            // Abandoning it makes the system report ABORTED; that is not the user cancelling.
            ApkInstallReceiver().onReceive(
                ctx,
                Intent(ApkInstall.ACTION_INSTALL_RESULT)
                    .putExtra(PackageInstaller.EXTRA_SESSION_ID, sessionId)
                    .putExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_FAILURE_ABORTED),
            )
            assertEquals(listOf<ApkInstallEvent>(ApkInstallEvent.PendingUserAction), events)
        } finally {
            job.cancel()
        }
    }

    @Test
    @Config(sdk = [30], shadows = [SilentSession::class])
    fun answeredSessionKeepsTheSystemConfirmationAndNeverFallsBack() {
        val launched = mutableListOf<Intent>()
        val (ctx, apk) = installerBox { launched += it }
        val (events, job) = collectInstallEvents()
        try {
            assertEquals(ApkInstallResult.SessionCommitted, ApkInstall.start(ctx, apk))
            val sessionId = ctx.packageManager.packageInstaller.mySessions.single().sessionId
            val confirm = Intent("android.content.pm.action.CONFIRM_INSTALL")

            ApkInstallReceiver().onReceive(
                ctx,
                Intent(ApkInstall.ACTION_INSTALL_RESULT)
                    .putExtra(PackageInstaller.EXTRA_SESSION_ID, sessionId)
                    .putExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_PENDING_USER_ACTION)
                    .putExtra(Intent.EXTRA_INTENT, confirm)
                    .putExtra(ApkInstall.EXTRA_APK_PATH, apk.absolutePath),
            )
            ShadowLooper.idleMainLooper(ApkInstall.COMMIT_ANSWER_TIMEOUT_MS * 2, TimeUnit.MILLISECONDS)

            assertEquals(listOf("android.content.pm.action.CONFIRM_INSTALL"), launched.map { it.action })
            assertTrue(launched.single().flags and Intent.FLAG_ACTIVITY_NEW_TASK != 0)
            assertEquals(listOf(sessionId), ctx.packageManager.packageInstaller.mySessions.map { it.sessionId })
            assertEquals(listOf<ApkInstallEvent>(ApkInstallEvent.PendingUserAction), events)
        } finally {
            job.cancel()
        }
    }

    @Test
    @Config(sdk = [30], shadows = [SilentSession::class])
    fun silentSessionWhoseFallbackAlsoFailsEndsInARetryableError() {
        val (ctx, apk) = installerBox { throw android.content.ActivityNotFoundException("no installer") }
        val (events, job) = collectInstallEvents()
        try {
            assertEquals(ApkInstallResult.SessionCommitted, ApkInstall.start(ctx, apk))
            ShadowLooper.idleMainLooper(ApkInstall.COMMIT_ANSWER_TIMEOUT_MS, TimeUnit.MILLISECONDS)

            val failed = events.single() as ApkInstallEvent.Failed
            assertEquals("系统安装程序没有响应，备用安装方式也失败：这台设备没有系统安装器，打不开安装包", failed.message)
            val release = TvUpdate(latest = "0.4.2", newer = true, asset = apk.name)
            val (ui, _) = applyInstallEvent(UpdateUi.Ready(release, apk.absolutePath, installing = true), failed)
            assertEquals(UpdateUi.Failed(failed.message, release), ui)
        } finally {
            job.cancel()
        }
    }

    /**
     * #1065: the download finished after the user left the app; Android 10+ (HyperOS on a Xiaomi
     * 22041216C) drops an activity start from an app off screen, so the confirmation never showed.
     */
    @Test
    @Config(sdk = [30], shadows = [SilentSession::class])
    fun anOffScreenInstallOpensTheConfirmationWhenTheAppComesBack() {
        val launched = mutableListOf<Intent>()
        val (ctx, apk) = installerBox { launched += it }
        val (events, job) = collectInstallEvents()
        try {
            assertEquals(ApkInstallResult.SessionCommitted, ApkInstall.start(ctx, apk))
            val sessionId = ctx.packageManager.packageInstaller.mySessions.single().sessionId
            ApkInstall.onAppBackground()
            ApkInstallReceiver().onReceive(
                ctx,
                Intent(ApkInstall.ACTION_INSTALL_RESULT)
                    .putExtra(PackageInstaller.EXTRA_SESSION_ID, sessionId)
                    .putExtra(PackageInstaller.EXTRA_STATUS, PackageInstaller.STATUS_PENDING_USER_ACTION)
                    .putExtra(Intent.EXTRA_INTENT, Intent("android.content.pm.action.CONFIRM_INSTALL"))
                    .putExtra(ApkInstall.EXTRA_APK_PATH, apk.absolutePath),
            )
            assertTrue("nothing opens off screen", launched.isEmpty())
            assertEquals(listOf<ApkInstallEvent>(ApkInstallEvent.PendingUserAction), events)

            ApkInstall.onAppForeground(ctx)
            assertEquals(listOf("android.content.pm.action.CONFIRM_INSTALL"), launched.map { it.action })
            assertTrue(launched.single().flags and Intent.FLAG_ACTIVITY_NEW_TASK != 0)
            ApkInstall.onAppForeground(ctx)
            assertEquals("it opens once", 1, launched.size)
            assertEquals(listOf(sessionId), ctx.packageManager.packageInstaller.mySessions.map { it.sessionId })
        } finally {
            ApkInstall.onAppForeground(ctx)
            job.cancel()
        }
    }

    @Test
    @Config(sdk = [34])
    fun anOffScreenFallbackInstallerWaitsForTheAppToo() {
        val launched = mutableListOf<Intent>()
        val (ctx, apk) = installerBox { launched += it }
        try {
            ApkInstall.onAppBackground()
            assertEquals(ApkInstallResult.StartedFallback, ApkInstall.startViaActionView(ctx, apk))
            assertTrue(launched.isEmpty())
            ApkInstall.onAppForeground(ctx)
            assertEquals(Intent.ACTION_VIEW, launched.single().action)
        } finally {
            ApkInstall.onAppForeground(ctx)
        }
    }

    /** Android 9 and older let a background app open an activity: nothing waits there. */
    @Test
    @Config(sdk = [28])
    fun beforeAndroid10AnOffScreenInstallOpensAtOnce() {
        val launched = mutableListOf<Intent>()
        val (ctx, apk) = installerBox { launched += it }
        try {
            ApkInstall.onAppBackground()
            assertEquals(ApkInstallResult.StartedFallback, ApkInstall.startViaActionView(ctx, apk))
            assertEquals(1, launched.size)
        } finally {
            ApkInstall.onAppForeground(ctx)
        }
    }

    /**
     * #1054 / #1065: before Android 8 the global 未知来源 switch decides. Off, the system installer
     * refused the update in the ROM's own words; now the update asks for the switch, in 安全.
     */
    @Test
    @Config(sdk = [23])
    fun beforeAndroid8TheUnknownSourcesSwitchDecidesAndLivesInSecurity() {
        val ctx = RuntimeEnvironment.getApplication()
        @Suppress("DEPRECATION")
        Settings.Secure.putInt(ctx.contentResolver, Settings.Secure.INSTALL_NON_MARKET_APPS, 0)
        assertFalse(ApkInstall.allowed(ctx))
        @Suppress("DEPRECATION")
        Settings.Secure.putInt(ctx.contentResolver, Settings.Secure.INSTALL_NON_MARKET_APPS, 1)
        assertTrue(ApkInstall.allowed(ctx))
        assertEquals(
            listOf(Settings.ACTION_SECURITY_SETTINGS, Settings.ACTION_SETTINGS),
            ApkInstall.permissionSettingsIntents(ctx.packageName, sdkInt = 22).map { it.action },
        )
    }

    @Test
    @Config(sdk = [23, 26])
    fun deviceLineHandlesNullNativeLibraryDirWithoutCrashing() {
        val base = RuntimeEnvironment.getApplication()
        val saved = base.applicationInfo.nativeLibraryDir
        try {
            base.applicationInfo.nativeLibraryDir = null
            val line = CoreRuntime.deviceLine(base)
            assertTrue(line.contains("Android"))
        } finally {
            base.applicationInfo.nativeLibraryDir = saved
        }
    }
}

@Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
private open class PackageManagerWrapper(private val delegate: PackageManager) : PackageManager() {
    override fun getPackageInfo(packageName: String, flags: Int) = delegate.getPackageInfo(packageName, flags)
    override fun getPackageInfo(versionedPackage: android.content.pm.VersionedPackage, flags: Int) = delegate.getPackageInfo(versionedPackage, flags)
    override fun currentToCanonicalPackageNames(names: Array<out String>): Array<String> = delegate.currentToCanonicalPackageNames(names)
    override fun canonicalToCurrentPackageNames(names: Array<out String>): Array<String> = delegate.canonicalToCurrentPackageNames(names)
    override fun getLaunchIntentForPackage(packageName: String) = delegate.getLaunchIntentForPackage(packageName)
    override fun getLeanbackLaunchIntentForPackage(packageName: String) = delegate.getLeanbackLaunchIntentForPackage(packageName)
    override fun getPackageGids(packageName: String): IntArray = delegate.getPackageGids(packageName)
    override fun getPackageGids(packageName: String, flags: Int): IntArray = delegate.getPackageGids(packageName, flags)
    override fun getPackageUid(packageName: String, flags: Int) = delegate.getPackageUid(packageName, flags)
    override fun getPermissionInfo(name: String, flags: Int) = delegate.getPermissionInfo(name, flags)
    override fun queryPermissionsByGroup(permissionGroup: String?, flags: Int) = delegate.queryPermissionsByGroup(permissionGroup, flags)
    override fun getPermissionGroupInfo(name: String, flags: Int) = delegate.getPermissionGroupInfo(name, flags)
    override fun getAllPermissionGroups(flags: Int) = delegate.getAllPermissionGroups(flags)
    override fun getApplicationInfo(packageName: String, flags: Int) = delegate.getApplicationInfo(packageName, flags)
    override fun getActivityInfo(component: android.content.ComponentName, flags: Int) = delegate.getActivityInfo(component, flags)
    override fun getReceiverInfo(component: android.content.ComponentName, flags: Int) = delegate.getReceiverInfo(component, flags)
    override fun getServiceInfo(component: android.content.ComponentName, flags: Int) = delegate.getServiceInfo(component, flags)
    override fun getProviderInfo(component: android.content.ComponentName, flags: Int) = delegate.getProviderInfo(component, flags)
    override fun checkSignatures(pkg1: String, pkg2: String) = delegate.checkSignatures(pkg1, pkg2)
    override fun checkSignatures(uid1: Int, uid2: Int) = delegate.checkSignatures(uid1, uid2)
    override fun getPackagesForUid(uid: Int): Array<String>? = delegate.getPackagesForUid(uid)
    override fun getNameForUid(uid: Int) = delegate.getNameForUid(uid)
    override fun getInstalledPackages(flags: Int) = delegate.getInstalledPackages(flags)
    override fun getPackagesHoldingPermissions(permissions: Array<out String>, flags: Int) = delegate.getPackagesHoldingPermissions(permissions, flags)
    override fun checkPermission(permName: String, pkgName: String) = delegate.checkPermission(permName, pkgName)
    override fun isPermissionRevokedByPolicy(permName: String, pkgName: String) = delegate.isPermissionRevokedByPolicy(permName, pkgName)
    override fun addPermission(info: android.content.pm.PermissionInfo) = delegate.addPermission(info)
    override fun addPermissionAsync(info: android.content.pm.PermissionInfo) = delegate.addPermissionAsync(info)
    override fun removePermission(name: String) = delegate.removePermission(name)
    override fun getInstalledApplications(flags: Int) = delegate.getInstalledApplications(flags)
    override fun isInstantApp() = delegate.isInstantApp
    override fun isInstantApp(packageName: String) = delegate.isInstantApp(packageName)
    override fun getInstantAppCookieMaxBytes() = delegate.instantAppCookieMaxBytes
    override fun getInstantAppCookie(): ByteArray = delegate.instantAppCookie
    override fun clearInstantAppCookie() = delegate.clearInstantAppCookie()
    override fun updateInstantAppCookie(cookie: ByteArray?) = delegate.updateInstantAppCookie(cookie)
    override fun getSystemSharedLibraryNames(): Array<String>? = delegate.systemSharedLibraryNames
    override fun getSharedLibraries(flags: Int) = delegate.getSharedLibraries(flags)
    override fun getChangedPackages(sequenceNumber: Int) = delegate.getChangedPackages(sequenceNumber)
    override fun getSystemAvailableFeatures(): Array<android.content.pm.FeatureInfo> = delegate.systemAvailableFeatures
    override fun hasSystemFeature(name: String) = delegate.hasSystemFeature(name)
    override fun hasSystemFeature(name: String, version: Int) = delegate.hasSystemFeature(name, version)
    override fun resolveActivity(intent: Intent, flags: Int) = delegate.resolveActivity(intent, flags)
    override fun queryIntentActivities(intent: Intent, flags: Int) = delegate.queryIntentActivities(intent, flags)
    override fun queryIntentActivityOptions(caller: android.content.ComponentName?, specifics: Array<out Intent>?, intent: Intent, flags: Int) =
        delegate.queryIntentActivityOptions(caller, specifics, intent, flags)
    override fun queryBroadcastReceivers(intent: Intent, flags: Int) = delegate.queryBroadcastReceivers(intent, flags)
    override fun resolveService(intent: Intent, flags: Int) = delegate.resolveService(intent, flags)
    override fun queryIntentServices(intent: Intent, flags: Int) = delegate.queryIntentServices(intent, flags)
    override fun queryIntentContentProviders(intent: Intent, flags: Int) = delegate.queryIntentContentProviders(intent, flags)
    override fun resolveContentProvider(name: String, flags: Int) = delegate.resolveContentProvider(name, flags)
    override fun queryContentProviders(processName: String?, uid: Int, flags: Int) = delegate.queryContentProviders(processName, uid, flags)
    override fun getInstrumentationInfo(className: android.content.ComponentName, flags: Int) = delegate.getInstrumentationInfo(className, flags)
    override fun queryInstrumentation(targetPackage: String, flags: Int) = delegate.queryInstrumentation(targetPackage, flags)
    override fun getDrawable(packageName: String, resid: Int, appInfo: android.content.pm.ApplicationInfo?) = delegate.getDrawable(packageName, resid, appInfo)
    override fun getActivityIcon(activityName: android.content.ComponentName) = delegate.getActivityIcon(activityName)
    override fun getActivityIcon(intent: Intent) = delegate.getActivityIcon(intent)
    override fun getActivityBanner(activityName: android.content.ComponentName) = delegate.getActivityBanner(activityName)
    override fun getActivityBanner(intent: Intent) = delegate.getActivityBanner(intent)
    override fun getDefaultActivityIcon() = delegate.defaultActivityIcon
    override fun getApplicationIcon(info: android.content.pm.ApplicationInfo) = delegate.getApplicationIcon(info)
    override fun getApplicationIcon(packageName: String) = delegate.getApplicationIcon(packageName)
    override fun getApplicationBanner(info: android.content.pm.ApplicationInfo) = delegate.getApplicationBanner(info)
    override fun getApplicationBanner(packageName: String) = delegate.getApplicationBanner(packageName)
    override fun getActivityLogo(activityName: android.content.ComponentName) = delegate.getActivityLogo(activityName)
    override fun getActivityLogo(intent: Intent) = delegate.getActivityLogo(intent)
    override fun getApplicationLogo(info: android.content.pm.ApplicationInfo) = delegate.getApplicationLogo(info)
    override fun getApplicationLogo(packageName: String) = delegate.getApplicationLogo(packageName)
    override fun getUserBadgedIcon(icon: android.graphics.drawable.Drawable, user: android.os.UserHandle) = delegate.getUserBadgedIcon(icon, user)
    override fun getUserBadgedDrawableForDensity(drawable: android.graphics.drawable.Drawable, user: android.os.UserHandle, badgeLocation: android.graphics.Rect?, badgeDensity: Int) =
        delegate.getUserBadgedDrawableForDensity(drawable, user, badgeLocation, badgeDensity)
    override fun getUserBadgedLabel(label: CharSequence, user: android.os.UserHandle) = delegate.getUserBadgedLabel(label, user)
    override fun getText(packageName: String, resid: Int, appInfo: android.content.pm.ApplicationInfo?) = delegate.getText(packageName, resid, appInfo)
    override fun getXml(packageName: String, resid: Int, appInfo: android.content.pm.ApplicationInfo?) = delegate.getXml(packageName, resid, appInfo)
    override fun getApplicationLabel(info: android.content.pm.ApplicationInfo) = delegate.getApplicationLabel(info)
    override fun getResourcesForActivity(activityName: android.content.ComponentName) = delegate.getResourcesForActivity(activityName)
    override fun getResourcesForApplication(app: android.content.pm.ApplicationInfo) = delegate.getResourcesForApplication(app)
    override fun getResourcesForApplication(packageName: String) = delegate.getResourcesForApplication(packageName)
    override fun verifyPendingInstall(id: Int, verificationCode: Int) = delegate.verifyPendingInstall(id, verificationCode)
    override fun extendVerificationTimeout(id: Int, verificationCodeAtTimeout: Int, millisecondsToDelay: Long) =
        delegate.extendVerificationTimeout(id, verificationCodeAtTimeout, millisecondsToDelay)
    override fun setInstallerPackageName(targetPackage: String, installerPackageName: String?) =
        delegate.setInstallerPackageName(targetPackage, installerPackageName)
    override fun getInstallerPackageName(packageName: String) = delegate.getInstallerPackageName(packageName)
    override fun addPackageToPreferred(packageName: String) = delegate.addPackageToPreferred(packageName)
    override fun removePackageFromPreferred(packageName: String) = delegate.removePackageFromPreferred(packageName)
    override fun getPreferredPackages(flags: Int) = delegate.getPreferredPackages(flags)
    override fun addPreferredActivity(filter: android.content.IntentFilter, match: Int, set: Array<out android.content.ComponentName>?, activity: android.content.ComponentName) =
        delegate.addPreferredActivity(filter, match, set, activity)
    override fun clearPackagePreferredActivities(packageName: String) = delegate.clearPackagePreferredActivities(packageName)
    override fun getPreferredActivities(outFilters: MutableList<android.content.IntentFilter>, outActivities: MutableList<android.content.ComponentName>, packageName: String?) =
        delegate.getPreferredActivities(outFilters, outActivities, packageName)
    override fun setComponentEnabledSetting(componentName: android.content.ComponentName, newState: Int, flags: Int) =
        delegate.setComponentEnabledSetting(componentName, newState, flags)
    override fun getComponentEnabledSetting(componentName: android.content.ComponentName) = delegate.getComponentEnabledSetting(componentName)
    override fun setApplicationEnabledSetting(packageName: String, newState: Int, flags: Int) =
        delegate.setApplicationEnabledSetting(packageName, newState, flags)
    override fun getApplicationEnabledSetting(packageName: String) = delegate.getApplicationEnabledSetting(packageName)
    override fun isSafeMode() = delegate.isSafeMode
    override fun setApplicationCategoryHint(packageName: String, categoryHint: Int) = delegate.setApplicationCategoryHint(packageName, categoryHint)
    override fun getPackageInstaller(): PackageInstaller = delegate.packageInstaller
    override fun canRequestPackageInstalls(): Boolean = delegate.canRequestPackageInstalls()
    override fun getPackageArchiveInfo(archiveFilePath: String, flags: Int): PackageInfo? = delegate.getPackageArchiveInfo(archiveFilePath, flags)
}
