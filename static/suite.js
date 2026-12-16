// Liste des dépenses : la page suivante s'ajoute toute seule en bas de la liste. Sans script, ou si la lecture échoue,
// « Plus anciennes » reste un lien ordinaire. En mode sélection il faut appuyer : le formulaire est sous la liste.
(function () {
  var list = document.getElementById("liste"), more = document.querySelector("a[data-suite]"), say = document.getElementById("suite-etat");
  if (!list || !more || !window.IntersectionObserver) return;
  var pages = 0, busy = false, auto = more.dataset.suite === "auto", timer;
  var key = function (li) { var x = li.querySelector("a[href], input[name=id]"); return x.value || x.getAttribute("href"); };

  function add(doc) {
    var next = doc.getElementById("liste"), seen = {}, first = null;
    if (!next) throw new Error("pas de liste"); // une page de connexion, par exemple
    list.querySelectorAll("li").forEach(function (li) { seen[key(li)] = true; });
    next.querySelectorAll("h2").forEach(function (day) {
      // Une dépense ajoutée entre-temps décale les pages : celles qui sont déjà là ne reviennent pas.
      // shortcut: une suppression les décale dans l'autre sens et peut en cacher une, jusqu'au rechargement par live.js (25 s) ; paginer par date si cela gêne
      var rows = Array.prototype.filter.call(day.nextElementSibling.children, function (li) { return !seen[key(li)]; });
      if (!rows.length) return;
      first = first || rows[0];
      var days = list.querySelectorAll("h2"), last = days[days.length - 1], ul = last.nextElementSibling;
      if (last.textContent !== day.textContent) { // sinon, la même journée continue
        ul = day.nextElementSibling;
        ul.textContent = "";
        list.append(day, ul);
      }
      ul.append.apply(ul, rows);
    });
    var link = doc.querySelector("a[data-suite]");
    if (link) more.href = link.href;
    else {
      if (document.activeElement === more) (first || list.lastElementChild.lastElementChild).querySelector("a, input").focus();
      more.remove();
      more = null;
    }
  }
  function load() {
    if (busy || !more) return Promise.resolve();
    busy = true;
    say.textContent = say.dataset.loading;
    return fetch(more.href, { credentials: "same-origin" }).then(function (r) {
      if (!r.ok) throw new Error(r.status);
      return r.text();
    }).then(function (html) {
      add(new DOMParser().parseFromString(html, "text/html"));
      pages++;
      say.textContent = "";
    }).catch(function () {
      auto = false; // pas d'essais en boucle : le lien reste, à la personne d'appuyer
      say.textContent = say.dataset.failed;
    }).then(function () { busy = false; save(); watch(); });
  }

  // Retour depuis une dépense, ou page rechargée par live.js : mêmes pages, même hauteur.
  // Pas pendant qu'on y revient : un départ au milieu garderait une position incomplète.
  function save() { if (!back) history.replaceState({ pages: pages, y: window.scrollY }, ""); }
  var back = history.state && history.state.pages ? history.state : null;
  function restore() {
    if (back && more && pages < back.pages && !say.textContent) return load().then(restore);
    if (back) { window.scrollTo(0, back.y); history.scrollRestoration = "auto"; }
    back = null;
    window.addEventListener("scroll", function () { clearTimeout(timer); timer = setTimeout(save, 200); }, { passive: true });
    watch();
  }

  var eye = new IntersectionObserver(function (es) { if (es[es.length - 1].isIntersecting) load(); }, { rootMargin: "0px 0px 800px 0px" });
  function watch() { // observé de nouveau après chaque ajout : le lien peut être resté à portée
    eye.disconnect();
    if (auto && more && !back) eye.observe(more);
  }
  more.addEventListener("click", function (ev) {
    if (ev.ctrlKey || ev.metaKey || ev.shiftKey || ev.button) return;
    ev.preventDefault();
    load();
  });
  if (back) history.scrollRestoration = "manual";
  restore();
})();
