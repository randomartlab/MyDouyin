package dev.margbug.mydouyin.tv.ui.phone

import android.Manifest
import android.content.Context
import android.content.pm.PackageManager
import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.net.Uri
import androidx.activity.compose.BackHandler
import androidx.activity.compose.rememberLauncherForActivityResult
import androidx.activity.result.contract.ActivityResultContracts
import androidx.camera.core.Camera
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.ImageProxy
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.animation.core.RepeatMode
import androidx.compose.animation.core.animateFloat
import androidx.compose.animation.core.infiniteRepeatable
import androidx.compose.animation.core.rememberInfiniteTransition
import androidx.compose.animation.core.tween
import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.gestures.detectTapGestures
import androidx.compose.foundation.layout.Arrangement
import androidx.compose.foundation.layout.Box
import androidx.compose.foundation.layout.Column
import androidx.compose.foundation.layout.Row
import androidx.compose.foundation.layout.fillMaxSize
import androidx.compose.foundation.layout.fillMaxWidth
import androidx.compose.foundation.layout.navigationBarsPadding
import androidx.compose.foundation.layout.padding
import androidx.compose.foundation.layout.size
import androidx.compose.foundation.layout.statusBarsPadding
import androidx.compose.foundation.layout.widthIn
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.LaunchedEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberCoroutineScope
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Alignment
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.CornerRadius
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.BlendMode
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.graphics.CompositingStrategy
import androidx.compose.ui.graphics.SolidColor
import androidx.compose.ui.graphics.StrokeCap
import androidx.compose.ui.graphics.StrokeJoin
import androidx.compose.ui.graphics.drawscope.Stroke
import androidx.compose.ui.graphics.graphicsLayer
import androidx.compose.ui.graphics.vector.ImageVector
import androidx.compose.ui.graphics.vector.PathBuilder
import androidx.compose.ui.graphics.vector.path
import androidx.compose.ui.input.pointer.pointerInput
import androidx.compose.ui.platform.LocalContext
import androidx.compose.ui.text.font.FontWeight
import androidx.compose.ui.text.style.TextAlign
import androidx.compose.ui.unit.dp
import androidx.compose.ui.unit.sp
import androidx.compose.ui.viewinterop.AndroidView
import androidx.core.content.ContextCompat
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.MultiFormatReader
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.RGBLuminanceSource
import com.google.zxing.common.GlobalHistogramBinarizer
import com.google.zxing.common.HybridBinarizer
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcon
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIconButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneIcons
import dev.margbug.mydouyin.tv.ui.designsystem.PhonePrimaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneSecondaryButton
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneText
import dev.margbug.mydouyin.tv.ui.designsystem.PhoneTypography
import dev.margbug.mydouyin.tv.ui.designsystem.rememberPhoneHaptics
import dev.margbug.mydouyin.tv.ui.theme.LocalAccent
import java.util.concurrent.Executors
import kotlinx.coroutines.Dispatchers
import kotlinx.coroutines.launch
import kotlinx.coroutines.withContext

/** Glyphs the scanner and its entry button need that the shared icon set does not have. */
internal object ScanGlyphs {
    private fun stroke(name: String, block: PathBuilder.() -> Unit): ImageVector = ImageVector.Builder(
        name = name,
        defaultWidth = 24.dp,
        defaultHeight = 24.dp,
        viewportWidth = 24f,
        viewportHeight = 24f,
    ).path(
        fill = null,
        stroke = SolidColor(Color.Black),
        strokeLineWidth = 1.9f,
        strokeLineCap = StrokeCap.Round,
        strokeLineJoin = StrokeJoin.Round,
        pathBuilder = block,
    ).build()

    private fun PathBuilder.square(x: Float, y: Float, s: Float) {
        moveTo(x, y)
        horizontalLineTo(x + s)
        verticalLineTo(y + s)
        horizontalLineTo(x)
        close()
    }

    val Qr: ImageVector by lazy {
        stroke("Qr") {
            square(3f, 3f, 7f)
            square(14f, 3f, 7f)
            square(3f, 14f, 7f)
            moveTo(14f, 14f)
            horizontalLineTo(17f)
            moveTo(21f, 14f)
            verticalLineTo(21f)
            horizontalLineTo(17f)
            moveTo(14f, 18f)
            verticalLineTo(21f)
        }
    }

    val Flash: ImageVector by lazy {
        stroke("Flash") {
            moveTo(13f, 2f)
            lineTo(4f, 14f)
            horizontalLineTo(12f)
            lineTo(11f, 22f)
            lineTo(20f, 10f)
            horizontalLineTo(12f)
            close()
        }
    }

    val Image: ImageVector by lazy {
        stroke("Image") {
            moveTo(5f, 3f)
            horizontalLineTo(19f)
            arcTo(2f, 2f, 0f, false, true, 21f, 5f)
            verticalLineTo(19f)
            arcTo(2f, 2f, 0f, false, true, 19f, 21f)
            horizontalLineTo(5f)
            arcTo(2f, 2f, 0f, false, true, 3f, 19f)
            verticalLineTo(5f)
            arcTo(2f, 2f, 0f, false, true, 5f, 3f)
            close()
            moveTo(21f, 15f)
            lineTo(16f, 10f)
            lineTo(5f, 21f)
            moveTo(8.5f, 7f)
            arcTo(1.5f, 1.5f, 0f, true, true, 8.49f, 7f)
        }
    }

    val Copy: ImageVector by lazy {
        stroke("Copy") {
            moveTo(10f, 8f)
            horizontalLineTo(19f)
            arcTo(2f, 2f, 0f, false, true, 21f, 10f)
            verticalLineTo(19f)
            arcTo(2f, 2f, 0f, false, true, 19f, 21f)
            horizontalLineTo(10f)
            arcTo(2f, 2f, 0f, false, true, 8f, 19f)
            verticalLineTo(10f)
            arcTo(2f, 2f, 0f, false, true, 10f, 8f)
            close()
            moveTo(4f, 16f)
            arcTo(2f, 2f, 0f, false, true, 3f, 14.5f)
            verticalLineTo(5f)
            arcTo(2f, 2f, 0f, false, true, 5f, 3f)
            horizontalLineTo(14.5f)
            arcTo(2f, 2f, 0f, false, true, 16f, 4f)
        }
    }
}

private val QR_HINTS = mapOf(
    DecodeHintType.POSSIBLE_FORMATS to listOf(BarcodeFormat.QR_CODE),
    DecodeHintType.TRY_HARDER to true,
)

/** The QR text in [source], trying the hybrid then the global binarizer; null when none is found. */
private fun decodeQr(source: LuminanceSource): String? {
    val reader = MultiFormatReader().apply { setHints(QR_HINTS) }
    for (binarizer in listOf(HybridBinarizer(source), GlobalHistogramBinarizer(source))) {
        val text = runCatching { reader.decodeWithState(BinaryBitmap(binarizer)).text }.getOrNull()
        reader.reset()
        if (!text.isNullOrEmpty()) return text
    }
    return null
}

/** The QR text in an ARGB picture (a gallery screenshot). */
internal fun decodeQrPixels(pixels: IntArray, width: Int, height: Int): String? =
    decodeQr(RGBLuminanceSource(width, height, pixels))

private fun decodeQrBitmap(bitmap: Bitmap): String? {
    val pixels = IntArray(bitmap.width * bitmap.height)
    bitmap.getPixels(pixels, 0, bitmap.width, 0, 0, bitmap.width, bitmap.height)
    return decodeQrPixels(pixels, bitmap.width, bitmap.height)
}

/** Decodes the picked image at no more than ~1600px on its long side, then reads its QR. */
private fun decodeQrImage(context: Context, uri: Uri): String? {
    val bounds = BitmapFactory.Options().apply { inJustDecodeBounds = true }
    // A bounds-only decode returns null by design; the size lands in [bounds].
    context.contentResolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, bounds) }
    if (bounds.outWidth <= 0 || bounds.outHeight <= 0) return null
    var sample = 1
    while (maxOf(bounds.outWidth, bounds.outHeight) / (sample * 2) >= 1600) sample *= 2
    val opts = BitmapFactory.Options().apply { inSampleSize = sample }
    val bitmap = context.contentResolver.openInputStream(uri)?.use { BitmapFactory.decodeStream(it, null, opts) } ?: return null
    return try {
        decodeQrBitmap(bitmap)
    } finally {
        bitmap.recycle()
    }
}

/** The luminance (Y) plane of a camera frame. */
private fun ImageProxy.toLuminance(): LuminanceSource {
    val plane = planes[0]
    val buffer = plane.buffer.duplicate().apply { rewind() }
    val bytes = ByteArray(buffer.remaining()).also { buffer.get(it) }
    return PlanarYUVLuminanceSource(bytes, plane.rowStride, height, 0, 0, width, height, false)
}

/**
 * Scans the desktop's pairing QR (iOS `CompanionQRScannerViewController`): the back camera through
 * CameraX and ZXing, or a picture from the gallery, which is the only way on an emulator or without
 * camera permission. The first [CompanionPairQRParser] match ends the scan with [onResult];
 * other QR codes are named once and scanning goes on.
 */
@Composable
internal fun PhoneQrScannerScreen(
    onResult: (CompanionPairQR) -> Unit,
    onManualEntry: () -> Unit,
    onClose: () -> Unit,
) {
    val context = LocalContext.current
    val accent = LocalAccent.current
    val haptics = rememberPhoneHaptics()
    val scope = rememberCoroutineScope()
    var permission by remember {
        mutableStateOf(ContextCompat.checkSelfPermission(context, Manifest.permission.CAMERA) == PackageManager.PERMISSION_GRANTED)
    }
    var asked by remember { mutableStateOf(false) }
    var message by remember { mutableStateOf<String?>(null) }
    var finished by remember { mutableStateOf(false) }
    var camera by remember { mutableStateOf<Camera?>(null) }
    var torchOn by remember { mutableStateOf(false) }
    var lastRejected by remember { mutableStateOf("") }
    val latestOnResult by rememberUpdatedState(onResult)

    fun handle(text: String) {
        if (finished) return
        val payload = CompanionPairQRParser.parse(text)
        if (payload != null) {
            finished = true
            haptics.longPress()
            latestOnResult(payload)
            return
        }
        if (text != lastRejected) {
            lastRejected = text
            message = "这不是 MyDouyin 的配对二维码"
        }
    }

    val permissionLauncher = rememberLauncherForActivityResult(ActivityResultContracts.RequestPermission()) { granted ->
        permission = granted
        asked = true
    }
    val galleryLauncher = rememberLauncherForActivityResult(ActivityResultContracts.GetContent()) { uri ->
        if (uri == null) return@rememberLauncherForActivityResult
        scope.launch {
            val text = withContext(Dispatchers.Default) { runCatching { decodeQrImage(context, uri) }.getOrNull() }
            if (text == null) {
                message = "这张图片里没有识别到二维码"
            } else {
                lastRejected = ""
                handle(text)
            }
        }
    }

    LaunchedEffect(Unit) {
        if (!permission) runCatching { permissionLauncher.launch(Manifest.permission.CAMERA) }.onFailure { asked = true }
    }
    BackHandler(onBack = onClose)

    Box(
        Modifier
            .fillMaxSize()
            .background(Color.Black)
            // Swallows taps so nothing under the full-screen scanner reacts.
            .pointerInput(Unit) { detectTapGestures { } },
    ) {
        if (permission) {
            CameraPreview(onFrameText = ::handle, onCamera = { camera = it })
            ScanReticle()
        } else {
            Column(
                Modifier.align(Alignment.Center).widthIn(max = 420.dp).padding(28.dp),
                horizontalAlignment = Alignment.CenterHorizontally,
                verticalArrangement = Arrangement.spacedBy(12.dp),
            ) {
                PhoneIcon(ScanGlyphs.Qr, null, Modifier.size(44.dp), tint = Color.White.copy(alpha = 0.8f))
                PhoneText(
                    if (asked) "没有相机权限" else "正在请求相机权限…",
                    style = PhoneTypography.sectionTitle,
                    color = Color.White,
                )
                PhoneText(
                    "可以允许相机后扫码，也可以把电脑上的配对二维码截图，从相册里识别。",
                    style = PhoneTypography.caption,
                    color = Color.White.copy(alpha = 0.72f),
                    textAlign = TextAlign.Center,
                )
                if (asked) {
                    PhoneSecondaryButton(
                        label = "允许使用相机",
                        onClick = { permissionLauncher.launch(Manifest.permission.CAMERA) },
                        containerColor = Color.White.copy(alpha = 0.14f),
                        contentColor = Color.White,
                        height = 42.dp,
                    )
                }
            }
        }

        Row(
            Modifier.fillMaxWidth().statusBarsPadding().padding(horizontal = 12.dp, vertical = 8.dp),
            verticalAlignment = Alignment.CenterVertically,
        ) {
            PhoneIconButton(
                icon = PhoneIcons.Close,
                contentDescription = "关闭扫码",
                onClick = onClose,
                containerColor = Color.Black.copy(alpha = 0.4f),
                borderColor = Color.White.copy(alpha = 0.2f),
                tint = Color.White,
            )
            PhoneText(
                "扫描电脑上的配对二维码",
                style = PhoneTypography.label.copy(fontSize = 16.sp, fontWeight = FontWeight.SemiBold),
                color = Color.White,
                textAlign = TextAlign.Center,
                modifier = Modifier.weight(1f),
            )
            val torch = camera?.takeIf { it.cameraInfo.hasFlashUnit() }
            if (torch != null) {
                PhoneIconButton(
                    icon = ScanGlyphs.Flash,
                    contentDescription = if (torchOn) "关闭手电筒" else "打开手电筒",
                    onClick = {
                        torchOn = !torchOn
                        torch.cameraControl.enableTorch(torchOn)
                    },
                    containerColor = if (torchOn) accent else Color.Black.copy(alpha = 0.4f),
                    borderColor = Color.White.copy(alpha = 0.2f),
                    tint = Color.White,
                )
            } else {
                Box(Modifier.size(36.dp))
            }
        }

        Column(
            Modifier.align(Alignment.BottomCenter).fillMaxWidth().navigationBarsPadding().padding(20.dp),
            horizontalAlignment = Alignment.CenterHorizontally,
            verticalArrangement = Arrangement.spacedBy(12.dp),
        ) {
            PhoneText(
                message ?: "在电脑「设置 → 客厅伴侣服务」里打开配对二维码，放进框内即可自动识别",
                style = PhoneTypography.caption,
                color = if (message != null) Color(0xFFFDE68A) else Color.White.copy(alpha = 0.82f),
                textAlign = TextAlign.Center,
            )
            Row(horizontalArrangement = Arrangement.spacedBy(10.dp)) {
                PhonePrimaryButton(
                    label = "从相册识别",
                    onClick = { runCatching { galleryLauncher.launch("image/*") }.onFailure { message = "没有可用的相册应用" } },
                    leadingIcon = ScanGlyphs.Image,
                    height = 44.dp,
                )
                PhoneSecondaryButton(
                    label = "手动输入",
                    onClick = onManualEntry,
                    containerColor = Color.White.copy(alpha = 0.14f),
                    contentColor = Color.White,
                    height = 44.dp,
                )
            }
        }
    }
}

/** The back camera's preview with a ZXing analyzer on its own thread; [onFrameText] runs on the main thread. */
@Composable
private fun CameraPreview(onFrameText: (String) -> Unit, onCamera: (Camera?) -> Unit) {
    val context = LocalContext.current
    val lifecycleOwner = LocalLifecycleOwner.current
    val latestOnFrameText by rememberUpdatedState(onFrameText)
    val previewView = remember { PreviewView(context).apply { scaleType = PreviewView.ScaleType.FILL_CENTER } }

    DisposableEffect(lifecycleOwner) {
        val executor = Executors.newSingleThreadExecutor()
        val mainExecutor = ContextCompat.getMainExecutor(context)
        val preview = Preview.Builder().build().also { it.setSurfaceProvider(previewView.surfaceProvider) }
        val analysis = ImageAnalysis.Builder()
            .setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST)
            .build()
        analysis.setAnalyzer(executor) { image ->
            val text = runCatching { decodeQr(image.toLuminance()) }.getOrNull()
            image.close()
            if (text != null) mainExecutor.execute { latestOnFrameText(text) }
        }
        var provider: ProcessCameraProvider? = null
        var disposed = false
        val future = runCatching { ProcessCameraProvider.getInstance(context) }.getOrNull()
        future?.addListener({
            if (disposed) return@addListener
            val p = runCatching { future.get() }.getOrNull() ?: return@addListener
            provider = p
            runCatching {
                p.unbind(preview, analysis)
                onCamera(p.bindToLifecycle(lifecycleOwner, CameraSelector.DEFAULT_BACK_CAMERA, preview, analysis))
            }
        }, mainExecutor)
        onDispose {
            disposed = true
            onCamera(null)
            runCatching { provider?.unbind(preview, analysis) }
            analysis.clearAnalyzer()
            executor.shutdown()
        }
    }
    AndroidView(factory = { previewView }, modifier = Modifier.fillMaxSize())
}

/** A dimmed frame with a clear square, corner brackets and a sweeping line. */
@Composable
private fun ScanReticle() {
    val accent = LocalAccent.current
    val sweep = rememberInfiniteTransition(label = "qrSweep")
    val progress by sweep.animateFloat(0f, 1f, infiniteRepeatable(tween(1800), RepeatMode.Reverse), label = "qrSweepProgress")
    Canvas(Modifier.fillMaxSize().graphicsLayer { compositingStrategy = CompositingStrategy.Offscreen }) {
        val side = minOf(size.width, size.height) * 0.66f
        val topLeft = Offset((size.width - side) / 2f, (size.height - side) / 2f - size.height * 0.04f)
        val radius = CornerRadius(20.dp.toPx())
        drawRect(Color.Black.copy(alpha = 0.55f))
        drawRoundRect(Color.Transparent, topLeft, Size(side, side), radius, blendMode = BlendMode.Clear)
        val arm = side * 0.14f
        val w = 4.dp.toPx()
        val r = topLeft.x + side
        val b = topLeft.y + side
        val corners = listOf(
            topLeft to Offset(1f, 1f),
            Offset(r, topLeft.y) to Offset(-1f, 1f),
            Offset(topLeft.x, b) to Offset(1f, -1f),
            Offset(r, b) to Offset(-1f, -1f),
        )
        corners.forEach { (p, d) ->
            drawLine(Color.White, p, p + Offset(arm * d.x, 0f), w, StrokeCap.Round)
            drawLine(Color.White, p, p + Offset(0f, arm * d.y), w, StrokeCap.Round)
        }
        val y = topLeft.y + side * (0.08f + 0.84f * progress)
        drawLine(accent, Offset(topLeft.x + side * 0.08f, y), Offset(r - side * 0.08f, y), 2.dp.toPx(), StrokeCap.Round)
        drawRoundRect(Color.White.copy(alpha = 0.35f), topLeft, Size(side, side), radius, style = Stroke(1.dp.toPx()))
    }
}
