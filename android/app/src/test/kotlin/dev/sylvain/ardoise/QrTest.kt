package dev.sylvain.ardoise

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
        assertEquals(link, readQr(pixels, w, w))
        assertNull(readQr(IntArray(100 * 100) { 0xFFFFFFFF.toInt() }, 100, 100))
    }
}
