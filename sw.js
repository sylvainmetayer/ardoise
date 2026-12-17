// Service worker d'Ardoise, servi à la racine (/sw.js) pour couvrir tout le site. Le serveur place devant ce fichier
// deux constantes : VERSION (empreinte de static/ et de ce fichier) et FILES (les fichiers statiques à garder).
//
// Ce qui est gardé :
//  - les fichiers statiques, dans un cache nommé d'après VERSION (l'ancien est jeté à l'activation) ;
//  - la page HTML des lectures réussies de /projets, /p/<projet>, /p/<projet>/soldes, /p/<projet>/ajouter et /hors-ligne,
//    sans paramètre d'adresse (une recherche, un filtre, une page ne sont pas gardés) ; réseau d'abord, copie en repli.
// Ce qui ne l'est jamais : l'API (/ocs/, /index.php/, /remote.php, /status.php), les pages d'invité (/i/<jeton>/…, le
// jeton est un secret), les exports, /compte, toute réponse qui n'est pas un 200 « basic » sans redirection et contenant
// l'identité de la page (une redirection vers le SSO ou une page de connexion ne remplace jamais une copie), et tout
// ce qui n'est pas un GET. Pour toutes ces adresses, ce fichier ne répond pas : le navigateur fait comme sans lui.
"use strict";

const STATIC = "ardoise-static-" + VERSION;
const PAGES = "ardoise-pages";
const USER_KEY = "/_ardoise/user"; // fausse adresse : la personne dont les pages sont gardées
const SHELL = "/hors-ligne";
const KEPT = ["Content-Security-Policy", "Referrer-Policy", "X-Content-Type-Options"];

// Fonctions pures, sans accès au réseau ni au cache.

// pageKey : l'adresse sous laquelle une page se garde, ou null si elle ne doit jamais l'être.
function pageKey(pathname) {
  if (pathname === "/projets" || pathname === SHELL) return pathname;
  return /^\/p\/[^/]+(\/soldes|\/ajouter)?$/.test(pathname) ? pathname : null;
}

// cacheableSearch : seules les adresses nues, ou avec le message ?ok=, se gardent.
function cacheableSearch(search) {
  const q = new URLSearchParams(search);
  q.delete("ok");
  return q.toString() === "";
}

// userOf : l'identité écrite dans la page par le serveur, telle quelle (échappée de la même façon à chaque fois).
function userOf(html) {
  const m = /<meta name="ardoise-user" content="([^"]*)"/.exec(html);
  return m ? m[1] : null;
}

// markCached : ajoute à la page la date de sa copie, que static/horsligne.js lit pour afficher le bandeau.
function markCached(html, savedAt) {
  return html.replace("</head>", '<meta name="ardoise-cached" content="' + (Number(savedAt) || 0) + '"></head>');
}

self.addEventListener("install", (event) => {
  // cache: "reload" : sans lui, le cache HTTP (une heure) pourrait fournir de vieux fichiers sous la nouvelle version.
  // Un seul échec (session expirée, réseau coupé) fait échouer l'installation : l'ancien worker reste en place.
  event.waitUntil(
    caches.open(STATIC)
      .then((cache) => cache.addAll(FILES.map((f) => new Request(f, { cache: "reload" }))))
      .then(() => self.skipWaiting())
  );
});

self.addEventListener("activate", (event) => {
  event.waitUntil(
    caches.keys()
      .then((names) => Promise.all(names.filter((n) => n.startsWith("ardoise-static-") && n !== STATIC).map((n) => caches.delete(n))))
      .then(() => self.clients.claim())
  );
});

self.addEventListener("fetch", (event) => {
  const req = event.request;
  const url = new URL(req.url);
  if (req.method !== "GET" || url.origin !== self.location.origin) return;
  // Moteur et modèles de lecture de ticket (16 Mo) : laissés au cache du navigateur, pas recopiés à chaque version.
  if (url.pathname.startsWith("/static/ocr/")) return;
  if (url.pathname.startsWith("/static/")) {
    if (!url.pathname.endsWith("/")) event.respondWith(staticFirst(req));
    return;
  }
  if (req.mode !== "navigate") return;
  // « / » redirige : hors ligne, on retombe sur la liste des projets gardée.
  const key = url.pathname === "/" ? "/projets" : pageKey(url.pathname);
  if (key !== null) event.respondWith(pageNetworkFirst(event, req, url, key));
});

async function staticFirst(req) {
  const cache = await caches.open(STATIC);
  const hit = await cache.match(req);
  if (hit) return hit;
  let res;
  try {
    res = await fetch(req);
  } catch (err) {
    // Hors ligne, une page gardée avant la mise à jour appelle les fichiers sous leur ancienne empreinte : le fichier actuel vaut mieux que rien.
    const other = await cache.match(req, { ignoreSearch: true });
    if (other) return other;
    throw err;
  }
  if (res.status === 200 && res.type === "basic") await cache.put(req, res.clone());
  return res;
}

async function pageNetworkFirst(event, req, url, key) {
  let res;
  try {
    res = await fetch(req);
  } catch (err) {
    return (await fromCache(key)) || Response.error();
  }
  // Une redirection (opaqueredirect pour une navigation) repart telle quelle : c'est le chemin vers la connexion.
  if (url.pathname !== "/" && res.status === 200 && res.type === "basic" && !res.redirected) {
    if (url.searchParams.has("ok") && cacheableSearch(url.search)) {
      // Après une saisie, la page d'arrivée porte un message : on garde la page nue, relue à part.
      const bare = new URL(url);
      bare.searchParams.delete("ok");
      event.waitUntil(refresh(bare.pathname + bare.search));
    } else if (cacheableSearch(url.search)) {
      const copy = res.clone();
      event.waitUntil(remember(key, copy).then((kept) => (kept ? prefetch(key) : null)));
    }
  }
  return res;
}

async function fromCache(key) {
  const cache = await caches.open(PAGES);
  let hit = await cache.match(key);
  let shell = false;
  if (!hit && key !== SHELL) {
    hit = await cache.match(SHELL); // page absente : la page « hors ligne » explique et liste la file
    shell = true;
  }
  if (!hit) return null;
  const html = await hit.text();
  const savedAt = hit.headers.get("X-Ardoise-Saved");
  const page = shell || key === SHELL ? html : markCached(html, savedAt);
  // La copie garde les en-têtes de sécurité de la page d'origine (CSP, interdiction d'encadrement).
  const headers = { "Content-Type": "text/html; charset=utf-8" };
  KEPT.forEach((h) => { if (hit.headers.get(h)) headers[h] = hit.headers.get(h); });
  return new Response(page, { headers });
}

// remember garde la page, après avoir jeté toutes les copies si la personne a changé.
async function remember(key, res) {
  const html = await res.text();
  const user = userOf(html);
  if (user === null) return false; // pas une page d'Ardoise connectée (page de connexion, portail captif…)
  const cache = await caches.open(PAGES);
  const prev = await cache.match(USER_KEY);
  if (prev && (await prev.text()) !== user) {
    for (const k of await cache.keys()) await cache.delete(k);
  }
  await cache.put(USER_KEY, new Response(user));
  const headers = { "Content-Type": "text/html; charset=utf-8", "X-Ardoise-Saved": String(Date.now()) };
  KEPT.forEach((h) => { if (res.headers.get(h)) headers[h] = res.headers.get(h); });
  await cache.put(key, new Response(html, { headers }));
  return true;
}

async function refresh(path) {
  try {
    const res = await fetch(path, { credentials: "same-origin", cache: "no-store" });
    if (res.status === 200 && res.type === "basic" && !res.redirected) await remember(new URL(path, self.location.origin).pathname, res);
  } catch (err) { /* hors ligne : la copie précédente reste */ }
}

// prefetch : après une lecture de la liste des projets ou d'un projet, on garde aussi ce dont le hors ligne a besoin :
// la page « hors ligne » et, pour un projet, ses soldes et son formulaire d'ajout.
async function prefetch(key) {
  const project = /^\/p\/[^/]+$/.test(key);
  if (!project && key !== "/projets") return;
  const more = project ? [key + "/soldes", key + "/ajouter"] : [];
  await Promise.all(more.concat(SHELL).map(refresh));
}
