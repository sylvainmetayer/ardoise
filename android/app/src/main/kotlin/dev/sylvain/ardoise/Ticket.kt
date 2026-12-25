package dev.sylvain.ardoise

import java.time.LocalDate
import ai.onnxruntime.OnnxTensor
import ai.onnxruntime.OrtEnvironment
import android.content.Context
import android.graphics.Bitmap
import android.graphics.Canvas
import android.graphics.Matrix
import android.graphics.Paint
import java.nio.FloatBuffer
import kotlin.math.PI
import kotlin.math.abs
import kotlin.math.atan2
import kotlin.math.cos
import kotlin.math.hypot
import kotlin.math.max
import kotlin.math.min
import kotlin.math.roundToInt
import kotlin.math.sin

/*
 * Lire un ticket de caisse sur le téléphone, sans réseau (#7), avec les petits modèles PP-OCRv5
 * (détection des zones de texte, puis lecture de chaque zone) exécutés par ONNX Runtime ; android/ocr dit d'où ils viennent.
 * La lecture préremplit la saisie par articles : la personne corrige avant d'enregistrer.
 */

/** Un mot lu : son centre, la direction de sa ligne (vecteur unité), sa hauteur, son texte. */
class Word(val cx: Float, val cy: Float, val ux: Float, val uy: Float, val h: Float, val text: String, val w: Float = 0f)

// Un prix en fin de ligne, séparé du libellé par un blanc : « 01.23.45.67.89 » ou « 12.05.26 » n'en sont pas.
// Après lui, au plus la devise et la lettre du taux de TVA.
private val PRICE = Regex("""^(.*?\S)\s+(-?\d{1,3}(?:\.\d{3})+,\d{2}|-?\d{1,3}(?:[ \u00a0\u202f]\d{3})+[.,]\d{2}|-?\d{1,4}[.,]\d{2})\s*(?:€|EUR)?\s*(?:[A-Z]\.?)?$""")
private val TOTAL = Regex("^t[o0c]tal", RegexOption.IGNORE_CASE)
// Ni des articles ni le total à payer : sous-total, total hors taxes, total des remises, des articles ou de TVA, lignes de TVA.
private val ASIDE = Regex("""^(sous.?t[o0c]tal|t[o0c]tal\s*h\.?\s?t|t[o0c]tal\s*(des\s*)?(remises?|[eé]conomies?|articles?|t\.?v\.?a)|t\.?v\.?a)""", RegexOption.IGNORE_CASE)

/**
 * Range les mots en lignes, de haut en bas. Chaque mot suit la ligne dont le dernier mot, prolongé selon son
 * propre angle s'il est assez long, passe au plus près : une photo de biais n'a pas de lignes parallèles.
 */
fun ticketLines(words: List<Word>): List<String> {
    if (words.isEmpty()) return emptyList()
    val a = words.map { atan2(it.uy, it.ux) }.sorted()[words.size / 2]
    val c = cos(a)
    val s = sin(a)
    val rows = mutableListOf<MutableList<Word>>()
    for (w in words.sortedBy { it.cx * c + it.cy * s }) {
        var best: MutableList<Word>? = null
        var gap = 0.6f * w.h
        for (r in rows) {
            val l = r.last()
            // L'angle d'un mot court est trop incertain pour être prolongé loin : celui de la photo le remplace.
            val long = l.w >= 4 * l.h
            val d = abs((w.cx - l.cx) * (if (long) l.uy else s) - (w.cy - l.cy) * (if (long) l.ux else c))
            if (d < gap) {
                best = r
                gap = d
            }
        }
        if (best == null) rows += mutableListOf(w) else best += w
    }
    return rows.sortedBy { it[0].cy * c - it[0].cx * s }.map { r -> r.joinToString("  ") { it.text } }
}

/** Ce qu'on tire d'un ticket : ses articles (libellé, prix écrit avec un point) et le total qu'il annonce, s'il a été lu. */
class Ticket(val items: List<Pair<String, String>>, val total: String?, val shop: String? = null, val date: LocalDate? = null, val photo: String? = null) // photo : le chemin de la photo gardée

// Jour, mois, année (deux ou quatre chiffres) comme les écrit un ticket français, ou une date ISO ; pas le début d'un téléphone « 05.12.25.67.89 ».
private val DATE = Regex("""(?<![\d./-])(?:(\d{1,2})[/.-](\d{1,2})[/.-](\d{4}|\d{2})|(\d{4})-(\d{2})-(\d{2}))(?!\d|[./-]\d)""")
// Le haut d'un ticket porte aussi une adresse, un téléphone, un site, des « clé : valeur » et l'en-tête des colonnes.
private val UNIT_PRICE = Regex("""\d+\s*[x×*]""", RegexOption.IGNORE_CASE)
private val NOT_SHOP = Regex(""":|\d{5}|\d\d[ .]\d\d[ .]\d\d|www\.|@|\b(t[ée]l|siret|siren|tva|rue|avenue|av\.|bd|boulevard|route|chemin|all[ée]e|ticket|caisse|merci|description|d[ée]signation|montant|qt[ée]\w*)\b""", RegexOption.IGNORE_CASE)
// « ==== BIENVENUE A … » : ni le décor ni la formule d'accueil ne font partie du nom.
private val WELCOME = Regex("""^[^\p{L}\p{N}]*(bienvenue\s+((chez|aux?|[aà]|dans)\s+)?)?|[^\p{L}\p{N}]+$""", RegexOption.IGNORE_CASE)

/**
 * L'enseigne et la date d'un ticket, tirées des lignes déjà lues (#29). L'enseigne est la première ligne faite
 * surtout de lettres, au-dessus des articles, qui ne ressemble ni à une adresse ni à un téléphone. La date est la
 * première qui ne soit ni dans le futur (fin de garantie, validité d'un bon) ni vieille de plus d'un an.
 */
fun ticketHeader(lines: List<String>, today: LocalDate): Pair<String?, LocalDate?> {
    val top = lines.takeWhile { PRICE.find(it.trim()) == null && !TOTAL.containsMatchIn(it) }
    val shop = top.take(6).filterNot { NOT_SHOP.containsMatchIn(it) }.map { WELCOME.replace(it, "") }.firstOrNull { l -> l.count { it.isLetter() } >= 3 && l.count { it.isLetter() } * 10 >= l.count { !it.isWhitespace() } * 7 }
    val date = lines.asSequence().flatMap { DATE.findAll(it) }.mapNotNull { m ->
        val g = m.groupValues
        runCatching {
            if (g[4].isNotEmpty()) LocalDate.of(g[4].toInt(), g[5].toInt(), g[6].toInt())
            else LocalDate.of(g[3].toInt().let { if (it < 100) it + 2000 else it }, g[2].toInt(), g[1].toInt())
        }.getOrNull()
    }.firstOrNull { !it.isAfter(today) && it.isAfter(today.minusYears(1)) }
    return shop?.take(60) to date
}

/** Les articles d'un ticket : les lignes qui finissent par un prix, jusqu'au total. */
fun ticketItems(lines: List<String>): Ticket {
    val out = mutableListOf<Pair<String, String>>()
    for (raw in lines) {
        val line = raw.trim()
        if (ASIDE.containsMatchIn(line)) continue
        val m = PRICE.find(line)
        // « 1.234,56 » ou « 1 234,56 » : le dernier séparateur est la virgule des centimes, les autres rangent les milliers.
        val price = m?.groupValues?.get(2)?.replace(Regex("[ \u00a0\u202f]"), "")?.replace(',', '.')?.let { p -> p.substringBeforeLast('.').replace(".", "") + "." + p.substringAfterLast('.') }
        if (TOTAL.containsMatchIn(line)) return Ticket(out, price)
        if (m == null || price == null) continue
        val label = m.groupValues[1].trim()
        // « @ 4,00 » : le prix à l'unité d'une ligne déjà lue.
        // « 3 x 2,50 » aussi : le prix à l'unité, avec la quantité pour seul libellé.
        if ('@' in label || label.none { it.isLetter() } || UNIT_PRICE.matches(label)) continue
        // Une ligne à 0,00 ou une remise (« -0,50 », « - 0,50 ») n'est pas un article à partager : l'écart avec le total le dira.
        if (price.toDouble() <= 0 || label.endsWith('-')) continue
        out += label to price
    }
    return Ticket(out, null)
}

/** Le texte d'une suite de classes du modèle de lecture : sans les blancs (0) ni les répétitions. */
fun ctcText(ids: IntArray, chars: List<String>): String =
    ids.indices.filter { ids[it] != 0 && (it == 0 || ids[it] != ids[it - 1]) }.joinToString("") { chars[ids[it]] }

/** Les deux modèles, chargés une fois. À fermer. */
class TicketReader(context: Context) : AutoCloseable {
    private val env = OrtEnvironment.getEnvironment()
    private val det = env.createSession(context.assets.open("ocr/det.ort").use { it.readBytes() })
    private val rec = runCatching { env.createSession(context.assets.open("ocr/rec.ort").use { it.readBytes() }) }
        .getOrElse { det.close(); throw it }
    private val chars = listOf("") + context.assets.open("ocr/chars.txt").bufferedReader().use { it.readLines() } + " "

    override fun close() {
        det.close()
        rec.close()
    }

    /** L'image en tenseur 1×3×h×w, plans bleu, vert, rouge comme à l'entraînement des modèles. */
    private fun tensor(bmp: Bitmap, mean: FloatArray, std: FloatArray): OnnxTensor {
        val px = IntArray(bmp.width * bmp.height)
        bmp.getPixels(px, 0, bmp.width, 0, 0, bmp.width, bmp.height)
        val buf = FloatBuffer.allocate(3 * px.size)
        for (ch in 0 until 3) for (p in px) buf.put((((p shr (ch * 8)) and 0xFF) / 255f - mean[ch]) / std[ch])
        buf.rewind()
        return OnnxTensor.createTensor(env, buf, longArrayOf(1, 3, bmp.height.toLong(), bmp.width.toLong()))
    }

    /** Les mots de la photo. */
    fun read(source: Bitmap): List<Word> {
        val k = min(1f, 1600f / max(source.width, source.height))
        val im = Bitmap.createScaledBitmap(source, (source.width * k).roundToInt(), (source.height * k).roundToInt(), true)
        val kd = min(1f, 960f / max(im.width, im.height))
        val w = max(32, (im.width * kd / 32).roundToInt() * 32)
        val h = max(32, (im.height * kd / 32).roundToInt() * 32)
        val small = Bitmap.createScaledBitmap(im, w, h, true)
        // La carte du texte : pour chaque point, la probabilité qu'il soit dans une ligne de texte.
        val p = FloatArray(w * h)
        tensor(small, floatArrayOf(0.485f, 0.456f, 0.406f), floatArrayOf(0.229f, 0.224f, 0.225f)).use { t ->
            det.run(mapOf(det.inputNames.first() to t)).use { (it[0] as OnnxTensor).floatBuffer.get(p) }
        }
        val seen = BooleanArray(w * h)
        val q = IntArray(w * h)
        val fx = im.width.toFloat() / w
        val fy = im.height.toFloat() / h
        val paint = Paint(Paint.FILTER_BITMAP_FLAG)
        val words = mutableListOf<Word>()
        for (start in 0 until w * h) {
            if (seen[start] || p[start] <= 0.3f) continue
            // Une tache de la carte : une zone de texte.
            var n = 0
            var head = 0
            q[n++] = start
            seen[start] = true
            while (head < n) {
                val i = q[head++]
                val x = i % w
                if (x > 0 && !seen[i - 1] && p[i - 1] > 0.3f) { seen[i - 1] = true; q[n++] = i - 1 }
                if (x < w - 1 && !seen[i + 1] && p[i + 1] > 0.3f) { seen[i + 1] = true; q[n++] = i + 1 }
                if (i >= w && !seen[i - w] && p[i - w] > 0.3f) { seen[i - w] = true; q[n++] = i - w }
                if (i < w * (h - 1) && !seen[i + w] && p[i + w] > 0.3f) { seen[i + w] = true; q[n++] = i + w }
            }
            if (n < 10) continue
            var sx = 0.0
            var sy = 0.0
            var sp = 0.0
            for (t in 0 until n) { sx += q[t] % w; sy += q[t] / w; sp += p[q[t]] }
            if (sp / n < 0.6) continue
            val mx = sx / n
            val my = sy / n
            var sxx = 0.0
            var syy = 0.0
            var sxy = 0.0
            for (t in 0 until n) {
                val dx = q[t] % w - mx
                val dy = q[t] / w - my
                sxx += dx * dx; syy += dy * dy; sxy += dx * dy
            }
            // L'axe principal de la tache donne l'angle de la ligne ; le rectangle est celui qui la contient.
            // Jamais à plus de 45° : l'axe d'une tache plus haute que large (un « 1 » seul) est vertical, et la
            // zone serait lue couchée.
            val angle = (0.5 * atan2(2 * sxy, sxx - syy)).let { if (it > PI / 4) it - PI / 2 else if (it < -PI / 4) it + PI / 2 else it }
            val ux = cos(angle)
            val uy = sin(angle)
            var u0 = Double.MAX_VALUE
            var u1 = -Double.MAX_VALUE
            var v0 = Double.MAX_VALUE
            var v1 = -Double.MAX_VALUE
            for (t in 0 until n) {
                val dx = q[t] % w - mx
                val dy = q[t] / w - my
                val pu = dx * ux + dy * uy
                val pv = dy * ux - dx * uy
                u0 = min(u0, pu); u1 = max(u1, pu); v0 = min(v0, pv); v1 = max(v1, pv)
            }
            val lw = u1 - u0 + 1
            val lh = v1 - v0 + 1
            // La tache est plus petite que le texte : on l'élargit comme le fait PaddleOCR (« unclip » 1,5).
            val grow = lw * lh * 1.5 / (2 * (lw + lh))
            val hw = lw / 2 + grow
            val hh = lh / 2 + grow
            if (min(hw, hh) * 2 < 3) continue
            val cu = (u0 + u1) / 2
            val cv = (v0 + v1) / 2
            val cx = mx + cu * ux - cv * uy
            val cy = my + cu * uy + cv * ux
            // Coins dans l'image : haut gauche, haut droit, bas droit, bas gauche.
            val quad = FloatArray(8)
            for ((j, ab) in listOf(-1 to -1, 1 to -1, 1 to 1, -1 to 1).withIndex()) {
                quad[2 * j] = ((cx + ab.first * hw * ux - ab.second * hh * uy) * fx).toFloat()
                quad[2 * j + 1] = ((cy + ab.first * hw * uy + ab.second * hh * ux) * fy).toFloat()
            }
            val bw = hypot(quad[2] - quad[0], quad[3] - quad[1])
            val bh = hypot(quad[6] - quad[0], quad[7] - quad[1])
            val cw = (bw * 48 / bh).roundToInt().coerceIn(8, 1600)
            // La zone, redressée à 48 points de haut, comme le modèle de lecture l'attend.
            val crop = Bitmap.createBitmap(cw, 48, Bitmap.Config.ARGB_8888)
            val m = Matrix()
            m.setPolyToPoly(quad, 0, floatArrayOf(0f, 0f, cw.toFloat(), 0f, cw.toFloat(), 48f, 0f, 48f), 0, 4)
            Canvas(crop).drawBitmap(im, m, paint)
            val half = floatArrayOf(0.5f, 0.5f, 0.5f)
            val (text, sure) = tensor(crop, half, half).use { t ->
                rec.run(mapOf(rec.inputNames.first() to t)).use { r ->
                    val out = r[0] as OnnxTensor
                    val steps = out.info.shape[1].toInt()
                    val classes = out.info.shape[2].toInt()
                    val o = FloatArray(steps * classes)
                    out.floatBuffer.get(o)
                    val ids = IntArray(steps)
                    var sum = 0f
                    var kept = 0
                    for (s in 0 until steps) {
                        var best = 0
                        for (c in 1 until classes) if (o[s * classes + c] > o[s * classes + best]) best = c
                        ids[s] = best
                        if (best != 0) { sum += o[s * classes + best]; kept++ }
                    }
                    ctcText(ids, chars).trim() to if (kept == 0) 0f else sum / kept
                }
            }
            crop.recycle()
            if (text.isNotEmpty() && sure > 0.5f) {
                words += Word((quad[0] + quad[2] + quad[4] + quad[6]) / 4, (quad[1] + quad[3] + quad[5] + quad[7]) / 4, (quad[2] - quad[0]) / bw, (quad[3] - quad[1]) / bw, bh, text, bw)
            }
        }
        return words
    }
}
