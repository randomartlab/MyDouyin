package dev.margbug.mydouyin.tv.ui.designsystem

import androidx.activity.compose.BackHandler
import androidx.compose.animation.animateColorAsState
import androidx.compose.animation.core.Animatable
import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.animate
import androidx.compose.animation.core.animateDpAsState
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.Image
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.clickable
import androidx.compose.foundation.combinedClickable
import androidx.compose.foundation.gestures.Orientation
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.gestures.draggable
import androidx.compose.foundation.gestures.rememberDraggableState
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.BoxScope
import androidx.compose.foundation.layout.BoxWithConstraints
import androidx.compose.foundation.layout.heightIn
import androidx.compose.foundation.layout.widthIn
import androidx.compose.foundation.text.BasicText
import androidx.compose.runtime.CompositionLocalProvider
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.SideEffect
import androidx.compose.runtime.Stable
import androidx.compose.runtime.mutableIntStateOf
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.staticCompositionLocalOf
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.input.pointer.positionChangeIgnoreConsumed
import androidx.compose.ui.layout.onGloballyPositioned
import androidx.compose.ui.layout.positionInRoot
import androidx.compose.ui.unit.isSpecified
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.Velocity
import kotlin.math.abs
import kotlinx.coroutines.launch
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.ColumnScope
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.Spacer
import androidx.compose.foundation.layout.fillMaxHeight
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.height
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.offset
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.width
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.foundation.shape.RoundedCornerShape
import androidx.compose.foundation.text.BasicTextField
import androidx.compose.foundation.text.KeyboardActions
import androidx.compose.foundation.text.KeyboardOptions
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.focus.onFocusChanged
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.ColorFilter
import androidx.compose.ui.graphics.Shape
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.takeOrElse
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.layout.onSizeChanged
import androidx.compose.ui.semantics.Role
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.selected
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.semantics.stateDescription
import androidx.compose.ui.text.TextStyle
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.input.ImeAction
import androidx.compose.ui.text.style.TextOverflow
import androidx.compose.ui.unit.Dp
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.tv.material3.MaterialTheme
import androidx.tv.material3.Text
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent

@Composable
fun PhoneIcon(
    icon: ImageVector,
    contentDescription: String? = null,
    modifier: Modifier = Modifier.size(20.dp),
    tint: Color = MyDouyinColors.current.textPrimary,
) {
    Image(
        imageVector = icon,
        contentDescription = contentDescription,
        modifier = modifier,
        colorFilter = ColorFilter.tint(tint),
    )
}

/** Touch-native card surface: hairline border + soft Light elevation shadow, zero TV focus ring. */
@Composable
fun PhoneCard(
    modifier: Modifier = Modifier,
    shape: Shape = RoundedCornerShape(MyDouyinRadius.card),
    containerColor: Color = MyDouyinColors.current.surface,
    borderColor: Color = MyDouyinColors.current.hairline,
    onClick: (() -> Unit)? = null,
    onLongClick: (() -> Unit)? = null,
    content: @Composable BoxScope.() -> Unit,
) {
    val tokens = MyDouyinColors.current
    val elevation = if (!tokens.isDark && containerColor != Color.Transparent) 3.dp else 0.dp
    val clickMod = when {
        onClick != null && onLongClick != null ->
            Modifier.combinedClickable(role = Role.Button, onClick = onClick, onLongClick = onLongClick)
        onClick != null ->
            Modifier.clickable(role = Role.Button, onClick = onClick)
        else -> Modifier
    }
    Box(
        modifier = modifier
            .then(
                if (elevation > 0.dp) {
                    Modifier.shadow(elevation, shape, ambientColor = tokens.cardShadow, spotColor = tokens.cardShadow)
                } else Modifier,
            )
            .clip(shape)
            .background(containerColor)
            .border(1.dp, borderColor, shape)
            .then(clickMod),
        content = content,
    )
}

/** Circular 36dp–44dp icon button with clean hairline chrome. */
@Composable
fun PhoneIconButton(
    icon: ImageVector,
    contentDescription: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    size: Dp = 36.dp,
    iconSize: Dp = 18.dp,
    containerColor: Color = MyDouyinColors.current.surface,
    borderColor: Color = MyDouyinColors.current.hairline,
    tint: Color = MyDouyinColors.current.textPrimary,
) {
    Box(
        modifier = modifier
            .size(size)
            .clip(CircleShape)
            .background(containerColor)
            .then(if (borderColor != Color.Transparent) Modifier.border(1.dp, borderColor, CircleShape) else Modifier)
            .semantics { this.contentDescription = contentDescription }
            .clickable(role = Role.Button, onClick = onClick),
        contentAlignment = Alignment.Center,
    ) {
        PhoneIcon(icon = icon, contentDescription = null, modifier = Modifier.size(iconSize), tint = tint)
    }
}

/**
 * Text in the phone type scale, so phone screens do not inherit the 10-foot TV typography. Like
 * Compose's `Text`, an unspecified [color] keeps the [style]'s own (such as `onVideo`'s white on the
 * player stage) before falling back to the theme's ink.
 */
@Composable
fun PhoneText(
    text: String,
    modifier: Modifier = Modifier,
    style: TextStyle = PhoneTypography.body,
    color: Color = Color.Unspecified,
    maxLines: Int = Int.MAX_VALUE,
    overflow: TextOverflow = TextOverflow.Ellipsis,
    textAlign: TextAlign? = null,
) {
    BasicText(
        text = text,
        modifier = modifier,
        style = style.copy(
            color = color.takeOrElse { style.color.takeOrElse { MyDouyinColors.current.textPrimary } },
            textAlign = textAlign ?: style.textAlign,
        ),
        maxLines = maxLines,
        overflow = overflow,
    )
}

/** Filter chip matching iOS `FilterChipCell`: selected chips are a solid accent fill with contrast-safe ink. */
@Composable
fun PhoneChip(
    label: String,
    selected: Boolean,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    accent: Color = LocalAccent.current,
    onAccent: Color = MyDouyinColors.onAccent,
    leadingIcon: ImageVector? = null,
    trailingIcon: ImageVector? = null,
) {
    val tokens = MyDouyinColors.current
    val bg by animateColorAsState(if (selected) accent else tokens.surface, tween(160), label = "chipBg")
    val border = if (selected) accent else tokens.hairline
    val fg = if (selected) onAccent else tokens.textSecondary
    Row(
        modifier = modifier
            .height(32.dp)
            .clip(CircleShape)
            .background(bg)
            .border(1.dp, border, CircleShape)
            .semantics { this.selected = selected }
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 12.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(5.dp),
    ) {
        if (leadingIcon != null) {
            PhoneIcon(leadingIcon, null, Modifier.size(14.dp), tint = fg)
        }
        PhoneText(
            text = label,
            style = PhoneTypography.label.copy(
                fontSize = 12.5.sp,
                fontWeight = if (selected) FontWeight.SemiBold else FontWeight.Medium,
            ),
            color = fg,
            maxLines = 1,
        )
        if (trailingIcon != null) {
            PhoneIcon(trailingIcon, null, Modifier.size(13.dp), tint = fg)
        }
    }
}

/** Primary filled pill button using contrast-safe onAccentInk (fixes TikTok cyan & dark Bili pink). */
@Composable
fun PhonePrimaryButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    accent: Color = LocalAccent.current,
    onAccent: Color = MyDouyinColors.onAccent,
    leadingIcon: ImageVector? = null,
    height: Dp = 44.dp,
) {
    Row(
        modifier = modifier
            .height(height)
            .clip(CircleShape)
            .background(accent)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 18.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
    ) {
        if (leadingIcon != null) {
            PhoneIcon(leadingIcon, null, Modifier.size(16.dp), tint = onAccent)
        }
        Text(
            text = label,
            style = MaterialTheme.typography.labelLarge.copy(fontSize = 14.sp, fontWeight = FontWeight.SemiBold),
            color = onAccent,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** Secondary outlined pill button for non-primary phone actions. */
@Composable
fun PhoneSecondaryButton(
    label: String,
    onClick: () -> Unit,
    modifier: Modifier = Modifier,
    leadingIcon: ImageVector? = null,
    height: Dp = 38.dp,
    containerColor: Color = MyDouyinColors.current.surfaceElevated,
    contentColor: Color = MyDouyinColors.current.textPrimary,
) {
    val tokens = MyDouyinColors.current
    Row(
        modifier = modifier
            .height(height)
            .clip(CircleShape)
            .background(containerColor)
            .border(1.dp, tokens.hairline, CircleShape)
            .clickable(role = Role.Button, onClick = onClick)
            .padding(horizontal = 14.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(6.dp, Alignment.CenterHorizontally),
    ) {
        if (leadingIcon != null) {
            PhoneIcon(leadingIcon, null, Modifier.size(15.dp), tint = contentColor)
        }
        Text(
            text = label,
            style = MaterialTheme.typography.labelMedium.copy(fontSize = 13.sp, fontWeight = FontWeight.Medium),
            color = contentColor,
            maxLines = 1,
            overflow = TextOverflow.Ellipsis,
        )
    }
}

/** Native-style animated pill Switch (50x30dp) replacing tap-to-cycle plain text toggles. */
@Composable
fun PhoneSwitch(
    checked: Boolean,
    onCheckedChange: (Boolean) -> Unit,
    modifier: Modifier = Modifier,
    accent: Color = LocalAccent.current,
    onAccent: Color = MyDouyinColors.onAccent,
) {
    val tokens = MyDouyinColors.current
    val trackColor by animateColorAsState(
        targetValue = if (checked) accent else tokens.surfaceElevated,
        animationSpec = tween(160),
        label = "switchTrack",
    )
    val borderColor by animateColorAsState(
        targetValue = if (checked) accent else tokens.hairlineStrong,
        animationSpec = tween(160),
        label = "switchBorder",
    )
    val thumbOffset by animateDpAsState(
        targetValue = if (checked) 23.dp else 5.dp,
        animationSpec = tween(160),
        label = "switchThumbOffset",
    )
    val thumbSize by animateDpAsState(
        targetValue = if (checked) 22.dp else 16.dp,
        animationSpec = tween(160),
        label = "switchThumbSize",
    )
    val thumbColor by animateColorAsState(
        targetValue = if (checked) onAccent else tokens.textSecondary,
        animationSpec = tween(160),
        label = "switchThumbColor",
    )
    Box(
        modifier = modifier
            .size(width = 50.dp, height = 30.dp)
            .clip(CircleShape)
            .background(trackColor)
            .border(1.5.dp, borderColor, CircleShape)
            .semantics {
                stateDescription = if (checked) "已开启" else "已关闭"
            }
            .clickable(role = Role.Switch) { onCheckedChange(!checked) },
        contentAlignment = Alignment.CenterStart,
    ) {
        Box(
            modifier = Modifier
                .offset(x = thumbOffset)
                .size(thumbSize)
                .clip(CircleShape)
                .background(thumbColor),
        )
    }
}

/** Horizontal pill segmented control for 2–4 exclusive choices. */
@Composable
fun <T> PhoneSegmentedControl(
    items: List<T>,
    selected: T,
    label: (T) -> String,
    onSelect: (T) -> Unit,
    modifier: Modifier = Modifier,
) {
    val tokens = MyDouyinColors.current
    Row(
        modifier = modifier
            .fillMaxWidth()
            .clip(CircleShape)
            .background(tokens.surfaceElevated)
            .border(1.dp, tokens.hairline, CircleShape)
            .padding(3.dp),
        horizontalArrangement = Arrangement.spacedBy(2.dp),
    ) {
        items.forEach { item ->
            val active = item == selected
            Box(
                modifier = Modifier
                    .weight(1f)
                    .height(32.dp)
                    .clip(CircleShape)
                    .background(if (active) tokens.surface else Color.Transparent)
                    .semantics { this.selected = active }
                    .clickable(role = Role.Tab) { onSelect(item) },
                contentAlignment = Alignment.Center,
            ) {
                Text(
                    text = label(item),
                    style = MaterialTheme.typography.labelMedium.copy(
                        fontSize = 13.sp,
                        fontWeight = if (active) FontWeight.SemiBold else FontWeight.Medium,
                    ),
                    color = if (active) tokens.textPrimary else tokens.textSecondary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
        }
    }
}

/** Smooth touch slider for audio playback, danmaku tuning, and reader chapter controls. */
@Composable
fun PhoneSlider(
    value: Float,
    onValueChange: (Float) -> Unit,
    modifier: Modifier = Modifier,
    accent: Color = LocalAccent.current,
    trackColor: Color = MyDouyinColors.current.hairlineStrong,
) {
    var widthPx by remember { mutableFloatStateOf(1f) }
    val clamped = value.coerceIn(0f, 1f)
    Box(
        modifier = modifier
            .fillMaxWidth()
            .height(28.dp)
            .onSizeChanged { widthPx = it.width.coerceAtLeast(1).toFloat() }
            .pointerInput(onValueChange) {
                detectTapGestures { offset ->
                    onValueChange((offset.x / widthPx).coerceIn(0f, 1f))
                }
            }
            .pointerInput(onValueChange) {
                detectHorizontalDragGestures { change, _ ->
                    change.consume()
                    onValueChange((change.position.x / widthPx).coerceIn(0f, 1f))
                }
            },
        contentAlignment = Alignment.CenterStart,
    ) {
        Box(
            Modifier
                .fillMaxWidth()
                .height(4.dp)
                .clip(CircleShape)
                .background(trackColor),
        ) {
            Box(
                Modifier
                    .fillMaxWidth(clamped)
                    .fillMaxHeight()
                    .clip(CircleShape)
                    .background(accent),
            )
        }
        val thumbDiameter = 16.dp
        Box(
            Modifier
                .fillMaxWidth(clamped)
                .height(thumbDiameter),
            contentAlignment = Alignment.CenterEnd,
        ) {
            Box(
                Modifier
                    .size(thumbDiameter)
                    .clip(CircleShape)
                    .background(accent)
                    .border(2.dp, Color.White, CircleShape),
            )
        }
    }
}

/** 44dp capsule search bar with mode-accent focus ring, inline clear button, and IME search action. */
@Composable
fun PhoneSearchBar(
    value: String,
    onValueChange: (String) -> Unit,
    placeholder: String,
    modifier: Modifier = Modifier,
    accent: Color = LocalAccent.current,
    onSearch: (() -> Unit)? = null,
    trailing: (@Composable () -> Unit)? = null,
) {
    val tokens = MyDouyinColors.current
    var focused by remember { mutableStateOf(false) }
    Row(
        modifier = modifier
            .height(44.dp)
            .clip(CircleShape)
            .background(tokens.surface)
            .border(
                width = if (focused) 1.5.dp else 1.dp,
                color = if (focused) accent else tokens.hairlineStrong,
                shape = CircleShape,
            )
            .padding(start = 14.dp, end = 8.dp),
        verticalAlignment = Alignment.CenterVertically,
        horizontalArrangement = Arrangement.spacedBy(8.dp),
    ) {
        PhoneIcon(
            icon = PhoneIcons.Search,
            contentDescription = null,
            modifier = Modifier.size(18.dp),
            tint = if (focused) accent else tokens.textSecondary,
        )
        Box(Modifier.weight(1f), contentAlignment = Alignment.CenterStart) {
            if (value.isEmpty()) {
                Text(
                    text = placeholder,
                    style = MaterialTheme.typography.bodyMedium.copy(fontSize = 14.sp),
                    color = tokens.textTertiary,
                    maxLines = 1,
                    overflow = TextOverflow.Ellipsis,
                )
            }
            BasicTextField(
                value = value,
                onValueChange = onValueChange,
                singleLine = true,
                textStyle = TextStyle(
                    color = tokens.textPrimary,
                    fontSize = 14.sp,
                    fontWeight = FontWeight.Normal,
                ),
                cursorBrush = SolidColor(accent),
                keyboardOptions = KeyboardOptions(imeAction = ImeAction.Search),
                keyboardActions = KeyboardActions(onSearch = { onSearch?.invoke() }),
                modifier = Modifier
                    .fillMaxWidth()
                    .onFocusChanged { focused = it.isFocused },
            )
        }
        if (value.isNotEmpty()) {
            Box(
                modifier = Modifier
                    .size(28.dp)
                    .clip(CircleShape)
                    .background(tokens.surfaceElevated)
                    .semantics { contentDescription = "清空" }
                    .clickable(role = Role.Button) { onValueChange("") },
                contentAlignment = Alignment.Center,
            ) {
                PhoneIcon(PhoneIcons.Close, null, Modifier.size(14.dp), tint = tokens.textSecondary)
            }
        }
        if (trailing != null) trailing()
    }
}

/** Rounded 16dp grouped container card (matching iOS insetGrouped / M3 grouped lists). */
@Composable
fun PhoneSectionGroup(
    title: String? = null,
    modifier: Modifier = Modifier,
    trailingHeader: (@Composable () -> Unit)? = null,
    content: @Composable ColumnScope.() -> Unit,
) {
    val tokens = MyDouyinColors.current
    Column(modifier = modifier.fillMaxWidth(), verticalArrangement = Arrangement.spacedBy(8.dp)) {
        if (title != null) {
            Row(
                modifier = Modifier.fillMaxWidth().padding(horizontal = 4.dp),
                verticalAlignment = Alignment.CenterVertically,
                horizontalArrangement = Arrangement.SpaceBetween,
            ) {
                Text(
                    text = title,
                    style = MaterialTheme.typography.labelLarge.copy(fontSize = 13.sp, fontWeight = FontWeight.SemiBold),
                    color = tokens.textSecondary,
                )
                trailingHeader?.invoke()
            }
        }
        PhoneCard(
            modifier = Modifier.fillMaxWidth(),
            shape = RoundedCornerShape(MyDouyinRadius.group),
        ) {
            Column(Modifier.fillMaxWidth(), content = content)
        }
    }
}

/** 1dp inset hairline divider inside PhoneSectionGroup. */
@Composable
fun PhoneHairlineDivider(modifier: Modifier = Modifier.padding(start = 16.dp)) {
    Box(
        modifier = modifier
            .fillMaxWidth()
            .height(1.dp)
            .background(MyDouyinColors.current.hairline),
    )
}

/** Receiver of [PhoneBottomSheet] content: [dismiss] slides the sheet out, then runs [then]. */
class PhoneSheetScope internal constructor(
    column: ColumnScope,
    private val onDismissRequest: (then: () -> Unit) -> Unit,
) : ColumnScope by column {
    fun dismiss(then: () -> Unit = {}) = onDismissRequest(then)
}

private val SheetSpring = spring<Float>(dampingRatio = 0.86f, stiffness = 520f)

/** Pull distance (fraction of the sheet's height) or fling speed that dismisses a dragged sheet. */
private const val SHEET_DISMISS_FRACTION = 0.28f

/**
 * A dark player sheet lets the picture show faintly through; 85% of the popover keeps its text at
 * full contrast (#882). A light one stays solid: 85% white over a black stage is #D9D9D9 grey, where
 * the light theme's tertiary ink drops from 4.5:1 to 4.0:1 (#1022).
 */
@Composable
internal fun overVideoSheetColor(): Color {
    val tokens = MyDouyinColors.current
    return if (tokens.isDark) tokens.surfacePopover.copy(alpha = 0.85f) else tokens.surfacePopover
}
private val SheetDismissVelocity = 1100.dp

/**
 * Modal bottom sheet: springs in, follows a downward drag (from the grabber, the header or an
 * inner list scrolled to its top) with the scrim fading in step, and dismisses past
 * [SHEET_DISMISS_FRACTION] of its height or on a fast fling. [detent] fixes the height as a
 * fraction of the window, at most [maxDetentHeight] (iOS custom detents: one fixed height, never
 * expanding to full screen); null wraps the content up to 92%. Back and a scrim tap also dismiss.
 * While open it holds off the swipe back of the page it covers.
 */
@Composable
fun PhoneBottomSheet(
    onDismiss: () -> Unit,
    modifier: Modifier = Modifier,
    detent: Float? = null,
    maxDetentHeight: Dp = Dp.Unspecified,
    maxWidth: Dp = 640.dp,
    containerColor: Color = MyDouyinColors.current.surfacePopover,
    content: @Composable PhoneSheetScope.() -> Unit,
) {
    val tokens = MyDouyinColors.current
    val scope = rememberCoroutineScope()
    val density = LocalDensity.current
    val haptics = rememberPhoneHaptics()
    val dismissVelocityPx = with(density) { SheetDismissVelocity.toPx() }
    var sheetHeight by remember { mutableFloatStateOf(0f) }
    // 0 = resting at its detent, 1 = fully off screen.
    val hidden = remember { Animatable(1f) }
    var dragPx by remember { mutableFloatStateOf(0f) }
    var leaving by remember { mutableStateOf(false) }
    val currentOnDismiss by rememberUpdatedState(onDismiss)

    fun offsetPx(): Float = hidden.value * sheetHeight + dragPx

    fun leave(then: () -> Unit = {}) {
        if (leaving) return
        leaving = true
        scope.launch {
            val start = if (sheetHeight > 0f) (offsetPx() / sheetHeight).coerceIn(0f, 1f) else 1f
            dragPx = 0f
            hidden.snapTo(start)
            hidden.animateTo(1f, tween(220))
            currentOnDismiss()
            then()
        }
    }

    fun settle(velocityY: Float) {
        if (dragPx > sheetHeight * SHEET_DISMISS_FRACTION || velocityY > dismissVelocityPx) {
            haptics.tap()
            leave()
            return
        }
        scope.launch {
            animate(dragPx, 0f, initialVelocity = velocityY, animationSpec = SheetSpring) { v, _ -> dragPx = v }
        }
    }

    LaunchedEffect(Unit) { hidden.animateTo(0f, SheetSpring) }
    BackHandler { leave() }
    val swipeBack = LocalPhoneSwipeBack.current
    DisposableEffect(swipeBack) {
        swipeBack?.let { it.sheets++ }
        onDispose { swipeBack?.let { it.sheets-- } }
    }

    val dragState = rememberDraggableState { delta -> dragPx = (dragPx + delta).coerceAtLeast(0f) }
    // A finger on the sheet: only its scrolls drag the sheet. A remote's focus scrolling an option into
    // view reports as user input too, and pulled the sheet down frame after frame without end (#1029).
    val touching = remember { booleanArrayOf(false) }
    val nested = remember {
        object : NestedScrollConnection {
            override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
                if (available.y >= 0f || dragPx <= 0f) return Offset.Zero
                val used = maxOf(available.y, -dragPx)
                dragPx += used
                return Offset(0f, used)
            }

            override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
                if (available.y <= 0f || source != NestedScrollSource.UserInput || !touching[0]) return Offset.Zero
                dragPx += available.y
                return Offset(0f, available.y)
            }

            override suspend fun onPreFling(available: Velocity): Velocity {
                if (dragPx <= 0f) return Velocity.Zero
                settle(available.y)
                return available
            }
        }
    }

    BoxWithConstraints(Modifier.fillMaxSize()) {
        val visible = if (sheetHeight > 0f) 1f - (offsetPx() / sheetHeight).coerceIn(0f, 1f) else 0f
        Box(
            Modifier
                .matchParentSize()
                .graphicsLayer { alpha = visible }
                .background(tokens.scrim)
                .pointerInput(Unit) { detectTapGestures { leave() } },
        )
        val sheetShape = RoundedCornerShape(topStart = MyDouyinRadius.sheet, topEnd = MyDouyinRadius.sheet)
        val heightMod = if (detent != null) Modifier.height(sheetDetentHeight(maxHeight, detent, maxDetentHeight)) else Modifier.heightIn(max = maxHeight * 0.92f)
        Column(
            modifier = Modifier
                .align(Alignment.BottomCenter)
                .widthIn(max = maxWidth)
                .fillMaxWidth()
                .then(heightMod)
                .onSizeChanged { sheetHeight = it.height.toFloat() }
                .graphicsLayer { translationY = if (sheetHeight > 0f) offsetPx() else size.height.toFloat() }
                .background(containerColor, sheetShape)
                .border(1.dp, tokens.hairlineStrong, sheetShape)
                .pointerInput(Unit) { detectTapGestures {} }
                .pointerInput(Unit) {
                    awaitPointerEventScope {
                        while (true) touching[0] = awaitPointerEvent(PointerEventPass.Initial).changes.any { it.pressed }
                    }
                }
                .draggable(
                    state = dragState,
                    orientation = Orientation.Vertical,
                    onDragStopped = { velocity -> settle(velocity) },
                )
                .nestedScroll(nested)
                .navigationBarsPadding()
                .then(modifier),
        ) {
            Box(
                modifier = Modifier
                    .padding(top = 10.dp, bottom = 6.dp)
                    .size(width = 36.dp, height = 4.dp)
                    .clip(CircleShape)
                    .background(tokens.textTertiary)
                    .align(Alignment.CenterHorizontally),
            )
            PhoneSheetScope(this) { then -> leave(then) }.content()
        }
    }
}

private val RefreshTrigger = 72.dp
private val RefreshRest = 52.dp

/**
 * Pull-to-refresh for phone lists built on nested scroll: pulling past the top of the inner
 * list drags a spinner down; releasing beyond [RefreshTrigger] calls [onRefresh]. The spinner
 * stays parked while [refreshing] is true.
 */
@Composable
fun PhonePullToRefreshBox(
    refreshing: Boolean,
    onRefresh: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    accent: Color = LocalAccent.current,
    content: @Composable BoxScope.() -> Unit,
) {
    val density = LocalDensity.current
    val triggerPx = with(density) { RefreshTrigger.toPx() }
    val restPx = with(density) { RefreshRest.toPx() }
    val scope = rememberCoroutineScope()
    val haptics = rememberPhoneHaptics()
    var pullPx by remember { mutableFloatStateOf(0f) }
    val currentOnRefresh by rememberUpdatedState(onRefresh)
    val currentRefreshing by rememberUpdatedState(refreshing)
    var armed by remember { mutableStateOf(false) }

    LaunchedEffect(refreshing) {
        animate(pullPx, if (refreshing) restPx else 0f, animationSpec = SheetSpring) { v, _ -> pullPx = v }
    }

    val nested = remember(enabled) {
        object : NestedScrollConnection {
            override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
                if (!enabled || available.y >= 0f || pullPx <= 0f || currentRefreshing) return Offset.Zero
                val used = maxOf(available.y, -pullPx)
                pullPx += used
                return Offset(0f, used)
            }

            override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
                if (!enabled || available.y <= 0f || source != NestedScrollSource.UserInput || currentRefreshing) return Offset.Zero
                pullPx = (pullPx + available.y * 0.5f).coerceAtMost(triggerPx * 1.6f)
                if (!armed && pullPx >= triggerPx) {
                    armed = true
                    haptics.tick()
                } else if (armed && pullPx < triggerPx) {
                    armed = false
                }
                return Offset(0f, available.y)
            }

            override suspend fun onPreFling(available: Velocity): Velocity {
                if (pullPx <= 0f || currentRefreshing) return Velocity.Zero
                val fire = pullPx >= triggerPx
                armed = false
                if (fire) currentOnRefresh()
                scope.launch {
                    animate(pullPx, if (fire) restPx else 0f, animationSpec = SheetSpring) { v, _ -> pullPx = v }
                }
                return available
            }
        }
    }

    Box(modifier.nestedScroll(nested)) {
        content()
        if (pullPx > 0.5f) {
            val progress = (pullPx / triggerPx).coerceIn(0f, 1f)
            val spin = rememberInfiniteTransition(label = "refreshSpin")
            val angle by spin.animateFloat(0f, 360f, infiniteRepeatable(tween(900, easing = LinearEasing)), label = "refreshAngle")
            val tokens = MyDouyinColors.current
            Box(
                Modifier
                    .align(Alignment.TopCenter)
                    .graphicsLayer {
                        translationY = pullPx - size.height
                        alpha = progress
                    }
                    .size(36.dp)
                    .shadow(4.dp, CircleShape)
                    .background(tokens.surfacePopover, CircleShape)
                    .semantics {
                        contentDescription = when {
                            refreshing -> "正在刷新"
                            armed -> "松开刷新"
                            else -> "下拉刷新"
                        }
                    },
                contentAlignment = Alignment.Center,
            ) {
                Canvas(Modifier.size(20.dp).graphicsLayer { rotationZ = if (refreshing) angle else progress * 270f }) {
                    drawArc(
                        color = accent,
                        startAngle = -90f,
                        sweepAngle = if (refreshing) 280f else 300f * progress,
                        useCenter = false,
                        style = Stroke(width = 2.4.dp.toPx(), cap = StrokeCap.Round),
                    )
                }
            }
        }
    }
}

/** A sheet's fixed height: [detent] of the window, at most [cap] when one is given (iOS `min(78%, 620pt)`). */
internal fun sheetDetentHeight(window: Dp, detent: Float, cap: Dp): Dp {
    val height = window * detent
    return if (cap.isSpecified) minOf(height, cap) else height
}

/** iOS `attachPan(edgeWidth:)` default: a swipe back starts within this of the left edge. */
val SwipeBackEdgeDefault = 32.dp

/**
 * iOS `InteractiveSwipeBack.handlePan`: finish past 30% of the width unless flung back faster
 * than 300pt/s, or on a rightward fling over 650pt/s, whatever the distance.
 */
internal fun swipeBackCommits(progress: Float, velocityDpPerSec: Float): Boolean =
    (progress > 0.30f && velocityDpPerSec >= -300f) || velocityDpPerSec > 650f

/** A drag turns into a swipe back once it passes the slop rightward and mostly sideways (iOS: x > 1.15·|y|). */
internal fun swipeBackClaims(dx: Float, dy: Float, slop: Float): Boolean = dx > slop && dx > abs(dy) * 1.15f

/**
 * What a page inside [PhoneSwipeBackContainer] says about its own swipe back (iOS
 * `attachPan(allowFullWidth:shouldBegin:)`), set with [PhoneSwipeBackRulesEffect]. Positions are
 * in root coordinates. An open [PhoneBottomSheet] counts itself in [sheets] and holds the swipe off.
 */
@Stable
class PhoneSwipeBackRules {
    var blocked by mutableStateOf(false)
    var shouldBegin: (Offset) -> Boolean = { true }
    var allowFullWidth: (Offset) -> Boolean = { false }
    internal var sheets by mutableIntStateOf(0)
    val active: Boolean get() = !blocked && sheets == 0
}

/** The swipe back of the page being composed; null outside a [PhoneSwipeBackContainer]. */
val LocalPhoneSwipeBack = staticCompositionLocalOf<PhoneSwipeBackRules?> { null }

/** Sets the enclosing page's swipe-back rules while this is composed; a no-op outside a container. */
@Composable
fun PhoneSwipeBackRulesEffect(
    blocked: Boolean,
    shouldBegin: (Offset) -> Boolean = { true },
    allowFullWidth: (Offset) -> Boolean = { false },
) {
    val rules = LocalPhoneSwipeBack.current ?: return
    val begin by rememberUpdatedState(shouldBegin)
    val full by rememberUpdatedState(allowFullWidth)
    SideEffect { rules.blocked = blocked }
    DisposableEffect(rules) {
        rules.shouldBegin = { begin(it) }
        rules.allowFullWidth = { full(it) }
        onDispose {
            rules.blocked = false
            rules.shouldBegin = { true }
            rules.allowFullWidth = { false }
        }
    }
}

/**
 * Interactive swipe back matching iOS `InteractiveSwipeBack.swift`: the page follows the finger,
 * [underlay] slides in from −24% of the width under a fading dim, and the gesture commits
 * ([onBack]) by [swipeBackCommits], else springs back.
 *
 * A swipe starts within [edgeWidth] of the left edge, ahead of the page's own gestures. Where the
 * host's [allowFullWidth] or the page's [PhoneSwipeBackRules.allowFullWidth] allow it, it may start
 * anywhere, but after the page's gestures: a control that takes the drag keeps it, and a scroller
 * that runs out of room to the left hands its leftover over (nested scroll), as iOS leaves
 * horizontally scrollable views alone. [shouldBegin] and the page's rules can refuse a start.
 */
@Composable
fun PhoneSwipeBackContainer(
    onBack: () -> Unit,
    modifier: Modifier = Modifier,
    enabled: Boolean = true,
    edgeWidth: Dp = SwipeBackEdgeDefault,
    allowFullWidth: (Offset) -> Boolean = { false },
    shouldBegin: (Offset) -> Boolean = { true },
    underlay: (@Composable () -> Unit)? = null,
    content: @Composable () -> Unit,
) {
    val scope = rememberCoroutineScope()
    val haptics = rememberPhoneHaptics()
    val density = LocalDensity.current
    val rules = remember { PhoneSwipeBackRules() }
    var offsetPx by remember { mutableFloatStateOf(0f) }
    var widthPx by remember { mutableFloatStateOf(1f) }
    var settling by remember { mutableStateOf(false) }
    var origin by remember { mutableStateOf(Offset.Zero) }
    // Set at each down: whether a scroller's leftover rightward drag may move the page.
    var nestedArmed by remember { mutableStateOf(false) }
    val currentOnBack by rememberUpdatedState(onBack)
    val currentFull by rememberUpdatedState(allowFullWidth)
    val currentBegin by rememberUpdatedState(shouldBegin)

    fun settle(velocityPx: Float) {
        if (settling) return
        settling = true
        val commit = swipeBackCommits(offsetPx / widthPx, velocityPx / density.density)
        scope.launch {
            animate(offsetPx, if (commit) widthPx else 0f, initialVelocity = velocityPx, animationSpec = SheetSpring) { v, _ -> offsetPx = v }
            if (commit) {
                haptics.tap()
                currentOnBack()
            }
            offsetPx = 0f
            settling = false
        }
    }

    val nested = remember {
        object : NestedScrollConnection {
            override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
                if (offsetPx <= 0f || settling) return Offset.Zero
                val dx = maxOf(available.x, -offsetPx)
                offsetPx += dx
                // The page holds still while it is being swiped away.
                return Offset(dx, available.y)
            }

            override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
                if (!nestedArmed || settling || source != NestedScrollSource.UserInput) return Offset.Zero
                if (offsetPx <= 0f && !swipeBackClaims(available.x, available.y, 0f)) return Offset.Zero
                offsetPx = (offsetPx + available.x).coerceIn(0f, widthPx)
                return Offset(available.x, 0f)
            }

            override suspend fun onPreFling(available: Velocity): Velocity {
                if (offsetPx <= 0f || settling) return Velocity.Zero
                settle(available.x)
                return available
            }
        }
    }

    BoxWithConstraints(modifier.fillMaxSize().onGloballyPositioned { origin = it.positionInRoot() }) {
        widthPx = constraints.maxWidth.toFloat().coerceAtLeast(1f)
        val progress = (offsetPx / widthPx).coerceIn(0f, 1f)

        if (underlay != null && offsetPx > 0f) {
            Box(Modifier.fillMaxSize().graphicsLayer { translationX = -0.24f * widthPx * (1f - progress) }) { underlay() }
            Box(Modifier.fillMaxSize().graphicsLayer { alpha = 1f - progress }.background(Color(0x38000000)))
        }
        Box(
            Modifier
                .fillMaxSize()
                .graphicsLayer {
                    translationX = offsetPx
                    shadowElevation = if (offsetPx > 0f) 16.dp.toPx() else 0f
                }
                .pointerInput(enabled, edgeWidth) {
                    if (!enabled) return@pointerInput
                    awaitEachGesture {
                        val down = awaitFirstDown(requireUnconsumed = false, pass = PointerEventPass.Initial)
                        nestedArmed = false
                        if (settling || offsetPx > 0f) return@awaitEachGesture
                        val start = origin + down.position
                        if (!rules.active || !currentBegin(start) || !rules.shouldBegin(start)) return@awaitEachGesture
                        val edge = down.position.x <= edgeWidth.toPx()
                        val full = !edge && (currentFull(start) || rules.allowFullWidth(start))
                        if (!edge && !full) return@awaitEachGesture
                        nestedArmed = full
                        // From the edge the swipe goes first; elsewhere the page's own gestures do.
                        val pass = if (edge) PointerEventPass.Initial else PointerEventPass.Final
                        val slop = viewConfiguration.touchSlop
                        val tracker = VelocityTracker()
                        tracker.addPosition(down.uptimeMillis, down.position)
                        var dragging = false
                        var yielded = false
                        var total = Offset.Zero
                        while (true) {
                            val event = awaitPointerEvent(pass)
                            val change = event.changes.firstOrNull { it.id == down.id } ?: break
                            tracker.addPosition(change.uptimeMillis, change.position)
                            if (!change.pressed) break
                            if (yielded) continue
                            val delta = change.positionChangeIgnoreConsumed()
                            total += delta
                            if (!dragging) {
                                when {
                                    !edge && change.isConsumed -> yielded = true
                                    swipeBackClaims(total.x, total.y, slop) -> dragging = true
                                    abs(total.x) > slop || abs(total.y) > slop -> if (edge) return@awaitEachGesture else yielded = true
                                }
                                if (!dragging) continue
                            }
                            offsetPx = (offsetPx + delta.x).coerceIn(0f, widthPx)
                            change.consume()
                        }
                        // A scroller's leftover may have moved the page without a fling to settle it.
                        if (dragging || offsetPx > 0f) settle(tracker.calculateVelocity().x)
                    }
                }
                .nestedScroll(nested),
        ) {
            CompositionLocalProvider(LocalPhoneSwipeBack provides rules) { content() }
        }
    }
}
