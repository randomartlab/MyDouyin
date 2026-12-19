package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.animation.core.LinearEasing
import androidx.compose.animation.core.Spring
import androidx.compose.animation.core.animate
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.animation.core.animateFloat
import androidx.compose.foundation.background
import androidx.compose.foundation.border
import androidx.compose.foundation.gestures.detectHorizontalDragGestures
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.shape.CircleShape
import androidx.compose.runtime.Composable
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.runtime.snapshotFlow
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.draw.clip
import androidx.compose.ui.draw.shadow
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.nestedscroll.NestedScrollConnection
import androidx.compose.ui.input.nestedscroll.NestedScrollSource
import androidx.compose.ui.input.nestedscroll.nestedScroll
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalDensity
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.unit.Velocity
import androidx.compose.ui.unit.dp
import dev.margbug.mydouyin.tv.ui.designsystem.MyDouyinColors
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import kotlinx.coroutines.delay
import kotlinx.coroutines.flow.first
import kotlinx.coroutines.launch

private val PullTrigger = 72.dp
private val PullHold = 56.dp
private val PullMax = 128.dp
private val SwipeTrigger = 72.dp
private val IndicatorSize = 36.dp
private const val PullResistance = 0.5f
private const val SwipeFollow = 0.3f
private const val MinSpinMs = 450L

/** What the pull indicator tells the user; its label is the indicator's content description. */
internal enum class PullPhase(val label: String) {
    IDLE(""),
    PULLING("下拉刷新"),
    ARMED("松开刷新"),
    REFRESHING("正在刷新"),
}

internal fun pullPhase(pullPx: Float, triggerPx: Float, spinning: Boolean): PullPhase = when {
    spinning -> PullPhase.REFRESHING
    pullPx >= triggerPx -> PullPhase.ARMED
    pullPx > 0f -> PullPhase.PULLING
    else -> PullPhase.IDLE
}

/**
 * The phone browse list's touch gestures: pull down at the top to [onRefresh], with an indicator that follows the
 * finger, spins while [refreshing] (at least [MinSpinMs], so an instant reload still reads), then settles; and a
 * horizontal swipe to [onSwipeTab] (+1 next tab, -1 previous). Rows that scroll sideways consume their own drags
 * first, and a vertical scroll that passed its slop consumes the gesture, so neither fires this swipe.
 */
@Composable
internal fun PhoneFeedGestures(
    enabled: Boolean,
    refreshing: Boolean,
    onRefresh: () -> Unit,
    onSwipeTab: (Int) -> Unit,
    modifier: Modifier = Modifier,
    content: @Composable () -> Unit,
) {
    val density = LocalDensity.current
    val triggerPx = with(density) { PullTrigger.toPx() }
    val holdPx = with(density) { PullHold.toPx() }
    val maxPx = with(density) { PullMax.toPx() }
    val scope = rememberCoroutineScope()
    var pull by remember { mutableFloatStateOf(0f) }
    var swipe by remember { mutableFloatStateOf(0f) }
    var spinning by remember { mutableStateOf(false) }
    val refreshingNow by rememberUpdatedState(refreshing)
    val refreshNow by rememberUpdatedState(onRefresh)
    val swipeTabNow by rememberUpdatedState(onSwipeTab)
    val enabledNow by rememberUpdatedState(enabled)

    LaunchedEffect(enabled) {
        if (!enabled) {
            pull = 0f
            swipe = 0f
        }
    }
    // A refresh started elsewhere (the header's 刷新 button) shows the same spinner.
    LaunchedEffect(refreshing) {
        if (refreshing && !spinning) {
            spinning = true
            animate(pull, holdPx, animationSpec = spring(dampingRatio = Spring.DampingRatioMediumBouncy)) { v, _ -> pull = v }
        }
    }
    LaunchedEffect(spinning) {
        if (!spinning) return@LaunchedEffect
        delay(MinSpinMs)
        snapshotFlow { refreshingNow }.first { !it }
        animate(pull, 0f, animationSpec = tween(220)) { v, _ -> pull = v }
        spinning = false
    }

    val connection = remember(triggerPx, holdPx, maxPx) {
        object : NestedScrollConnection {
            // Scrolling back up first takes back the pull, then the list scrolls.
            override fun onPreScroll(available: Offset, source: NestedScrollSource): Offset {
                if (available.y >= 0f || pull <= 0f || spinning) return Offset.Zero
                val next = (pull + available.y).coerceAtLeast(0f)
                val used = next - pull
                pull = next
                return Offset(0f, used)
            }

            // Only what the list could not scroll (it is at the top) becomes pull, and only from a finger.
            override fun onPostScroll(consumed: Offset, available: Offset, source: NestedScrollSource): Offset {
                if (!enabledNow || source != NestedScrollSource.UserInput || available.y <= 0f || spinning) return Offset.Zero
                pull = (pull + available.y * PullResistance).coerceAtMost(maxPx)
                return Offset(0f, available.y)
            }

            override suspend fun onPreFling(available: Velocity): Velocity {
                if (pull <= 0f || spinning) return Velocity.Zero
                if (pull >= triggerPx) {
                    spinning = true
                    refreshNow()
                    animate(pull, holdPx, animationSpec = spring(dampingRatio = Spring.DampingRatioMediumBouncy)) { v, _ -> pull = v }
                } else {
                    animate(pull, 0f, animationSpec = tween(180)) { v, _ -> pull = v }
                }
                return available
            }
        }
    }

    Box(
        modifier
            .fillMaxSize()
            .pointerInput(enabled) {
                if (!enabled) return@pointerInput
                val trigger = SwipeTrigger.toPx()
                var dx = 0f
                fun settle() {
                    scope.launch { animate(swipe, 0f, animationSpec = spring()) { v, _ -> swipe = v } }
                }
                detectHorizontalDragGestures(
                    onDragStart = { dx = 0f },
                    onDragEnd = {
                        when {
                            dx <= -trigger -> swipeTabNow(1)
                            dx >= trigger -> swipeTabNow(-1)
                        }
                        settle()
                    },
                    onDragCancel = ::settle,
                    onHorizontalDrag = { change, amount ->
                        change.consume()
                        dx += amount
                        swipe = dx * SwipeFollow
                    },
                )
            }
            .nestedScroll(connection),
    ) {
        Box(
            Modifier
                .fillMaxSize()
                .graphicsLayer {
                    translationY = pull
                    translationX = swipe
                },
        ) { content() }
        PullIndicator(pull, triggerPx, spinning, Modifier.align(Alignment.TopCenter))
    }
}

@Composable
private fun PullIndicator(pullPx: Float, triggerPx: Float, spinning: Boolean, modifier: Modifier) {
    val phase = pullPhase(pullPx, triggerPx, spinning)
    if (phase == PullPhase.IDLE) return
    val tokens = MyDouyinColors.current
    val accent = LocalAccent.current
    val sizePx = with(LocalDensity.current) { IndicatorSize.toPx() }
    val progress = (pullPx / triggerPx).coerceIn(0f, 1f)
    val spin by rememberInfiniteTransition(label = "pullSpin").animateFloat(
        initialValue = 0f,
        targetValue = 360f,
        animationSpec = infiniteRepeatable(tween(800, easing = LinearEasing)),
        label = "pullSpinAngle",
    )
    Box(
        modifier
            .padding(top = 4.dp)
            .size(IndicatorSize)
            .graphicsLayer {
                translationY = (pullPx - sizePx) / 2f
                alpha = if (spinning) 1f else progress
                scaleX = 0.6f + 0.4f * progress
                scaleY = 0.6f + 0.4f * progress
            }
            .shadow(6.dp, CircleShape)
            .clip(CircleShape)
            .background(tokens.surfaceElevated)
            .border(1.dp, tokens.hairline, CircleShape)
            .semantics { contentDescription = phase.label },
        contentAlignment = Alignment.Center,
    ) {
        PhoneIcon(
            icon = PhoneIcons.Refresh,
            contentDescription = null,
            modifier = Modifier
                .size(18.dp)
                .graphicsLayer { rotationZ = if (spinning) spin else progress * 270f },
            tint = if (phase == PullPhase.PULLING) tokens.textSecondary else accent,
        )
    }
}
