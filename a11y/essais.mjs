// Rejoue dans un vrai navigateur les gestes qui ne doivent jamais perdre ni doubler une dépense : ajout, double appui,
// réseau coupé, réponse perdue, serveur en panne, deux téléphones, corbeille. Données inventées, base jetable.
//
//   node essais.mjs        (mêmes variables que check.mjs)
import { spawn, execFileSync } from 'node:child_process';
import { createRequire } from 'node:module';
import { mkdtempSync, rmSync } from 'node:fs';
import http from 'node:http';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';

const root = resolve(import.meta.dirname, '..');
const dir = mkdtempSync(join(tmpdir(), 'ardoise-essais-'));
const bin = process.env.ARDOISE_BIN || join(dir, 'ardoise');
if (!process.env.ARDOISE_BIN) execFileSync('go', ['build', '-o', bin, '.'], { cwd: root, stdio: 'inherit' });
const port = 18090;
const server = spawn(bin, ['serve', '-db', join(dir, 'essais.db'), '-addr', `127.0.0.1:${port}`, '-web-user-header', 'Remote-User'], { stdio: ['ignore', 'inherit', 'ignore'] });

// Chaque téléphone passe par son proxy, qui l'identifie comme le fait le SSO et peut tomber en panne à la demande :
// « coupe » (pas de réseau), « panne » (502), « perdue » (la dépense arrive, la réponse non).
// Il demande aussi le français, que le service worker ne demanderait pas pour les pages qu'il garde.
function telephone(user, p) {
  const t = { etat: 'ok', envois: 0, base: `http://127.0.0.1:${p}` };
  t.proxy = http.createServer((req, res) => {
    const etat = t.etat;
    if (etat === 'coupe') return req.socket.destroy();
    if (etat === 'panne') return res.writeHead(502).end('en panne');
    if (req.method === 'POST') t.envois++;
    const aval = http.request({ host: '127.0.0.1', port, path: req.url, method: req.method, headers: { ...req.headers, 'remote-user': user, 'accept-language': 'fr' } }, r => {
      if (etat === 'perdue' && req.method === 'POST') { t.etat = 'coupe'; r.resume(); return req.socket.destroy(); }
      res.writeHead(r.statusCode, r.headers);
      r.pipe(res);
    });
    aval.on('error', () => res.destroy());
    req.pipe(aval);
  }).listen(p, '127.0.0.1');
  return t;
}
const A = telephone('alix', 18091), Z = telephone('zoe', 18092);

const defauts = [];
let faits = 0;
const ok = (nom, vrai, detail = '') => { faits++; if (!vrai) { defauts.push(nom); console.error(`KO  ${nom} ${detail}`); } };
const pause = ms => new Promise(r => setTimeout(r, ms));
async function jusqu(f, ms = 8000) {
  for (const fin = Date.now() + ms; Date.now() < fin; await pause(100)) if (await f().catch(() => false)) return true;
  return false;
}

const puppeteer = createRequire(createRequire(import.meta.url).resolve('pa11y-ci/bin/pa11y-ci.js'))('puppeteer');
let browser;
try {
  if (!await jusqu(() => fetch(`http://127.0.0.1:${port}/status.php`).then(r => r.ok))) throw new Error("le serveur n'a pas démarré");
  browser = await puppeteer.launch({ args: ['--no-sandbox'] });
  // Un contexte par téléphone : chacun sa file et ses pages gardées.
  const ouvrir = async t => {
    const page = await (await browser.createBrowserContext()).newPage();
    await page.setViewport({ width: 390, height: 844, isMobile: true, hasTouch: true });
    page.on('pageerror', e => ok('erreur dans la page', false, e.message));
    page.on('dialog', d => d.accept());
    t.va = chemin => page.goto(t.base + chemin, { waitUntil: 'load' });
    t.page = page;
    t.texte = () => page.$eval('body', b => b.innerText);
    // envoie un formulaire comme la page le ferait, sans passer par ses boutons : la préparation, pas l'essai
    t.poste = (chemin, champs) => page.evaluate(async (c, f) => (await fetch(c, { method: 'POST', body: new URLSearchParams(f) })).url, chemin, champs);
    t.remplir = async champs => { for (const [nom, v] of Object.entries(champs)) await page.$eval(`form.stack [name="${nom}"]`, (e, x) => { e.value = x; e.dispatchEvent(new Event('change', { bubbles: true })); }, v); };
    t.appuie = (fois = 1) => page.evaluate(n => { const b = [...document.querySelectorAll('form.stack button')].find(x => x.textContent.trim() === 'Enregistrer'); while (n--) b.click(); }, fois);
    t.combien = libelle => page.evaluate(async l => {
      const d = new DOMParser().parseFromString(await (await fetch(`${location.pathname.match(/^\/p\/[^/]+/)[0]}?q=${encodeURIComponent(l)}`)).text(), 'text/html');
      return [...d.querySelectorAll('.row-what')].filter(x => x.textContent.includes(l)).length;
    }, libelle);
  };
  await ouvrir(A);
  await ouvrir(Z);

  await A.va('/projets');
  const P = new URL(await A.poste('/projets', { name: 'Maison' })).pathname.match(/^\/p\/[^/]+/)[0];
  await A.poste(`${P}/membres`, { id: '0', name: 'zoe', weight: '1', activated: '1' });
  await A.va(`${P}/ajouter`);
  const gens = await A.page.$$eval('select[name=payer] option', l => Object.fromEntries(l.filter(o => o.value).map(o => [o.textContent.trim(), o.value])));
  const [alix, zoe] = [gens.alix ?? Object.values(gens)[0], gens.zoe];
  ok('deux personnes', alix && zoe, JSON.stringify(gens));

  // Un ajout simple, d'un double appui.
  await A.remplir({ amount: '12,50', what: 'Pain', payer: alix });
  await A.appuie(2);
  ok('ajout : retour au projet', await jusqu(async () => A.page.url().includes(`${P}?`)), A.page.url());
  ok('ajout : une seule dépense malgré le double appui', await A.combien('Pain') === 1);
  await A.va(`${P}/soldes`);
  ok('ajout : moitié chacun', (await A.texte()).includes('6,25'));

  // La page d'ajout est gardée : elle s'ouvre et enregistre sans réseau.
  await A.va(`${P}/ajouter`);
  ok('la page se garde pour le hors ligne', await jusqu(() => A.page.evaluate(async () => !!(await navigator.serviceWorker.ready).active && !!navigator.serviceWorker.controller)));
  await A.va(P); // ouvrir le projet garde aussi ses soldes, son formulaire et la page de la file
  await jusqu(() => A.page.evaluate(async () => !!await (await caches.open('ardoise-pages')).match('/hors-ligne')));
  A.etat = 'coupe';
  await A.va(`${P}/ajouter`);
  ok('sans réseau : la page gardée le dit', await jusqu(async () => (await A.page.$eval('#hl-offline', e => e.textContent)) !== ''));
  await A.remplir({ amount: '8', what: 'Lait', payer: alix });
  await A.appuie();
  ok('sans réseau : gardée sur le téléphone', await jusqu(async () => (await A.page.$eval('#hl-saved', e => e.textContent)) !== ''));
  await A.va('/hors-ligne');
  ok('sans réseau : visible dans la file après un rechargement', await jusqu(async () => (await A.texte()).includes('Lait')));
  A.etat = 'panne';
  await A.va(P).catch(() => {});
  await pause(500);
  A.etat = 'ok';
  await A.va(P);
  ok('réseau revenu : la dépense part seule', await jusqu(async () => await A.combien('Lait') === 1));
  await A.va(P);
  await pause(800);
  ok('réseau revenu : une seule fois', await A.combien('Lait') === 1);

  // Le serveur a reçu la dépense, le téléphone n'a jamais eu la réponse : il la renvoie, elle ne se double pas.
  await A.va(`${P}/ajouter`);
  await A.remplir({ amount: '20', what: 'Essence', payer: alix });
  A.etat = 'perdue';
  A.envois = 0;
  await A.appuie();
  await jusqu(async () => (await A.page.$eval('#hl-saved', e => e.textContent)) !== '');
  A.etat = 'ok';
  await A.va(P);
  ok('réponse perdue : renvoyée', await jusqu(async () => A.envois >= 2), String(A.envois));
  await A.va('/hors-ligne');
  ok('réponse perdue : la file se vide', await jusqu(async () => await A.page.$$eval('#hl-list li', l => l.length) === 0));
  await A.va(P);
  ok('réponse perdue : une seule dépense', await A.combien('Essence') === 1, String(await A.combien('Essence')));

  // Serveur en panne au moment d'enregistrer : la saisie ne part pas avec la page d'erreur.
  await A.va(`${P}/ajouter`);
  await A.remplir({ amount: '5', what: 'Timbres', payer: alix });
  A.etat = 'panne';
  await A.appuie();
  ok('serveur en panne : gardée sur le téléphone', await jusqu(async () => (await A.page.$eval('#hl-saved', e => e.textContent)) !== ''));
  A.etat = 'ok';
  await A.va(P);
  ok('serveur revenu : elle part', await jusqu(async () => await A.combien('Timbres') === 1));

  // Deux téléphones sur la même dépense : le second n'efface pas sans le dire ce que le premier vient d'écrire.
  // Zoé doit d'abord avoir accès au projet.
  await Z.va('/projets'); // un compte existe dès sa première visite
  await A.poste(`${P}/partages`, { user: 'zoe', level: '2' });
  await A.va(P);
  const depense = await A.page.$$eval('a[href*="/d/"]', l => l.find(a => a.textContent.includes('Pain'))?.getAttribute('href'));
  await Z.va(depense);
  await A.va(depense);
  await pause(1100); // la version d'une dépense est à la seconde
  await Z.remplir({ what: 'Pain et beurre' });
  await Z.appuie();
  ok('deux téléphones : la première passe', await jusqu(async () => Z.page.url().includes('ok=')), Z.page.url());
  await A.remplir({ what: 'Pain complet' });
  await A.appuie();
  ok('deux téléphones : la seconde est prévenue', await jusqu(async () => (await A.texte()).includes('a changé pendant que tu l’avais ouverte')));
  ok('deux téléphones : rien n’est encore remplacé', await A.combien('Pain et beurre') === 1);
  await A.appuie();
  ok('deux téléphones : enregistrée en le sachant', await jusqu(async () => A.page.url().includes('ok=')), A.page.url());
  ok('deux téléphones : la version choisie reste', await A.combien('Pain complet') === 1 && await A.combien('Pain et beurre') === 0);

  // Saisie hors ligne pour quelqu'un sorti du partage entre-temps : à corriger, jamais comptée à d'autres en silence.
  await A.va(`${P}/ajouter`);
  await A.va(`${P}/ajouter`);
  A.etat = 'coupe';
  await A.remplir({ amount: '30', what: 'Cinéma', payer: alix });
  await A.appuie();
  await jusqu(async () => (await A.page.$eval('#hl-saved', e => e.textContent)) !== '');
  await fetch(`http://127.0.0.1:${port}${P}/membres`, { method: 'POST', headers: { 'Remote-User': 'alix' }, body: new URLSearchParams({ id: zoe, name: 'zoe', weight: '1', activated: '0' }) });
  A.etat = 'ok';
  await A.va('/hors-ligne');
  ok('personne sortie : la dépense attend une correction', await jusqu(async () => !!await A.page.$('a[href*="reprise="]')));
  await A.va(P);
  ok('personne sortie : rien d’enregistré', await A.combien('Cinéma') === 0);

  // Corbeille, et retour.
  await A.va(depense);
  await A.poste(`${depense}/supprimer`, {});
  await A.va(P);
  ok('corbeille : la dépense sort de la liste', await A.combien('Pain complet') === 0);
  await A.va(`${P}/corbeille`);
  ok('corbeille : elle y est', (await A.texte()).includes('Pain complet'));
} catch (e) {
  ok('essai interrompu', false, e.stack);
} finally {
  await browser?.close();
  for (const t of [A, Z]) { t.proxy.closeAllConnections(); t.proxy.close(); }
  server.kill();
  rmSync(dir, { recursive: true, force: true });
}
console.log(defauts.length ? `${defauts.length} défaut(s) sur ${faits} vérifications` : `Essais : ${faits} vérifications, aucun défaut.`);
process.exitCode = defauts.length ? 1 : 0;
