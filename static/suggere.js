// Nouvelle dépense : pour un libellé déjà saisi dans ce projet, reprend la catégorie de la dernière fois.
// Jamais après un choix fait à la main, et la ligne sous le libellé dit ce qui a été repris.
(function () {
  var what = document.getElementById("what"), cat = document.getElementById("cat"), out = document.getElementById("what-hint");
  // ?reprise= : le formulaire est rempli depuis la file hors ligne, rien n'est à deviner.
  if (!what || !cat || !out || !what.dataset.hints || /[?&]reprise=/.test(location.search)) return;
  var hints = JSON.parse(what.dataset.hints), touched = false, cat0 = cat.value;
  cat.addEventListener("change", function () { touched = true; out.textContent = ""; });
  // Formulaire vidé après un enregistrement hors ligne : on repart de zéro.
  what.form.addEventListener("reset", function () { touched = false; out.textContent = ""; });
  what.addEventListener("change", function () {
    if (touched) return;
    var key = what.value.trim().toLowerCase(), id = Object.prototype.hasOwnProperty.call(hints, key) ? String(hints[key]) : "";
    var opt = id && [].filter.call(cat.options, function (o) { return o.value === id; })[0];
    // Un libellé corrigé ne garde pas la catégorie reprise pour le précédent.
    cat.value = opt ? id : cat0;
    out.textContent = opt && id !== cat0 ? out.dataset.text + " " + opt.textContent : "";
  });
})();
