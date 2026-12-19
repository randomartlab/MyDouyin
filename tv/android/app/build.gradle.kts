import java.util.Properties

plugins {
    id("com.android.application")
    id("org.jetbrains.kotlin.plugin.compose")
    id("org.jetbrains.kotlin.plugin.serialization")
}

// The release key stays outside the repository. keystore.properties (ignored)
// names storeFile, storePassword, keyAlias and keyPassword.
val keystore = Properties().apply {
    rootProject.file("keystore.properties").takeIf { it.exists() }?.inputStream()?.use { load(it) }
}

// -Papi22=true (scripts/build-android-tv.sh --api22) builds the Android 5.1 package
// (#144): its own application id, build directory and Go core, and the last
// AndroidX/Media3/Coil releases that still support API 22. The default build is unchanged.
val api22 = providers.gradleProperty("api22").map(String::toBoolean).getOrElse(false)
if (api22) {
    layout.buildDirectory.set(layout.projectDirectory.dir("build/api22"))
}

android {
    namespace = "dev.margbug.mydouyin.tv"
    // AndroidX dependencies require a newer compile SDK than targetSdk 35.
    compileSdk {
        version = release(37) { minorApiLevel = 2 }
    }

    defaultConfig {
        applicationId = "dev.margbug.mydouyin.tv"
        minSdk = if (api22) 22 else 23
        if (api22) applicationIdSuffix = ".legacy"
        targetSdk = 35
        // The mobile track's version (mobile-version.txt, or -PmobileVersion from release scripts),
        // independent of desktop mygo.json: 0.4.0 is versionCode 400 (major*10000 + minor*100 + patch).
        val mobileVersionText = providers.gradleProperty("mobileVersion").orNull?.trim()
            ?: rootProject.file("../../mobile-version.txt").readText().trim()
        val mobile = Regex("^(\\d+)\\.(\\d+)\\.(\\d+)$")
            .matchEntire(mobileVersionText)
            ?: error("invalid version in mobile-version.txt: $mobileVersionText")
        val (major, minor, patch) = mobile.destructured
        versionCode = major.toInt() * 10000 + minor.toInt() * 100 + patch.toInt()
        versionName = "$major.$minor.$patch-tv" + if (api22) "-api22" else ""
    }

    splits {
        abi {
            isEnable = true
            reset()
            include("arm64-v8a", "armeabi-v7a")
            // The universal APK is what a local debug build installs on any box.
            isUniversalApk = true
        }
    }

    signingConfigs {
        if (keystore.isNotEmpty()) {
            create("release") {
                storeFile = rootProject.file(keystore.getProperty("storeFile"))
                storePassword = keystore.getProperty("storePassword")
                keyAlias = keystore.getProperty("keyAlias")
                keyPassword = keystore.getProperty("keyPassword")
            }
        }
    }

    buildTypes {
        release {
            isMinifyEnabled = true
            isShrinkResources = true
            proguardFiles(getDefaultProguardFile("proguard-android-optimize.txt"), "proguard-rules.pro")
            signingConfig = signingConfigs.findByName("release")
        }
    }

    compileOptions {
        sourceCompatibility = JavaVersion.VERSION_17
        targetCompatibility = JavaVersion.VERSION_17
    }

    buildFeatures {
        compose = true
        buildConfig = true
    }

    if (api22) {
        sourceSets.named("main") {
            jniLibs.setSrcDirs(listOf("build/api22-jni"))
        }
    }

    packaging {
        // Sideloaded TV APKs ship directly without Play App Bundles: Deflate-compressing the
        // 16 KB-aligned Go core cuts single-ABI APKs from ~27 MiB to ~11.5 MiB and universal
        // APKs from ~51 MiB to ~20.5 MiB while extracting cleanly on Android 5.1 through 15+.
        jniLibs.useLegacyPackaging = true
    }

    testOptions {
        unitTests.isIncludeAndroidResources = true
        unitTests.isReturnDefaultValues = true
        // Seven Robolectric SDK sandboxes filled Gradle's default 512 MiB test heap: the worker hit
        // OutOfMemoryError and then hung on its own run queue instead of failing.
        unitTests.all { it.maxHeapSize = "1g" }
    }
}

dependencies {
    val composeBom = if (api22) "2025.11.00" else "2026.09.00"
    val tvMaterial = if (api22) "1.0.1" else "1.1.0"
    val activity = if (api22) "1.11.0" else "1.13.0"
    val lifecycle = if (api22) "2.9.4" else "2.10.0"
    val media3 = if (api22) "1.8.0" else "1.11.1"
    val coil = if (api22) "3.4.0" else "3.6.3"
    // CameraX 1.5+ needs API 23 (1.7 needs 24); 1.4.2 is the last line for API 21/22.
    val camerax = if (api22) "1.4.2" else "1.6.2"

    implementation(platform("androidx.compose:compose-bom:$composeBom"))
    implementation("androidx.compose.ui:ui")
    implementation("androidx.compose.foundation:foundation")
    implementation("androidx.tv:tv-material:$tvMaterial")
    implementation("androidx.activity:activity-compose:$activity")
    implementation("androidx.lifecycle:lifecycle-viewmodel-compose:$lifecycle")
    implementation("androidx.lifecycle:lifecycle-runtime-compose:$lifecycle")

    implementation("androidx.media3:media3-exoplayer:$media3")
    implementation("androidx.media3:media3-exoplayer-hls:$media3")
    implementation("androidx.media3:media3-exoplayer-dash:$media3")
    implementation("androidx.media3:media3-ui:$media3")
    implementation("androidx.media3:media3-datasource-okhttp:$media3")
    implementation("androidx.media3:media3-session:$media3")

    implementation("androidx.camera:camera-core:$camerax")
    implementation("androidx.camera:camera-camera2:$camerax")
    implementation("androidx.camera:camera-lifecycle:$camerax")
    implementation("androidx.camera:camera-view:$camerax")

    implementation("com.squareup.okhttp3:okhttp:4.12.0")
    implementation("org.jetbrains.kotlinx:kotlinx-serialization-json:1.13.0")
    implementation("org.jetbrains.kotlinx:kotlinx-coroutines-android:1.10.2")
    implementation("io.coil-kt.coil3:coil-compose:$coil")
    implementation("io.coil-kt.coil3:coil-network-okhttp:$coil")
    implementation("io.coil-kt.coil3:coil-gif:$coil")
    implementation("com.google.zxing:core:3.5.4")

    testImplementation("junit:junit:4.13.2")
    testImplementation("com.squareup.okhttp3:mockwebserver:4.12.0")
    testImplementation("org.jetbrains.kotlinx:kotlinx-coroutines-test:1.10.2")
    testImplementation(platform("androidx.compose:compose-bom:$composeBom"))
    testImplementation("androidx.compose.ui:ui-test-junit4")
    debugImplementation("androidx.compose.ui:ui-test-manifest")
    testImplementation("org.robolectric:robolectric:4.14.1")
}
