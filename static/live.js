// Pages de lecture seulement : recharge la page quand le projet a changé ailleurs, sans jamais couper une saisie.
(function () {
  var me = document.currentScript, state = me.dataset.state, typed = false;
  document.addEventListener("input", function () { typed = true; });
  function check() {
    if (document.visibilityState !== "visible" || typed || document.activeElement.matches("input, select, textarea")) return;
    fetch(me.dataset.url, { credentials: "same-origin", cache: "no-store" }).then(function (r) { return r.ok ? r.text() : state; }).then(function (v) {
      // Une session expirée rend une page de connexion : seule une valeur d'état déclenche le rechargement.
      if (/^[0-9-]+$/.test(v) && v !== state && !typed) location.reload();
    }).catch(function () {});
  }
  setInterval(check, 25000);
  // Retour sur l'onglet (téléphone déverrouillé) : on vérifie tout de suite.
  document.addEventListener("visibilitychange", check);
})();
