package dev.sylvain.ardoise

import com.google.zxing.RGBLuminanceSource
import org.junit.Assert.assertEquals
import org.junit.Assert.assertNull
import org.junit.Test

class QrTest {
    @Test fun allerRetour() {
        val link = "https://ardoise.example/i/abcDEF123-_xyz"
        val m = qrMatrix(link)!!
        // Comme une photo : chaque module grossi, noir ou blanc.
        val zoom = 6
        val w = m.width * zoom
        val pixels = IntArray(w * w) { i -> if (m[i % w / zoom, i / w / zoom]) 0xFF000000.toInt() else 0xFFFFFFFF.toInt() }
        assertEquals(link, readQr(RGBLuminanceSource(w, w, pixels)))
        // Comme une image de l'appareil photo : un octet de luminance par point, des lignes plus longues que l'image.
        val stride = w + 8
        val luma = ByteArray(stride * w) { i -> if (i % stride < w && m[i % stride / zoom, i / stride / zoom]) 0 else -1 }
        assertEquals(link, readQrLuma(luma, stride, w, w))
        assertNull(readQr(RGBLuminanceSource(100, 100, IntArray(100 * 100) { 0xFFFFFFFF.toInt() })))
    }
}
