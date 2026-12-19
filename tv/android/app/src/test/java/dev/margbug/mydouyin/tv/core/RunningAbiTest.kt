package dev.margbug.mydouyin.tv.core

import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class RunningAbiTest {
    private val arm = listOf("arm64-v8a", "armeabi-v7a")
    private val intel = listOf("x86_64", "x86")

    @Test fun extractedLibrariesIdentifyTheInstalledSplitEvenOnApi22() {
        assertEquals("armeabi-v7a", resolveRunningAbi("/data/app/pkg/lib/arm", false, arm))
        assertEquals("arm64-v8a", resolveRunningAbi("/lib/arm64/", null, arm))
        assertEquals("x86", resolveRunningAbi("/lib/x86", null, intel))
        assertEquals("x86_64", resolveRunningAbi("/lib/x86_64", true, intel))
    }

    @Test fun unknownDirectoryUsesProcessBitnessThenDevicePreference() {
        for (abis in listOf(arm, intel)) {
            assertEquals(abis.last(), resolveRunningAbi(null, false, abis))
            assertEquals(abis.first(), resolveRunningAbi("/lib", true, abis.reversed()))
            assertEquals(abis.first(), resolveRunningAbi(null, null, abis))
        }
        assertEquals("armeabi-v7a", resolveRunningAbi(null, false, listOf("armeabi-v7a")))
        assertNull(resolveRunningAbi(null, false, emptyList()))
    }
}
