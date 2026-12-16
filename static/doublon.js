// Prévient, sans jamais empêcher d'enregistrer (#64), quand une dépense du même montant existe déjà à un jour près.
// Sans réseau, ou en cas d'erreur, rien ne s'affiche : la saisie et la file hors ligne ne dépendent pas de cette réponse.
(() => {
const url = document.currentScript.dataset.url, amount = document.getElementById('amount'), date = document.getElementById('date'), out = document.getElementById('doublon')
if (!amount || !date || !out) return
let timer, seq = 0
function check() {
  const n = ++seq
  if (!amount.value.trim() || !date.value) { out.replaceChildren(); return }
  fetch(url + '?' + new URLSearchParams({ amount: amount.value, date: date.value }), { credentials: 'same-origin' })
    .then(r => r.status === 200 && !r.redirected && /^text\/plain/.test(r.headers.get('Content-Type')) ? r.text() : '') // pas la page de connexion d'une session expirée
    .catch(() => '')
    .then(t => {
      if (n !== seq) return // une réponse plus ancienne que la dernière saisie
      if (!t) return out.replaceChildren()
      const p = document.createElement('p'); p.className = 'notice notice-ok'; p.textContent = t; out.replaceChildren(p)
    })
}
for (const e of [amount, date]) for (const ev of ['input', 'change']) e.addEventListener(ev, () => { clearTimeout(timer); timer = setTimeout(check, 400) })
check()
})()
