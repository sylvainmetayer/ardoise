package dev.sylvain.ardoise


import androidx.compose.foundation.Canvas
import androidx.compose.foundation.background
import androidx.compose.foundation.layout.aspectRatio
import androidx.camera.core.CameraSelector
import androidx.camera.core.ImageAnalysis
import androidx.camera.core.Preview
import androidx.camera.lifecycle.ProcessCameraProvider
import androidx.camera.view.PreviewView
import androidx.compose.runtime.Composable
import androidx.compose.runtime.DisposableEffect
import androidx.compose.runtime.getValue
import androidx.compose.runtime.mutableStateOf
import androidx.compose.runtime.remember
import androidx.compose.runtime.rememberUpdatedState
import androidx.compose.runtime.setValue
import androidx.compose.ui.Modifier
import androidx.compose.ui.geometry.Offset
import androidx.compose.ui.geometry.Size
import androidx.compose.ui.graphics.Color
import androidx.compose.ui.semantics.contentDescription
import androidx.compose.ui.semantics.semantics
import androidx.compose.ui.viewinterop.AndroidView
import androidx.lifecycle.compose.LocalLifecycleOwner
import com.google.zxing.BarcodeFormat
import com.google.zxing.BinaryBitmap
import com.google.zxing.DecodeHintType
import com.google.zxing.LuminanceSource
import com.google.zxing.PlanarYUVLuminanceSource
import com.google.zxing.common.BitMatrix
import com.google.zxing.common.HybridBinarizer
import com.google.zxing.qrcode.QRCodeReader
import com.google.zxing.qrcode.QRCodeWriter
import java.util.concurrent.Executors

/** Le QR code d'un texte, une case par module, marge comprise ; nul si le texte est trop long. */
fun qrMatrix(text: String): BitMatrix? = runCatching { QRCodeWriter().encode(text, BarcodeFormat.QR_CODE, 0, 0) }.getOrNull()

/** Le texte du QR code d'une image ; nul si aucun ne s'y lit. */
fun readQr(image: LuminanceSource): String? = runCatching {
    QRCodeReader().decode(BinaryBitmap(HybridBinarizer(image)), mapOf(DecodeHintType.TRY_HARDER to true)).text
}.getOrNull()

/** Le QR code d'une image d'appareil photo, par son plan de luminance (stride octets par ligne, dont width utiles). */
fun readQrLuma(bytes: ByteArray, stride: Int, width: Int, height: Int): String? =
    readQr(PlanarYUVLuminanceSource(bytes, stride, height, 0, 0, width, height, false))

/**
 * L'aperçu de l'appareil photo, qui cherche un QR code dans chaque image et le rend une fois. La permission
 * est déjà accordée. onFailed : pas d'appareil photo utilisable.
 */
@Composable
fun QrScanner(modifier: Modifier = Modifier, onFailed: () -> Unit, onRead: (String) -> Unit) {
    val owner = LocalLifecycleOwner.current
    val read by rememberUpdatedState(onRead)
    val failed by rememberUpdatedState(onFailed)
    val worker = remember { Executors.newSingleThreadExecutor() }
    var camera by remember { mutableStateOf<ProcessCameraProvider?>(null) }
    // L'écran peut être quitté avant que l'appareil photo soit prêt, ou entre une lecture et son annonce.
    var disposed by remember { mutableStateOf(false) }
    DisposableEffect(Unit) {
        onDispose {
            disposed = true
            camera?.unbindAll()
            worker.shutdown()
        }
    }
    AndroidView(modifier = modifier, factory = { context ->
        val view = PreviewView(context)
        val future = ProcessCameraProvider.getInstance(context)
        future.addListener({
            if (disposed) return@addListener
            runCatching {
                val provider = future.get()
                val preview = Preview.Builder().build().also { it.surfaceProvider = view.surfaceProvider }
                val analysis = ImageAnalysis.Builder().setBackpressureStrategy(ImageAnalysis.STRATEGY_KEEP_ONLY_LATEST).build()
                var found = false
                analysis.setAnalyzer(worker) { image ->
                    // Le premier plan de l'image est sa luminance : tout ce qu'il faut pour un QR code.
                    val text = if (found) null else image.use {
                        val plane = it.planes[0]
                        val bytes = ByteArray(plane.rowStride * it.height)
                        plane.buffer.get(bytes, 0, minOf(bytes.size, plane.buffer.remaining()))
                        readQrLuma(bytes, plane.rowStride, it.width, it.height)
                    }
                    if (text != null) {
                        found = true
                        view.post { if (!disposed) read(text) }
                    }
                }
                provider.unbindAll()
                provider.bindToLifecycle(owner, CameraSelector.DEFAULT_BACK_CAMERA, preview, analysis)
                camera = provider
            }.onFailure { failed() }
        }, context.mainExecutor)
        view
    })
}

/** Noir sur blanc dans les deux modes : un lecteur de QR code ne lit pas l'inverse. */
@Composable
fun QrCode(text: String, description: String, modifier: Modifier = Modifier) {
    val matrix = remember(text) { qrMatrix(text) } ?: return
    Canvas(modifier.aspectRatio(1f).background(Color.White).semantics { contentDescription = description }) {
        val cell = size.width / matrix.width
        for (y in 0 until matrix.height) for (x in 0 until matrix.width) {
            // Un rien plus large que la case : pas de filet blanc entre deux modules voisins.
            if (matrix[x, y]) drawRect(Color.Black, Offset(x * cell, y * cell), Size(cell + 0.5f, cell + 0.5f))
        }
    }
}
