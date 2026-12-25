// Lecture d'un ticket dans le navigateur (#7) : aucun service extérieur ; la photo part ensuite avec la dépense, comme pièce jointe (#65). Le moteur (onnxruntime-web)
// et les modèles de l'appli Android sont servis par le serveur lancé avec -ocr-dir, et chargés à la première photo.
// shortcut: les règles (lignes, articles, total) sont celles de android/.../Ticket.kt, recopiées ; les garder ensemble, ou les servir d'une seule source si elles divergent.
// Pas repris de l'appli : PDF.
(() => {
const el = document.currentScript, base = el.dataset.ocr
const file = document.getElementById('ticket-file'), status = document.getElementById('ticket-status')
if (!file) return
// La date est « choisie » dès que la personne y touche (même pour remettre aujourd'hui) ou si le formulaire revient d'une erreur ;
// une date changée par le script (formulaire repris de la file hors ligne) l'est aussi. Seule la nôtre peut être remplacée.
const what = document.getElementById('what'), date = document.getElementById('date')
let picked = el.hasAttribute('data-keep-date'), auto = ''
if (date) {
  for (const ev of ['input', 'change', 'pointerdown']) date.addEventListener(ev, () => { picked = true })
  date.addEventListener('keydown', e => { if (e.key !== 'Tab') picked = true })
}
const PRICE = /^(.*?\S)\s+(-?\d{1,3}(?:\.\d{3})+,\d{2}|-?\d{1,3}(?:[ \u00a0\u202f]\d{3})+[.,]\d{2}|-?\d{1,4}[.,]\d{2})\s*(?:€|EUR)?\s*(?:[A-Z]\.?)?$/
const TOTAL = /^t[o0c]tal/i, ASIDE = /^(sous.?t[o0c]tal|t[o0c]tal\s*h\.?\s?t|t[o0c]tal\s*(des\s*)?(remises?|[eé]conomies?|articles?|t\.?v\.?a)|t\.?v\.?a)/i
function ticketLines(words) {
  if (!words.length) return []
  const a = words.map(w => Math.atan2(w.uy, w.ux)).sort((x, y) => x - y)[words.length >> 1], c = Math.cos(a), s = Math.sin(a), rows = []
  for (const w of [...words].sort((p, q) => (p.cx * c + p.cy * s) - (q.cx * c + q.cy * s))) {
    let best = null, gap = 0.6 * w.h
    for (const r of rows) {
      const l = r[r.length - 1], long = l.w >= 4 * l.h
      const d = Math.abs((w.cx - l.cx) * (long ? l.uy : s) - (w.cy - l.cy) * (long ? l.ux : c))
      if (d < gap) { best = r; gap = d }
    }
    if (best) best.push(w); else rows.push([w])
  }
  return rows.sort((p, q) => (p[0].cy * c - p[0].cx * s) - (q[0].cy * c - q[0].cx * s)).map(r => r.map(w => w.text).join('  '))
}
function ticketItems(lines) {
  const out = []
  for (const raw of lines) {
    const line = raw.trim()
    if (ASIDE.test(line)) continue
    const m = PRICE.exec(line)
    let price = null
    if (m) { const p = m[2].replace(/[ \u00a0\u202f]/g, '').replace(',', '.'), i = p.lastIndexOf('.'); price = p.slice(0, i).replaceAll('.', '') + '.' + p.slice(i + 1) }
    if (TOTAL.test(line)) return { items: out, total: price }
    if (!m) continue
    const label = m[1].trim()
    if (label.includes('@') || !/\p{L}/u.test(label) || /^\d+\s*[x×*]$/i.test(label)) continue
    if (+price <= 0 || label.endsWith('-')) continue
    out.push([label, price])
  }
  return { items: out, total: null }
}
// Enseigne et date (#50), comme ticketHeader de Ticket.kt. \b et \w de Kotlin suivent les accents, pas ceux de JavaScript : réécrits.
const W = '[\\p{L}\\p{N}_]', B = `(?:(?<=${W})(?!${W})|(?<!${W})(?=${W}))`
const uni = src => src.replaceAll('\\b', B).replaceAll('\\w', W)
const DATE = /(?<![\d./-])(?:(\d{1,2})[/.-](\d{1,2})[/.-](\d{4}|\d{2})|(\d{4})-(\d{2})-(\d{2}))(?!\d|[./-]\d)/g
const NOT_SHOP = new RegExp(uni(String.raw`:|\d{5}|\d\d[ .]\d\d[ .]\d\d|www\.|@|\b(t[ée]l|siret|siren|tva|rue|avenue|av\.|bd|boulevard|route|chemin|all[ée]e|ticket|caisse|merci|description|d[ée]signation|montant|qt[ée]\w*)\b`), 'iu')
const WELCOME = /^[^\p{L}\p{N}]*(bienvenue\s+((chez|aux?|[aà]|dans)\s+)?)?|[^\p{L}\p{N}]+$/giu
const iso = (y, m, d) => { const t = new Date(Date.UTC(y, m - 1, d)); return t.getUTCFullYear() === y && t.getUTCMonth() === m - 1 && t.getUTCDate() === d ? t.toISOString().slice(0, 10) : null }
// today : « AAAA-MM-JJ ». Rend { shop, date } ; date est la première lue qui ne soit ni future ni vieille de plus d'un an.
function ticketHeader(lines, today) {
  const top = []
  for (const l of lines) { if (PRICE.test(l.trim()) || TOTAL.test(l)) break; top.push(l) }
  const letters = l => (l.match(/\p{L}/gu) || []).length
  const shop = top.slice(0, 6).filter(l => !NOT_SHOP.test(l)).map(l => l.replace(WELCOME, ''))
    .find(l => letters(l) >= 3 && letters(l) * 10 >= l.replace(/\s/gu, '').length * 7)
  const [y, m, d] = today.split('-').map(Number), floor = iso(y - 1, m, d) ?? iso(y - 1, m, d - 1)
  const date = lines.flatMap(l => [...l.matchAll(DATE)]).map(g => g[4] ? iso(+g[4], +g[5], +g[6]) : iso(+g[3] + (g[3].length < 4 ? 2000 : 0), +g[2], +g[1]))
    .find(t => t && t <= today && t > floor)
  return { shop: shop?.slice(0, 60), date }
}
function tensor(ctx, w, h, mean, std) {
  const d = ctx.getImageData(0, 0, w, h).data, n = w * h, f = new Float32Array(3 * n)
  // Plans bleu, vert, rouge, comme dans l'appli.
  for (let ch = 0; ch < 3; ch++) for (let i = 0; i < n; i++) f[ch * n + i] = (d[i * 4 + 2 - ch] / 255 - mean[ch]) / std[ch]
  return new ort.Tensor('float32', f, [1, 3, h, w])
}
async function read(img, det, rec, chars) {
  const k = Math.min(1, 1600 / Math.max(img.width, img.height)), iw = Math.round(img.width * k), ih = Math.round(img.height * k)
  const kd = Math.min(1, 960 / Math.max(iw, ih)), w = Math.max(32, Math.round(iw * kd / 32) * 32), h = Math.max(32, Math.round(ih * kd / 32) * 32)
  const small = new OffscreenCanvas(w, h).getContext('2d', { willReadFrequently: true })
  small.drawImage(img, 0, 0, w, h)
  const p = (await det.run({ [det.inputNames[0]]: tensor(small, w, h, [0.485, 0.456, 0.406], [0.229, 0.224, 0.225]) }))[det.outputNames[0]].data
  const seen = new Uint8Array(w * h), q = new Int32Array(w * h), fx = iw / w, fy = ih / h, words = [], shape = [0, 0]
  for (let start = 0; start < w * h; start++) {
    if (seen[start] || p[start] <= 0.3) continue
    let n = 0, head = 0
    q[n++] = start; seen[start] = 1
    while (head < n) {
      const i = q[head++], x = i % w
      if (x > 0 && !seen[i - 1] && p[i - 1] > 0.3) { seen[i - 1] = 1; q[n++] = i - 1 }
      if (x < w - 1 && !seen[i + 1] && p[i + 1] > 0.3) { seen[i + 1] = 1; q[n++] = i + 1 }
      if (i >= w && !seen[i - w] && p[i - w] > 0.3) { seen[i - w] = 1; q[n++] = i - w }
      if (i < w * (h - 1) && !seen[i + w] && p[i + w] > 0.3) { seen[i + w] = 1; q[n++] = i + w }
    }
    if (n < 10) continue
    let sx = 0, sy = 0, sp = 0
    for (let t = 0; t < n; t++) { sx += q[t] % w; sy += Math.floor(q[t] / w); sp += p[q[t]] }
    if (sp / n < 0.6) continue
    const mx = sx / n, my = sy / n
    let sxx = 0, syy = 0, sxy = 0
    for (let t = 0; t < n; t++) { const dx = q[t] % w - mx, dy = Math.floor(q[t] / w) - my; sxx += dx * dx; syy += dy * dy; sxy += dx * dy }
    let angle = 0.5 * Math.atan2(2 * sxy, sxx - syy)
    if (angle > Math.PI / 4) angle -= Math.PI / 2; else if (angle < -Math.PI / 4) angle += Math.PI / 2
    const ux = Math.cos(angle), uy = Math.sin(angle)
    let u0 = Infinity, u1 = -Infinity, v0 = Infinity, v1 = -Infinity
    for (let t = 0; t < n; t++) {
      const dx = q[t] % w - mx, dy = Math.floor(q[t] / w) - my, pu = dx * ux + dy * uy, pv = dy * ux - dx * uy
      u0 = Math.min(u0, pu); u1 = Math.max(u1, pu); v0 = Math.min(v0, pv); v1 = Math.max(v1, pv)
    }
    const lw = u1 - u0 + 1, lh = v1 - v0 + 1, grow = lw * lh * 1.5 / (2 * (lw + lh)), hw = lw / 2 + grow, hh = lh / 2 + grow
    if (Math.min(hw, hh) * 2 < 3) continue
    shape[lh > lw ? 1 : 0]++ // zones plus hautes que larges : lignes couchées
    const cu = (u0 + u1) / 2, cv = (v0 + v1) / 2, cx = (mx + cu * ux - cv * uy) * fx, cy = (my + cu * uy + cv * ux) * fy
    // La zone est un rectangle tourné : fx et fy sont presque égaux, une rotation suffit à la redresser.
    const bw = 2 * hw * fx, bh = 2 * hh * fy, cw = Math.max(8, Math.min(1600, Math.round(bw * 48 / bh)))
    const crop = new OffscreenCanvas(cw, 48).getContext('2d', { willReadFrequently: true })
    crop.imageSmoothingQuality = 'high'
    crop.translate(cw / 2, 24); crop.scale(cw / bw, 48 / bh); crop.rotate(-angle); crop.scale(iw / img.width, ih / img.height)
    crop.translate(-cx / (iw / img.width), -cy / (ih / img.height))
    crop.drawImage(img, 0, 0)
    const o = (await rec.run({ [rec.inputNames[0]]: tensor(crop, cw, 48, [0.5, 0.5, 0.5], [0.5, 0.5, 0.5]) }))[rec.outputNames[0]]
    const steps = o.dims[1], classes = o.dims[2]
    let text = '', sum = 0, kept = 0, prev = -1
    for (let s = 0; s < steps; s++) {
      let best = 0
      for (let c = 1; c < classes; c++) if (o.data[s * classes + c] > o.data[s * classes + best]) best = c
      if (best !== 0) { sum += o.data[s * classes + best]; kept++; if (best !== prev) text += chars[best] }
      prev = best
    }
    text = text.trim()
    if (text && kept && sum / kept > 0.5) words.push({ cx, cy, ux, uy, h: bh, w: bw, text })
  }
  words.shape = shape
  return words
}
// Le ticket tourné de deg (90, 180, 270) et réduit à 1600 points : un seul exemplaire en mémoire à la fois, celui de la lecture en cours.
function turn(img, deg) {
  const k = Math.min(1, 1600 / Math.max(img.width, img.height)), w = Math.round(img.width * k), h = Math.round(img.height * k), side = deg % 180
  const c = new OffscreenCanvas(side ? h : w, side ? w : h), x = c.getContext('2d')
  x.translate(c.width / 2, c.height / 2); x.rotate(deg * Math.PI / 180); x.drawImage(img, -w / 2, -h / 2, w, h)
  return c
}
// Les sens à essayer après la lecture droite, le plus probable d'abord : des lignes plus hautes que larges disent un ticket sur le côté.
// shortcut: à l'envers n'est reconnu que par l'échec de la lecture droite ; 90 et 270 ne se départagent que par essai.
const sideways = words => words.shape[1] > words.shape[0]
const turns = words => sideways(words) ? [90, 270, 180] : [180, 90, 270]
// Lit d'abord à l'endroit ; ne tourne le ticket que si rien n'en sort. Rend { lines, r, shown } : shown est ce qui a été lu, droit (à joindre).
async function readTicket(img, det, rec, chars) {
  let words = await read(img, det, rec, chars), lines = ticketLines(words), r = ticketItems(lines)
  if (r.items.length) return { lines, r, shown: img }
  for (const deg of turns(words)) {
    const t = turn(img, deg)
    words = await read(t, det, rec, chars); lines = ticketLines(words); r = ticketItems(lines)
    if (r.items.length) return { lines, r, shown: t }
  }
  return { lines: [], r, shown: img }
}
// Photo lue, jointe comme dans l'appli : réduite à 1600 points, en JPEG. Une pièce choisie à la main n'est jamais remplacée.
const piece = document.getElementById('file'), kept = document.getElementById('ticket-kept')
let ours = false // la pièce du champ vient de la lecture
if (piece) piece.addEventListener('change', () => { ours = false; kept.replaceChildren() }) // un choix de la personne (ou le retrait du champ)
async function attach(img) {
  if (!piece || piece.files.length && !ours) return
  const k = Math.min(1, 1600 / Math.max(img.width, img.height)), c = new OffscreenCanvas(Math.round(img.width * k), Math.round(img.height * k))
  c.getContext('2d').drawImage(img, 0, 0, c.width, c.height)
  const dt = new DataTransfer()
  dt.items.add(new File([await c.convertToBlob({ type: 'image/jpeg', quality: 0.8 })], 'ticket.jpg', { type: 'image/jpeg' }))
  piece.files = dt.files; ours = true
  const p = document.createElement('p'), b = document.createElement('button')
  p.className = 'help'; p.append(el.dataset.kept + ' ')
  b.type = 'button'; b.className = 'btn btn-quiet'; b.textContent = el.dataset.unkeep
  b.addEventListener('click', () => { piece.value = ''; ours = false; kept.replaceChildren(); piece.focus() })
  p.append(b); kept.replaceChildren(p)
}
let ready
const engine = () => ready ||= (async () => {
  await new Promise((ok, ko) => {
    const s = document.createElement('script')
    s.src = base + 'ort.wasm.min.js'; s.onload = ok; s.onerror = ko
    document.head.append(s)
  })
  ort.env.wasm.wasmPaths = new URL(base, location.href).href
  ort.env.wasm.numThreads = 1 // plusieurs fils demanderaient des en-têtes d'isolation que le site n'envoie pas
  const det = await ort.InferenceSession.create(base + 'det.ort'), rec = await ort.InferenceSession.create(base + 'rec.ort')
  const text = await (await fetch(base + 'chars.txt')).text()
  return { det, rec, chars: [''].concat(text.split('\n').filter((l, i, a) => i < a.length - 1 || l), ' ') }
})()
file.addEventListener('change', async () => {
  const photo = file.files[0]
  if (!photo) return
  const rows = [...document.querySelectorAll('input[name^="art-"]')].map(i => [i, document.querySelector(`input[name="artp-${i.name.slice(4)}"]`)])
  if (rows.some(([l, p]) => l.value.trim() || p.value.trim()) && !confirm(el.dataset.replace)) { file.value = ''; return }
  file.disabled = true
  status.textContent = el.dataset.reading
  try {
    const { det, rec, chars } = await engine()
    const img = await createImageBitmap(photo)
    const { lines, r, shown } = await readTicket(img, det, rec, chars)
    if (r.items.length) await attach(shown).catch(console.error) // la pièce jointe ne doit jamais faire échouer la lecture
    img.close()
    if (!r.items.length) status.textContent = el.dataset.none
    else {
      rows.forEach(([l, p], i) => { l.value = (r.items[i]?.[0] ?? '').slice(0, 60); p.value = r.items[i]?.[1] ?? '' })
      const kept = r.items.slice(0, rows.length), sum = kept.reduce((a, [, p]) => a + Math.round(p * 100), 0) / 100
      document.getElementById('amount').value = sum.toFixed(2)
      const split = document.getElementById('split')
      split.value = 'articles'
      split.dispatchEvent(new Event('change', { bubbles: true }))
      // Rien de saisi n'est remplacé : le libellé seulement s'il est vide, la date seulement si personne ne l'a choisie.
      const head = ticketHeader(lines, new Date().toLocaleDateString('sv'))
      if (what && head.shop && !what.value.trim()) { what.value = head.shop; what.dispatchEvent(new Event('input', { bubbles: true })) }
      if (date && head.date && !(picked || date.value !== date.defaultValue && date.value !== auto)) date.value = auto = head.date
      document.getElementById('amount').dispatchEvent(new Event('input', { bubbles: true })) // montant et date posés : doublon.js peut comparer
      status.textContent = el.dataset.done.replace('%d', kept.length) +
        (r.items.length > rows.length ? ' ' + el.dataset.more.replace('%d', r.items.length - rows.length) : '') +
        (r.total && Math.round(r.total * 100) !== Math.round(sum * 100) ? ' ' + el.dataset.mismatch.replace('%s', r.total).replace('%s', sum.toFixed(2)) : '')
    }
  } catch (e) {
    console.error(e)
    ready = null
    status.textContent = el.dataset.failed
  }
  file.disabled = false
  file.focus() // le champ désactivé a perdu le focus du clavier
  file.value = ''
})
})()
