package dev.margbug.mydouyin.tv.ui.phone

import androidx.compose.animation.core.animate
import androidx.compose.animation.core.spring
import androidx.compose.animation.core.tween
import androidx.compose.foundation.gestures.awaitEachGesture
import androidx.compose.foundation.gestures.awaitFirstDown
import androidx.compose.runtime.Composable
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableFloatStateOf
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.input.pointer.PointerEventPass
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.input.pointer.positionChange
import androidx.compose.ui.input.pointer.util.VelocityTracker
import androidx.compose.ui.unit.dp
import kotlin.math.abs
import kotlinx.coroutines.launch

/**
 * The sideways swipes over a short video's comments sheet (#983): rightward closes the comments,
 * leftward closes them and opens the author's page through [onOpenAuthor]; null leaves leftward alone.
 */
internal class CommentSwipe(val onOpenAuthor: (() -> Unit)?)

/** A drag is a sideways swipe once it passes the slop and runs at least 1.5× as far across as down. */
internal fun commentSwipeClaims(dx: Float, dy: Float, slop: Float): Boolean = abs(dx) > slop && abs(dx) > abs(dy) * 1.5f

/** A claimed swipe finishes past a quarter of the width, or on a fling its own way, unless flung back. */
internal fun commentSwipeCommits(offset: Float, width: Float, velocity: Float, flingVelocity: Float): Boolean {
    if (offset == 0f) return false
    val back = velocity * offset < 0 && abs(velocity) > flingVelocity / 2
    return !back && (abs(offset) > width * 0.25f || (velocity * offset > 0 && abs(velocity) > flingVelocity))
}

/**
 * The content follows a claimed swipe and fades, then finishes with [onCommit] (true toward the
 * author) or springs back. The swipe is decided after the content: the list's vertical scroll, a
 * horizontal row, a text field or a gallery that takes the drag keeps it.
 */
@Composable
internal fun Modifier.commentSwipe(canOpenAuthor: Boolean, onCommit: (toAuthor: Boolean) -> Unit): Modifier {
    val scope = rememberCoroutineScope()
    var offset by remember { mutableFloatStateOf(0f) }
    var settling by remember { mutableStateOf(false) }
    val leftward by rememberUpdatedState(canOpenAuthor)
    val commit by rememberUpdatedState(onCommit)
    // The gesture sits outside the layer it moves, so the finger is read where the content rests.
    return pointerInput(Unit) {
        val fling = 650.dp.toPx()
        awaitEachGesture {
            val down = awaitFirstDown(requireUnconsumed = false)
            if (settling) return@awaitEachGesture
            val slop = viewConfiguration.touchSlop
            var dx = 0f
            var dy = 0f
            while (true) {
                val change = awaitPointerEvent().changes.firstOrNull { it.id == down.id } ?: return@awaitEachGesture
                if (!change.pressed || change.isConsumed) return@awaitEachGesture
                val delta = change.positionChange()
                dx += delta.x
                dy += delta.y
                if (commentSwipeClaims(dx, dy, slop)) {
                    if (dx < 0 && !leftward) return@awaitEachGesture
                    change.consume()
                    break
                }
                if (abs(dy) > slop) return@awaitEachGesture
            }
            val width = size.width.toFloat().coerceAtLeast(1f)
            val min = if (leftward) -width else 0f
            val tracker = VelocityTracker()
            tracker.addPosition(down.uptimeMillis, down.position)
            while (true) {
                // Claimed: ahead of the content from here, so nothing under the finger scrolls or clicks.
                val change = awaitPointerEvent(PointerEventPass.Initial).changes.firstOrNull { it.id == down.id } ?: break
                tracker.addPosition(change.uptimeMillis, change.position)
                val x = change.positionChange().x
                change.consume()
                if (!change.pressed) break
                offset = (offset + x).coerceIn(min, width)
            }
            val velocity = tracker.calculateVelocity().x
            val done = commentSwipeCommits(offset, width, velocity, fling)
            val toAuthor = offset < 0
            settling = true
            scope.launch {
                if (done) {
                    animate(offset, if (toAuthor) -width else width, velocity, tween(180)) { v, _ -> offset = v }
                    commit(toAuthor)
                } else {
                    animate(offset, 0f, velocity, spring(dampingRatio = 0.86f, stiffness = 520f)) { v, _ -> offset = v }
                }
                settling = false
            }
        }
    }.graphicsLayer {
        translationX = offset
        alpha = 1f - 0.5f * (abs(offset) / size.width.coerceAtLeast(1f)).coerceIn(0f, 1f)
    }
}
