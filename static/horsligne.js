// Saisie hors ligne, pour les comptes (jamais chargé sur une page d'invité) :
//  - enregistre le service worker (/sw.js) ;
//  - garde dans IndexedDB les dépenses saisies sans réseau, et les envoie une à une au retour du réseau ;
//  - affiche les bandeaux (copie hors ligne, dépenses en attente, session expirée) et la page de la file.
// Aucun texte n'est écrit ici : ils viennent du serveur, dans <template id="hl-texts">, déjà traduits.
(function () {
  "use strict";

  // ---- Fonctions pures --------------------------------------------------------------------------------------------

  // classify range la réponse à l'envoi d'une dépense. r décrit la réponse : { failed } si fetch a échoué, sinon
  // { type, redirected, status, path } ; probe vaut « expired », « offline » ou « online » (voir probe()), il ne sert
  // qu'à départager un échec. Résultats :
  //   sent     redirection suivie jusqu'à la page du projet : la dépense est créée (ou l'était déjà) ;
  //   invalid  le serveur refuse la saisie (4xx) : à corriger ;
  //   expired  session expirée (redirection ailleurs, réponse opaque, 401, page inattendue) : on s'arrête, on se reconnecte ;
  //   server   erreur du serveur (5xx) : on réessaiera ;
  //   network  pas de réseau : on réessaiera.
  function classify(r, basePath, probe) {
    if (r.failed) return probe === "expired" ? "expired" : "network";
    if (r.type !== "basic") return "expired";
    if (r.redirected) return r.path === basePath ? "sent" : "expired";
    if (r.status === 401) return "expired";
    if (r.status === 409) return "foreign"; // saisie par une autre personne que la session : on s'arrête, elle reste
    if (r.status === 408 || r.status === 425 || r.status === 429) return "server"; // refus passager du proxy
    if (r.status >= 500) return "server";
    if (r.status >= 400) return "invalid";
    return "expired"; // 2xx sans redirection : le formulaire répond toujours par une redirection, c'est une autre page
  }

  // summarise compte la file : les dépenses de la personne connectée (en attente, à corriger) et celles des autres.
  function summarise(items, me) {
    var s = { pending: 0, invalid: 0, foreign: 0, authors: [] };
    items.forEach(function (i) {
      if (i.user === me) s[i.status === "invalid" ? "invalid" : "pending"]++;
      else { s.foreign++; if (s.authors.indexOf(i.user) < 0) s.authors.push(i.user); }
    });
    return s;
  }

  // format remplace %d et %s, dans l'ordre, en un seul passage (une valeur qui contient « %s » reste telle quelle).
  function format(text, args) {
    var n = 0;
    return text.replace(/%[ds]/g, function () { return String(args[n++]); });
  }

  // uuid : un identifiant aléatoire, qui sert de clé de la file et d'identifiant d'idempotence côté serveur.
  function uuid() {
    var b = crypto.getRandomValues(new Uint8Array(16));
    b[6] = (b[6] & 0x0f) | 0x40;
    b[8] = (b[8] & 0x3f) | 0x80;
    var h = Array.prototype.map.call(b, function (x) { return ("0" + x.toString(16)).slice(-2); }).join("");
    return [h.slice(0, 8), h.slice(8, 12), h.slice(12, 16), h.slice(16, 20), h.slice(20)].join("-");
  }

  function fieldOf(item, name) {
    for (var i = 0; i < item.fields.length; i++) if (item.fields[i][0] === name) return item.fields[i][1];
    return "";
  }

  // Une adresse de la file n'est reprise dans un lien que si elle désigne bien une page de projet.
  function safeBase(base) { return typeof base === "string" && /^\/p\/[^/?#]+$/.test(base); }

  if (typeof globalThis.__ardoiseTest === "object") Object.assign(globalThis.__ardoiseTest, { classify: classify, summarise: summarise, format: format, uuid: uuid });

  var meta = document.querySelector('meta[name="ardoise-user"]');
  var me = meta && meta.content;
  if (!me) return;

  // ---- Textes et petits outils ------------------------------------------------------------------------------------

  var texts = {};
  var tpl = document.getElementById("hl-texts");
  if (tpl) tpl.content.querySelectorAll("[data-k]").forEach(function (e) { texts[e.dataset.k] = e.textContent; });
  function t(key) { return format(texts[key] || key, Array.prototype.slice.call(arguments, 1)); }
  function when(ms) {
    return new Date(ms).toLocaleString(document.documentElement.lang || undefined, { dateStyle: "medium", timeStyle: "short" });
  }
  function el(tag, cls, text) {
    var e = document.createElement(tag);
    if (cls) e.className = cls;
    if (text !== undefined) e.textContent = text;
    return e;
  }
  function link(label, href) { var a = el("a", "btn", label); a.href = href; return a; }

  // ---- File d'attente (IndexedDB) ---------------------------------------------------------------------------------
  // Une entrée : { id, user, action, base, fields: [[nom, valeur]…], savedAt, status: "pending" | "invalid" }.
  // Une valeur est un texte, ou le fichier joint (File : IndexedDB sait le garder tel quel).
  // La file est conservée au changement de personne, mais n'est envoyée que par celle qui l'a remplie.

  var dbp;
  function db() {
    return dbp || (dbp = new Promise(function (resolve, reject) {
      var q = indexedDB.open("ardoise-horsligne", 1);
      q.onupgradeneeded = function () { q.result.createObjectStore("queue", { keyPath: "id" }); };
      q.onsuccess = function () { resolve(q.result); };
      q.onerror = function () { reject(q.error); };
    }));
  }
  function run(mode, fn) {
    return db().then(function (d) {
      return new Promise(function (resolve, reject) {
        var tx = d.transaction("queue", mode), r = fn(tx.objectStore("queue"));
        tx.oncomplete = function () { resolve(r && r.result); };
        tx.onerror = tx.onabort = function () { reject(tx.error); };
      });
    });
  }
  var queue = {
    all: function () { return run("readonly", function (s) { return s.getAll(); }).then(function (l) { return (l || []).sort(function (a, b) { return a.savedAt - b.savedAt; }); }); },
    get: function (id) { return run("readonly", function (s) { return s.get(id); }); },
    put: function (item) { return run("readwrite", function (s) { return s.put(item); }); },
    del: function (id) { return run("readwrite", function (s) { return s.delete(id); }); },
  };

  // ---- Envoi ------------------------------------------------------------------------------------------------------

  // probe : un GET sans suivre les redirections, pour savoir pourquoi un envoi a échoué. Une session expirée mène le
  // navigateur vers le domaine de connexion (fetch échoue alors comme hors ligne) : ici la redirection se voit.
  function probe() {
    return fetch("/hors-ligne", { redirect: "manual", credentials: "same-origin", cache: "no-store" }).then(function (r) {
      if (r.type === "opaqueredirect" || r.status === 401 || r.status === 403) return "expired";
      return "online";
    }, function () { return "offline"; });
  }

  // send rejoue une dépense vers le POST du formulaire, avec la session du navigateur. Rend { outcome, url }.
  function send(item) {
    var base = new URL(item.base, location.origin).pathname;
    var body = item.fields.some(function (f) { return typeof f[1] !== "string"; }) ? new FormData() : new URLSearchParams();
    item.fields.forEach(function (f) { body.append(f[0], f[1]); });
    body.append("as", item.user); // le serveur refuse l'envoi si la session est celle de quelqu'un d'autre
    return fetch(item.action, { method: "POST", body: body, credentials: "same-origin" }).then(function (res) {
      var r = { type: res.type, redirected: res.redirected, status: res.status, path: res.type === "basic" && res.redirected ? new URL(res.url).pathname : "" };
      return { outcome: classify(r, base, ""), url: res.url };
    }, function () {
      return probe().then(function (p) { return { outcome: classify({ failed: true }, base, p) }; });
    });
  }

  var expired = false, flushing = false;

  // flush envoie les dépenses de la personne connectée, une à la fois, de la plus ancienne à la plus récente.
  function flush() {
    if (flushing || !navigator.onLine) return Promise.resolve();
    flushing = true;
    function loop(items) {
      var item = items.shift();
      if (!item) { setExpired(false); return Promise.resolve(); }
      return send(item).then(function (o) {
        if (o.outcome === "sent") return queue.del(item.id).then(function () { return loop(items); });
        if (o.outcome === "invalid") { item.status = "invalid"; return queue.put(item).then(function () { return loop(items); }); }
        if (o.outcome === "server") return loop(items); // elle reste ; une dépense que le serveur n'arrive pas à traiter ne retient pas les suivantes
        setExpired(o.outcome === "expired"); // expirée ou réseau coupé : on s'arrête, on réessaiera
      });
    }
    function go() {
      return queue.all().then(function (all) {
        return loop(all.filter(function (i) { return i.user === me && i.status === "pending"; }));
      });
    }
    // Un seul onglet à la fois ; le serveur ignore de toute façon une dépense reçue deux fois.
    var job = navigator.locks ? navigator.locks.request("ardoise-flush", { ifAvailable: true }, function (lock) { return lock ? go() : null; }) : go();
    return job.catch(function () {}).then(function () { flushing = false; return render(); });
  }

  // ---- Bandeaux ---------------------------------------------------------------------------------------------------

  // say remplace le contenu d'un bandeau sans y toucher s'il n'a pas changé : un lecteur d'écran ne répète pas.
  function say(id, text, links) {
    var e = document.getElementById(id);
    if (!e) return;
    var sig = text + "|" + (links || []).map(function (l) { return l[1]; }).join("|");
    if (e.dataset.sig === sig) return;
    e.dataset.sig = sig;
    e.textContent = text;
    (links || []).forEach(function (l) { e.appendChild(link(l[0], l[1])); });
  }

  function setExpired(on) {
    expired = on;
    say("hl-login", on ? t("expired") : "", on ? [[t("relogin"), location.pathname.replace(/\/phrase$/, "/ajouter") + location.search]] : []);
  }

  function showOffline() {
    var m = document.querySelector('meta[name="ardoise-cached"]');
    if (!m) return;
    // Page gardée : « En une phrase » a besoin du serveur, le formulaire non.
    var phrase = document.getElementById("phrase-form");
    if (phrase) phrase.hidden = true;
    say("hl-offline", t("offline", when(Number(m.content))), navigator.onLine ? [[t("refresh"), location.pathname + location.search]] : []);
  }

  function showQueue(items) {
    var s = summarise(items, me), parts = [];
    if (s.pending) parts.push(s.pending === 1 ? t("queued1") : t("queuedN", s.pending));
    if (s.invalid) parts.push(s.invalid === 1 ? t("fix1") : t("fixN", s.invalid));
    if (s.foreign) parts.push(s.foreign === 1 ? t("other1", s.authors.join(", ")) : t("otherN", s.foreign, s.authors.join(", ")));
    var onList = location.pathname === "/hors-ligne";
    say("hl-queue", parts.join(" "), parts.length && !onList ? [[t("see"), "/hors-ligne"]] : []);
  }

  // ---- Page « hors ligne » : la file, avec de quoi retirer une dépense ------------------------------------------------

  function showList(items) {
    var list = document.getElementById("hl-list");
    if (!list) return;
    var empty = document.getElementById("hl-empty");
    empty.textContent = t("empty");
    empty.hidden = items.length > 0;
    document.getElementById("hl-unavailable").hidden = location.pathname === "/hors-ligne";
    list.replaceChildren.apply(list, items.map(function (item) {
      var li = el("li", "hl-item"), mine = item.user === me, label;
      li.dataset.state = mine ? item.status : "foreign";
      if (mine) {
        label = fieldOf(item, "what");
        li.appendChild(el("span", "row-what", label));
        li.appendChild(el("span", "row-amount", fieldOf(item, "amount") + " €"));
        var meta = el("span", "row-meta");
        meta.appendChild(el("strong", "", item.status === "invalid" ? t("invalid") : t("pending")));
        meta.appendChild(document.createTextNode(", " + t("entered", when(item.savedAt))));
        li.appendChild(meta);
      } else {
        label = item.user;
        li.appendChild(el("span", "row-what", t("foreign", item.user, when(item.savedAt))));
      }
      var actions = el("div", "inline");
      if (mine && item.status === "invalid" && safeBase(item.base)) actions.appendChild(link(t("fixlink"), item.base + "/ajouter?reprise=" + encodeURIComponent(item.id)));
      var rm = el("button", "btn", t("remove"));
      rm.type = "button";
      rm.setAttribute("aria-label", t("removeNamed", label));
      rm.addEventListener("click", function () {
        if (!confirm(t("confirmRemove"))) return;
        queue.del(item.id).then(render);
      });
      actions.appendChild(rm);
      li.appendChild(actions);
      return li;
    }));
  }

  function render() {
    return queue.all().then(function (items) { showQueue(items); showList(items); showOffline(); }, function () {});
  }

  // ---- Formulaire d'ajout -----------------------------------------------------------------------------------------

  function today() {
    var d = new Date();
    return d.getFullYear() + "-" + ("0" + (d.getMonth() + 1)).slice(-2) + "-" + ("0" + d.getDate()).slice(-2);
  }

  // refill remet dans le formulaire les valeurs d'une dépense de la file.
  function refill(form, item) {
    var by = {};
    item.fields.forEach(function (f) { (by[f[0]] = by[f[0]] || []).push(f[1]); });
    Array.prototype.forEach.call(form.elements, function (e) {
      if (!e.name || e.name === "idem" || !(e.name in by) && e.type !== "checkbox") return;
      if (e.type === "file") { // le fichier de la file est remis dans le champ : il ne se perd pas à la correction
        try { var dt = new DataTransfer(); dt.items.add(by[e.name][0]); e.files = dt.files; } catch (err) { /* navigateur sans DataTransfer : à rechoisir */ }
      } else if (e.type === "checkbox") e.checked = (by[e.name] || []).indexOf(e.value) >= 0;
      else e.value = by[e.name][0];
      if (e.name === "date") e.dispatchEvent(new Event("change", { bubbles: true })); // déjà choisie : la lecture d'un ticket n'y touche plus
    });
    // Quelqu'un sorti du partage depuis n'a plus de champ : renvoyé quand même, le serveur le dit au lieu de l'oublier.
    item.fields.forEach(function (f) {
      if (!/^(for|part-\d+|artm-\d+)$/.test(f[0]) || typeof f[1] !== "string") return;
      if (Array.prototype.some.call(form.elements, function (e) { return e.name === f[0] && (e.type !== "checkbox" || e.value === f[1]); })) return;
      var gone = document.createElement("input");
      gone.type = "hidden"; gone.name = f[0]; gone.value = f[1];
      form.appendChild(gone);
    });
    var articles = form.querySelector("details.articles");
    if (articles && (by.split || [])[0] === "articles") articles.open = true;
    var more = form.querySelector("details.more");
    if (more) more.open = true;
  }

  function setupForm(form) {
    var idem = form.elements.idem, busy = false;
    // Une page venue du cache a déjà servi son identifiant : chaque saisie en prend un neuf, sauf une page rendue
    // de nouveau après un refus du serveur, qui garde celui qu'elle a reçu.
    if (!form.hasAttribute("data-posted")) idem.value = uuid();
    // Une page venue du cache porte la date de sa copie.
    var date = form.elements.date;
    if (date && document.querySelector('meta[name="ardoise-cached"]')) date.value = date.defaultValue = today();
    var again = new URLSearchParams(location.search).get("reprise");
    if (again) queue.get(again).then(function (item) {
      if (item && item.user === me) { refill(form, item); idem.value = item.id; }
    }, function () {});

    form.addEventListener("submit", function (ev) {
      ev.preventDefault();
      if (busy) return;
      busy = true;
      document.getElementById("hl-saved").textContent = "";
      delete document.getElementById("hl-saved").dataset.sig;
      var action = form.getAttribute("action");
      var item = {
        id: idem.value, user: me, action: action, base: action.replace(/\/ajouter$/, ""), savedAt: Date.now(), status: "pending",
        fields: Array.from(new FormData(form)).filter(function (f) { return typeof f[1] === "string" || f[1].size > 0; }),
      };
      // D'abord dans la file, ensuite l'envoi : une page fermée ou gelée en plein envoi ne perd rien, et le
      // serveur ignore une dépense reçue deux fois.
      queue.put(item).then(function () {
        return navigator.onLine ? send(item) : { outcome: "network" };
      }, function () { form.submit(); return null; }).then(function (o) {
        if (!o) return;
        if (o.outcome === "sent") return queue.del(item.id).catch(function () {}).then(function () { location.assign(o.url); });
        // Refus : on renvoie le formulaire tel quel, le serveur montre lui-même ce qui ne va pas.
        if (o.outcome === "invalid") return queue.del(item.id).catch(function () {}).then(function () { form.submit(); });
        // Pas de réseau, serveur en panne (mise à jour en cours), session expirée ou session d'une autre personne : la
        // dépense reste sur l'appareil. Renvoyer le formulaire à un serveur en panne la perdrait avec la page d'erreur.
        return Promise.resolve().then(function () {
          form.reset();
          idem.value = uuid();
          if (date) date.value = date.defaultValue = today();
          setExpired(o.outcome === "expired");
          say("hl-saved", t("saved"));
          document.getElementById("hl-saved").scrollIntoView({ block: "center" });
          return render();
        }).then(function () { busy = false; });
      }).catch(function () { busy = false; form.submit(); });
    });
    // Retour arrière : le navigateur ressort la page telle qu'elle était, avec un identifiant déjà servi.
    window.addEventListener("pageshow", function (ev) { if (ev.persisted) { idem.value = uuid(); busy = false; } });
  }

  // ---- Démarrage --------------------------------------------------------------------------------------------------

  // Une autre personne sur cet appareil : ses pages gardées sont jetées avant qu'on puisse les lui servir hors ligne.
  // Seule une page venue du réseau fait foi (une copie porte l'identité de celle qui l'a lue).
  try {
    if (!document.querySelector('meta[name="ardoise-cached"]') && localStorage.getItem("ardoise-user") !== me) {
      if (window.caches) caches.delete("ardoise-pages");
      localStorage.setItem("ardoise-user", me);
    }
  } catch (err) { /* stockage refusé : le worker fait le même contrôle sur les pages qu'il garde */ }
  if ("serviceWorker" in navigator) navigator.serviceWorker.register("/sw.js", { scope: "/" }).catch(function () {});
  if (!window.indexedDB) return;
  var form = document.querySelector("form[data-queue]");
  if (form) setupForm(form);
  render().then(flush);
  window.addEventListener("online", function () { showOffline(); flush(); });
  window.addEventListener("offline", showOffline);
  document.addEventListener("visibilitychange", function () { if (document.visibilityState === "visible") flush(); });
})();
