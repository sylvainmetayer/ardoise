// Chargé dans <head> sans defer : le mode choisi s'applique avant le premier affichage.
(function () {
  var root = document.documentElement;
  try { var m = localStorage.getItem("ardoise-mode"); if (m) root.dataset.mode = m; } catch (e) {}
  document.addEventListener("DOMContentLoaded", function () {
    document.querySelectorAll("[data-needs-js]").forEach(function (e) { e.hidden = false; });
    var buttons = document.querySelectorAll("[data-set-mode]");
    function show() { buttons.forEach(function (b) { b.setAttribute("aria-pressed", String((root.dataset.mode || "") === b.dataset.setMode)); }); }
    buttons.forEach(function (b) { b.addEventListener("click", function () {
      if (b.dataset.setMode) root.dataset.mode = b.dataset.setMode; else delete root.dataset.mode;
      try { b.dataset.setMode ? localStorage.setItem("ardoise-mode", b.dataset.setMode) : localStorage.removeItem("ardoise-mode"); } catch (e) {}
      show();
    }); });
    show();
  });
})();
