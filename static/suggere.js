// Nouvelle dépense : pour un libellé déjà saisi dans ce projet, reprend la catégorie de la dernière fois.
// Jamais après un choix fait à la main, et la ligne sous le libellé dit ce qui a été repris.
(function () {
  var what = document.getElementById("what"), cat = document.getElementById("cat"), out = document.getElementById("what-hint");
  // ?reprise= : le formulaire est rempli depuis la file hors ligne, rien n'est à deviner.
  if (!what || !cat || !out || !what.dataset.hints || /[?&]reprise=/.test(location.search)) return;
  // Sans casse ni accents : « Café » tapé avec un accent combiné ou sans accent retrouve le même libellé.
  function norm(v) { return v.trim().toLowerCase().normalize("NFD").replace(/[\u0300-\u036f]/g, ""); }
  var hints = new Map(), touched = false;
  // La catégorie déjà devinée par la phrase ne survit pas à un libellé corrigé ; celle d'une dépense dupliquée, si.
  var cat0 = out.textContent ? "0" : cat.value;
  // Du plus récent au plus ancien : le premier vu l'emporte.
  // Une page gardée hors ligne avant ce format porte encore un objet {libellé: catégorie}.
  var raw = JSON.parse(what.dataset.hints);
  (Array.isArray(raw) ? raw : Object.entries(raw)).forEach(function (h) { var k = norm(h[0]); if (!hints.has(k)) hints.set(k, String(h[1])); });
  cat.addEventListener("change", function () { touched = true; out.textContent = ""; });
  // Formulaire vidé après un enregistrement hors ligne : on repart de zéro.
  what.form.addEventListener("reset", function () { touched = false; out.textContent = ""; });
  what.addEventListener("change", function () {
    if (touched) return;
    var id = hints.get(norm(what.value)) || "";
    var opt = id && [].filter.call(cat.options, function (o) { return o.value === id; })[0];
    // Un libellé corrigé ne garde pas la catégorie reprise pour le précédent.
    cat.value = opt ? id : cat0;
    out.textContent = opt && id !== cat0 ? out.dataset.text + " " + opt.textContent : "";
  });
})();
