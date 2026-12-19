package dev.margbug.mydouyin.tv.core

import android.content.Context
import android.os.Build
import android.os.Process

internal fun runningAbi(context: Context): String? = resolveRunningAbi(
    context.applicationInfo.nativeLibraryDir,
    if (Build.VERSION.SDK_INT >= 23) Process.is64Bit() else null,
    Build.SUPPORTED_ABIS.toList(),
)

internal fun resolveRunningAbi(nativeLibraryDir: String?, is64Bit: Boolean?, supportedAbis: List<String>): String? {
    // Android extracts a split's libraries into an instruction-set directory, including on API 22.
    return when (nativeLibraryDir?.trimEnd('/')?.substringAfterLast('/')) {
        "arm", "armeabi-v7a" -> "armeabi-v7a"
        "arm64", "arm64-v8a" -> "arm64-v8a"
        "x86" -> "x86"
        "x86_64" -> "x86_64"
        else -> supportedAbis.firstOrNull { is64Bit == null || it.contains("64") == is64Bit }
            ?: supportedAbis.firstOrNull()
    }
}
