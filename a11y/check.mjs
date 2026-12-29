// Contrôle l'accessibilité des pages principales du serveur (pa11y-ci : axe et HTML_CodeSniffer, WCAG 2 AA),
// en français, en clair puis en sombre, sur le projet de démonstration (demo-seed.json, données inventées).
//
//   node check.mjs
//
// Puis relit chaque page sur un téléphone de 320 px au texte doublé : rien ne doit dépasser à droite ni à gauche.
// Construit le serveur, l'amorce comme le fait la démonstration publique (import-project, puis -demo -dev-user),
// et passe chaque page à pa11y-ci. Le navigateur est PUPPETEER_EXECUTABLE_PATH (CI : google-chrome).
import { spawn, execFileSync } from 'node:child_process';
import { createRequire } from 'node:module';
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join, resolve } from 'node:path';

if (!process.env.PUPPETEER_EXECUTABLE_PATH) {
  throw new Error('PUPPETEER_EXECUTABLE_PATH absent : chemin de Chrome ou Chromium, ex. /usr/bin/chromium-browser');
}
const root = resolve(import.meta.dirname, '..');
const dir = mkdtempSync(join(tmpdir(), 'ardoise-a11y-'));
// ARDOISE_BIN : un serveur déjà construit (poste sans Go) ; sinon il est construit ici.
const bin = process.env.ARDOISE_BIN || join(dir, 'ardoise');
const db = join(dir, 'a11y.db');
const port = 18080;
const base = `http://127.0.0.1:${port}`;

if (!process.env.ARDOISE_BIN) execFileSync('go', ['build', '-o', bin, '.'], { cwd: root, stdio: 'inherit' });
// Les dates suivent le jour du contrôle, comme à la remise à zéro de la démonstration.
const seed = JSON.parse(readFileSync(join(import.meta.dirname, 'demo-seed.json'), 'utf8'));
const shift = Math.floor(Date.now() / 1000) - seed.exported_at;
seed.exported_at += shift;
for (const bill of seed.bills) bill.timestamp += shift;
writeFileSync(join(dir, 'seed.json'), JSON.stringify(seed));
// import-project affiche l'identifiant du projet créé, qui est aussi son adresse.
const projet = `/p/${execFileSync(bin, ['import-project', '-db', db, 'demo', join(dir, 'seed.json')], { encoding: 'utf8', stdio: ['ignore', 'pipe', 'inherit'] }).trim()}`;

// Une page par route de lecture ; /compte et /projets ne dépendent pas du projet importé.
const pages = ['/projets', '/compte', '/hors-ligne', ...['', '/soldes', '/soldes/1', '/ajouter', '/d/1', '/stats', '/journal',
  '/reglages', '/corbeille', '/repetees', '/ranger', '/actual'].map(p => projet + p)];
const urls = [];
for (const path of pages) {
  urls.push(`${base}${path}`);
  // Le mode sombre se choisit dans « Affichage » (réglages) et se garde dans le navigateur.
  urls.push({
    url: `${base}${path}`,
    actions: [
      `navigate to ${base}/compte`,
      'click element button[data-set-mode="dark"]',
      `navigate to ${base}${path}`,
      'wait for element html[data-mode="dark"] to be added',
    ],
  });
}
// Le mode clair est remis avant chaque page claire : le navigateur garde le choix d'une page à l'autre.
const light = [`navigate to ${base}/compte`, 'click element button[data-set-mode="light"]'];
const config = {
  defaults: {
    standard: 'WCAG2AA',
    runners: ['axe', 'htmlcs'],
    timeout: 30000,
    concurrency: 1,
    useIncognitoBrowserContext: false,
    headers: { 'Accept-Language': 'fr' },
    chromeLaunchConfig: { args: ['--no-sandbox'] },
  },
  urls: urls.map(u => (typeof u === 'string' ? { url: u, actions: [...light, `navigate to ${u}`, 'wait for element html[data-mode="light"] to be added'] } : u)),
};
writeFileSync(join(dir, 'pa11yci.json'), JSON.stringify(config));

const server = spawn(bin, ['serve', '-db', db, '-addr', `127.0.0.1:${port}`, '-demo', '-dev-user', 'demo'], { stdio: 'inherit' });
let serverDied = false;
server.on('exit', () => { serverDied = true; });
const stop = code => {
  server.kill();
  rmSync(dir, { recursive: true, force: true });
  process.exitCode = code;
};
const pa11yCi = createRequire(import.meta.url).resolve('pa11y-ci/bin/pa11y-ci.js');
// Le serveur met un instant à écouter : on l'attend, et on échoue s'il ne répond pas (sinon pa11y-ci
// testerait un port vide, ou un autre programme sur ce port).
let up = false;
for (let i = 0; i < 50 && !serverDied && !up; i++) {
  up = await fetch(`${base}/status.php`).then(r => r.ok, () => false);
  if (!up) await new Promise(r => setTimeout(r, 200));
}
// pa11y-ci contrôle aussi bien une page d'erreur : une adresse qui ne répond pas 200 est un échec ici.
const absentes = [];
if (up) for (const path of pages) if ((await fetch(base + path)).status !== 200) absentes.push(path);
if (!up || serverDied) {
  console.error(`Le serveur n'a pas démarré sur ${base}`);
  stop(1);
} else if (absentes.length) {
  console.error(`Pages introuvables : ${absentes.join(', ')}`);
  stop(1);
} else {
  const pa11y = spawn(process.execPath, [pa11yCi, '--config', join(dir, 'pa11yci.json')], { stdio: 'inherit' });
  pa11y.on('error', err => { console.error(err); stop(1); });
  pa11y.on('exit', async code => {
    const trop = await debordements().catch(err => [err.stack]);
    if (trop.length) console.error(`Texte doublé sur 320 px, éléments hors de l'écran :\n${trop.join('\n')}`);
    stop(code || (trop.length ? 1 : 0));
  });
}

async function debordements() {
  // puppeteer vient avec pa11y : la même version pilote le même navigateur.
  const puppeteer = createRequire(pa11yCi)('puppeteer');
  const browser = await puppeteer.launch({ args: ['--no-sandbox'] });
  try {
    const page = await browser.newPage();
    await page.setViewport({ width: 320, height: 640, isMobile: true, hasTouch: true });
    await page.setExtraHTTPHeaders({ 'Accept-Language': 'fr' });
    const trop = [];
    for (const path of [...pages, `${projet}?sel=1`, ...['personnes', 'listes', 'acces', 'plafonds', 'projet'].map(p => `${projet}/reglages/${p}`)]) {
      await page.goto(base + path);
      trop.push(...await page.evaluate(() => {
        document.documentElement.style.fontSize = '200%';
        for (const d of document.querySelectorAll('details')) d.open = true;
        return [...document.querySelectorAll('body *')].filter(e => {
          const { left, right, width } = e.getBoundingClientRect();
          return width && (left < -1 || right > document.documentElement.clientWidth + 1) && !e.closest('svg');
        }).map(e => `${location.pathname}${location.search} : <${e.localName} class="${e.className}"> ${e.textContent.trim().slice(0, 40)}`);
      }));
    }
    return trop;
  } finally {
    await browser.close();
  }
}
