// Mode sélection de la liste : « Tout cocher » coche ou décoche les dépenses de la page.
document.addEventListener("click", function (ev) {
  var b = ev.target.closest("[data-check-all]");
  if (!b) return;
  var boxes = b.form.querySelectorAll('input[name="id"]');
  var on = !Array.prototype.every.call(boxes, function (x) { return x.checked; });
  boxes.forEach(function (x) { x.checked = on; });
  b.setAttribute("aria-pressed", String(on)); // dit au lecteur d'écran, et à l'œil, ce que le bouton vient de faire
});
