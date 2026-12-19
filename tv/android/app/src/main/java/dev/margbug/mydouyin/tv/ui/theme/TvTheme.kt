package dev.margbug.mydouyin.tv.ui.theme

import androidx.compose.runtime.Composable
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.Immutable
import androidx.compose.runtime.ReadOnlyComposable
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Typography
import androidx.tv.material3.darkColorScheme
import androidx.tv.material3.lightColorScheme
import dev.margbug.mydouyin.tv.core.Mode
import dev.margbug.mydouyin.tv.core.ModeInfo
import dev.margbug.mydouyin.tv.ui.designsystem.BlackHoleDarkTokens
import dev.margbug.mydouyin.tv.ui.designsystem.LocalMyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.LocalOnAccent
import dev.margbug.mydouyin.tv.ui.designsystem.PorcelainLightTokens
import dev.margbug.mydouyin.tv.ui.designsystem.modeAccentFor
import dev.margbug.mydouyin.tv.ui.designsystem.onModeAccentInkFor

/** User-selectable app appearance mode (#561); dark stays default for TV dark-room viewing. */
enum class AppThemeMode(val id: String, val label: String) {
    DARK("dark", "深色"),
    LIGHT("light", "浅色"),
    SYSTEM("system", "跟随系统");

    fun isDark(systemDark: Boolean): Boolean = when (this) {
        DARK -> true
        LIGHT -> false
        SYSTEM -> systemDark
    }

    companion object {
        val DEFAULT = DARK

        fun fromId(id: String?): AppThemeMode =
            entries.firstOrNull { it.id.equals(id, ignoreCase = true) } ?: DEFAULT

        fun next(current: AppThemeMode): AppThemeMode =
            entries[(entries.indexOf(current) + 1) % entries.size]
    }
}

/** 10-foot layout constants: a 960x540dp canvas (1920x1080) with a 5% overscan safe area. */
object TvDims {
    val overscanH = 48.dp
    val overscanV = 27.dp
    val railCollapsed = 64.dp
    val railExpanded = 210.dp
    val focusBorder = 3.dp
    const val FOCUS_SCALE = 1.06f
    const val FOCUS_ANIM_MS = 160
    const val MARQUEE_DELAY_MS = 600
    const val HERO_DEBOUNCE_MS = 400L
    val gap = 16.dp
}

@Immutable
data class TvPalette(
    val isDark: Boolean,
    val ground: Color,
    val surface: Color,
    val surfaceHigh: Color,
    val text: Color,
    val textDim: Color,
    val textFaint: Color,
    val danger: Color,
    val ok: Color,
    val border: Color,
    /**
     * The focused item, told apart from across the room (#311, #561): a high-contrast ring, as a mode's
     * accent can lose contrast on resting surfaces, and a fill distinct from every resting surface.
     * Selected (a tab, the current episode) keeps the accent tint and never gets the ring.
     */
    val focusRing: Color,
    val focusFill: Color,
    val focusText: Color,
    val focusPillFill: Color,
    val focusPillText: Color,
    val focusInnerScrim: Color,
    val scrim: Color,
    val keycapBg: Color,
    val railGradientExpanded: List<Color>,
    val railGradientCollapsed: List<Color>,
    val readerPaper: Color,
    val readerInk: Color,
    val readerInkDim: Color,
    val readerNotice: Color,
)

val DarkTvPalette = TvPalette(
    isDark = true,
    ground = BlackHoleDarkTokens.canvas,
    surface = BlackHoleDarkTokens.surface,
    surfaceHigh = BlackHoleDarkTokens.surfaceElevated,
    text = BlackHoleDarkTokens.textPrimary,
    textDim = BlackHoleDarkTokens.textSecondary,
    textFaint = BlackHoleDarkTokens.textTertiary,
    danger = BlackHoleDarkTokens.danger,
    ok = BlackHoleDarkTokens.positive,
    border = BlackHoleDarkTokens.hairline,
    focusRing = Color.White,
    focusFill = Color(0xFF555566),
    focusText = Color.White,
    focusPillFill = Color(0xFFF5F5F7),
    focusPillText = Color(0xFF0B0B0E),
    focusInnerScrim = Color(0xCC000000),
    scrim = Color(0xEB000000),
    keycapBg = Color(0x33FFFFFF),
    railGradientExpanded = listOf(Color(0xF7000000), Color(0xF0000000), Color(0xCC000000)),
    railGradientCollapsed = listOf(Color(0xCC000000), Color.Transparent),
    readerPaper = Color(0xFF12110E),
    readerInk = Color(0xFFD9D3C3),
    readerInkDim = Color(0xFF8A8577),
    readerNotice = Color(0xFFE0A050),
)

val LightTvPalette = TvPalette(
    isDark = false,
    ground = PorcelainLightTokens.canvas,
    surface = PorcelainLightTokens.surface,
    surfaceHigh = PorcelainLightTokens.surfaceElevated,
    text = PorcelainLightTokens.textPrimary,
    textDim = PorcelainLightTokens.textSecondary,
    textFaint = PorcelainLightTokens.textTertiary,
    danger = PorcelainLightTokens.danger,
    ok = PorcelainLightTokens.positive,
    border = PorcelainLightTokens.hairlineStrong,
    focusRing = Color(0xFF11141E),
    focusFill = Color(0xFF9BA5B6),
    focusText = Color(0xFF11141E),
    focusPillFill = Color(0xFF11141E),
    focusPillText = Color(0xFFF5F7FB),
    focusInnerScrim = Color(0xCCFFFFFF),
    scrim = PorcelainLightTokens.scrim,
    keycapBg = Color(0x1A11141E),
    railGradientExpanded = listOf(Color(0xFCFFFFFF), Color(0xF5F5F7FB), Color(0xE0F5F7FB)),
    railGradientCollapsed = listOf(Color(0xE6F5F7FB), Color.Transparent),
    readerPaper = Color(0xFFF7F4EC),
    readerInk = Color(0xFF22201B),
    readerInkDim = Color(0xFF6B6559),
    readerNotice = Color(0xFFB45309),
)

val LocalTvPalette = staticCompositionLocalOf { DarkTvPalette }

object TvColors {
    val current: TvPalette @Composable @ReadOnlyComposable get() = LocalTvPalette.current
    val isDark: Boolean @Composable @ReadOnlyComposable get() = LocalTvPalette.current.isDark
    val ground: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.ground
    val surface: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.surface
    val surfaceHigh: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.surfaceHigh
    val text: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.text
    val textDim: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.textDim
    val textFaint: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.textFaint
    val danger: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.danger
    val ok: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.ok
    val border: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.border
    val focusRing: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.focusRing
    val focusFill: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.focusFill
    val focusText: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.focusText
    val focusPillFill: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.focusPillFill
    val focusPillText: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.focusPillText
    val focusInnerScrim: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.focusInnerScrim
    val scrim: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.scrim
    val keycapBg: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.keycapBg
    val railGradientExpanded: List<Color> @Composable @ReadOnlyComposable get() = LocalTvPalette.current.railGradientExpanded
    val railGradientCollapsed: List<Color> @Composable @ReadOnlyComposable get() = LocalTvPalette.current.railGradientCollapsed
    val readerPaper: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.readerPaper
    val readerInk: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.readerInk
    val readerInkDim: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.readerInkDim
    val readerNotice: Color @Composable @ReadOnlyComposable get() = LocalTvPalette.current.readerNotice
}

val LocalAccent = staticCompositionLocalOf { Color(Mode.TVBOX.fallbackAccent) }

fun accentOf(mode: Mode, info: ModeInfo?): Color =
    accentOf(mode, info, darkTheme = true)

fun accentOf(mode: Mode, info: ModeInfo?, darkTheme: Boolean): Color =
    modeAccentFor(mode, info, darkTheme)

fun onAccentInkOf(mode: Mode, darkTheme: Boolean): Color =
    onModeAccentInkFor(mode, darkTheme)

fun parseHex(hex: String): Color? {
    val h = hex.trim().removePrefix("#")
    val v = h.toLongOrNull(16) ?: return null
    return when (h.length) {
        6 -> Color(0xFF000000 or v)
        8 -> Color(v)
        else -> null
    }
}

/** Large-screen type scale: titles 24–28sp, sections 18–20sp, cards 15–16sp, meta never under 12sp. */
private val TvType = Typography(
    displaySmall = TextStyle(fontSize = 34.sp, fontWeight = FontWeight.Bold),
    headlineMedium = TextStyle(fontSize = 28.sp, fontWeight = FontWeight.Bold),
    headlineSmall = TextStyle(fontSize = 24.sp, fontWeight = FontWeight.SemiBold),
    titleLarge = TextStyle(fontSize = 20.sp, fontWeight = FontWeight.SemiBold),
    titleMedium = TextStyle(fontSize = 18.sp, fontWeight = FontWeight.SemiBold),
    titleSmall = TextStyle(fontSize = 16.sp, fontWeight = FontWeight.Medium),
    bodyLarge = TextStyle(fontSize = 16.sp),
    bodyMedium = TextStyle(fontSize = 15.sp),
    bodySmall = TextStyle(fontSize = 13.sp),
    labelLarge = TextStyle(fontSize = 15.sp, fontWeight = FontWeight.Medium),
    labelMedium = TextStyle(fontSize = 13.sp, fontWeight = FontWeight.Medium),
    labelSmall = TextStyle(fontSize = 12.sp),
)

@Composable
fun MyDouyinTvTheme(
    accent: Color,
    darkTheme: Boolean = true,
    onAccent: Color = Color.White,
    content: @Composable () -> Unit,
) {
    val palette = if (darkTheme) DarkTvPalette else LightTvPalette
    val tokens = if (darkTheme) BlackHoleDarkTokens else PorcelainLightTokens
    val colorScheme = if (darkTheme) {
        darkColorScheme(
            primary = accent,
            onPrimary = onAccent,
            background = palette.ground,
            onBackground = palette.text,
            surface = palette.surface,
            onSurface = palette.text,
            surfaceVariant = palette.surfaceHigh,
            onSurfaceVariant = palette.textDim,
            border = Color(0x33FFFFFF),
        )
    } else {
        lightColorScheme(
            primary = accent,
            onPrimary = onAccent,
            background = palette.ground,
            onBackground = palette.text,
            surface = palette.surface,
            onSurface = palette.text,
            surfaceVariant = palette.surfaceHigh,
            onSurfaceVariant = palette.textDim,
            border = palette.border,
        )
    }
    MaterialTheme(
        colorScheme = colorScheme,
        typography = TvType,
    ) {
        CompositionLocalProvider(
            LocalAccent provides accent,
            LocalOnAccent provides onAccent,
            LocalMyDouyinColors provides tokens,
            LocalTvPalette provides palette,
            content = content,
        )
    }
}
