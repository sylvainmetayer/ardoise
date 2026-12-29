// Pages de lecture seulement : recharge la page quand le projet a changé ailleurs, sans jamais couper une saisie.
(function () {
  var me = document.currentScript, state = me.dataset.state, typed = false, stopped = false;
  document.addEventListener("input", function () { typed = true; });
  function check() {
    // Au clavier, recharger renverrait en haut de la page la personne qui la parcourt : on attend qu'elle en sorte.
    if (stopped || document.visibilityState !== "visible" || typed || document.activeElement.matches("input, select, textarea") || document.querySelector("main :focus-visible")) return;
    fetch(me.dataset.url, { credentials: "same-origin", cache: "no-store" }).then(function (r) {
      // Lien retiré ou accès perdu : on arrête, pour ne pas compter comme des essais de lien inconnu.
      if (!r.ok) { stopped = true; clearInterval(timer); }
      return r.ok ? r.text() : state;
    }).then(function (v) {
      // Une session expirée rend une page de connexion : seule une valeur d'état déclenche le rechargement.
      if (/^[0-9-]+$/.test(v) && v !== state && !typed) {
        document.cookie = "auto=1; max-age=10; path=/; samesite=lax"; // ce rechargement n'est pas une visite : les repères « Nouvelle » restent
        location.reload();
      }
    }).catch(function () {});
  }
  var timer = setInterval(check, 25000);
  // Retour sur l'onglet (téléphone déverrouillé) : on vérifie tout de suite.
  document.addEventListener("visibilitychange", check);
})();
