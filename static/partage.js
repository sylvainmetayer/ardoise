// Bouton « Partager le bilan » : le menu de partage du système s'il existe, sinon la copie dans le presse-papiers.
// L'appel part directement du clic : Safari refuse un partage lancé après une attente.
(function () {
  var b = document.querySelector("[data-share]"), out = document.getElementById("share-status");
  if (!b || !out) return;
  // Vider puis réécrire : un même message répété est annoncé de nouveau aux lecteurs d'écran.
  function say(m) { out.textContent = ""; setTimeout(function () { out.textContent = m; }, 50); }
  function failed() { say(b.dataset.failed); }
  b.addEventListener("click", function () {
    var text = b.dataset.share;
    try {
      if (navigator.share) {
        // Fermer le menu sans choisir n'est pas une erreur.
        navigator.share({ text: text }).catch(function (e) { if (!e || e.name !== "AbortError") failed(); });
      } else if (navigator.clipboard) {
        navigator.clipboard.writeText(text).then(function () { say(b.dataset.copied); }, failed);
      } else failed();
    } catch (e) { failed(); }
  });
})();
