package dev.margbug.mydouyin.tv.ui

import androidx.compose.runtime.MutableState
import androidx.compose.runtime.compositionLocalOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp

/** Material compact-width breakpoint: below it a window is a phone in portrait. */
internal val CompactTouchWidth = 600.dp

/** Material compact-height breakpoint: below it a window is a phone in landscape. */
private val CompactTouchHeight = 480.dp

/** Material expanded-width breakpoint: a narrower portrait window has no room for the 240dp sidebar. */
private val ExpandedTouchWidth = 840.dp

/** Touch form factor. A phone stays [Phone] in landscape; only a tablet gets the sidebar shell. */
enum class TouchLayout { Phone, Tablet }

/**
 * A phone has a compact width in portrait or a compact height in landscape (Material window size
 * classes), so rotating a phone never yields [TouchLayout.Tablet], while a 960×540 window is wide.
 * A tablet held upright gets the phone's bottom tabs unless it is expanded-wide (#898).
 */
internal fun touchLayoutFor(width: Dp, height: Dp): TouchLayout = when {
    width < CompactTouchWidth || height < CompactTouchHeight -> TouchLayout.Phone
    height > width && width < ExpandedTouchWidth -> TouchLayout.Phone
    else -> TouchLayout.Tablet
}

/** The touch form factor of the whole window, provided by [AppRoot] above every layer and overlay. */
val LocalTouchLayout = compositionLocalOf { TouchLayout.Phone }

/** True on a touch phone (portrait or landscape): `!isTv && LocalTouchLayout == Phone`. */
internal val LocalCompactTouch = staticCompositionLocalOf { false }

/**
 * Set to true by a layer that wants the touch window to hide the status and navigation bars
 * without rotating (portrait full-screen vertical video). [dev.margbug.mydouyin.tv.MainActivity] owns it.
 */
val LocalFillsScreen = staticCompositionLocalOf<MutableState<Boolean>> { mutableStateOf(false) }

/**
 * True while the window shares the screen: split screen or a floating 小窗. Its shape is then the system's and
 * the user's, so the app holds its base orientation and players never rotate it (#969).
 * [dev.margbug.mydouyin.tv.MainActivity] owns it.
 */
val LocalInMultiWindow = compositionLocalOf { false }
