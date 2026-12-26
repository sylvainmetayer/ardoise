// Contrôle l'accessibilité des pages principales du serveur (pa11y-ci : axe et HTML_CodeSniffer, WCAG 2 AA),
// en français, en clair puis en sombre, sur le projet de démonstration (demo-seed.json, données inventées).
//
//   node check.mjs
//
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
// Second serveur, hors démonstration (la connexion OAuth du serveur MCP y est refusée) : la page d'accord et « Mon compte ».
const oauthBase = `http://127.0.0.1:${port + 1}`;
const db2 = join(dir, 'a11y-oauth.db');

if (!process.env.ARDOISE_BIN) execFileSync('go', ['build', '-o', bin, '.'], { cwd: root, stdio: 'inherit' });
// Les dates suivent le jour du contrôle, comme à la remise à zéro de la démonstration.
const seed = JSON.parse(readFileSync(join(import.meta.dirname, 'demo-seed.json'), 'utf8'));
const shift = Math.floor(Date.now() / 1000) - seed.exported_at;
seed.exported_at += shift;
for (const bill of seed.bills) bill.timestamp += shift;
writeFileSync(join(dir, 'seed.json'), JSON.stringify(seed));
execFileSync(bin, ['import-project', '-db', db, 'demo', join(dir, 'seed.json')], { stdio: 'inherit' });
execFileSync(bin, ['import-project', '-db', db2, 'demo', join(dir, 'seed.json')], { stdio: 'inherit' });

// Une page par route de lecture ; /p/1 est le projet importé, /compte et /projets n'en dépendent pas.
const pages = ['/projets', '/compte', '/hors-ligne', '/p/1', '/p/1/soldes', '/p/1/soldes/1', '/p/1/ajouter', '/p/1/d/1',
  '/p/1/stats', '/p/1/journal', '/p/1/reglages', '/p/1/corbeille', '/p/1/repetees'];
const urls = [];
const addPages = (origin, list) => {
  for (const path of list) {
    urls.push(`${origin}${path}`);
    // Le mode sombre se choisit dans « Affichage » (réglages) et se garde dans le navigateur.
    urls.push({
      url: `${origin}${path}`,
      actions: [
        `navigate to ${origin}/compte`,
        'click element button[data-set-mode="dark"]',
        `navigate to ${origin}${path}`,
        'wait for element html[data-mode="dark"] to be added',
      ],
    });
  }
};
addPages(base, pages);
const server = spawn(bin, ['serve', '-db', db, '-addr', `127.0.0.1:${port}`, '-demo', '-dev-user', 'demo'], { stdio: 'inherit' });
const server2 = spawn(bin, ['serve', '-db', db2, '-addr', `127.0.0.1:${port + 1}`, '-dev-user', 'demo', '-mcp-oauth', '-public-url', oauthBase], { stdio: 'inherit' });
let serverDied = false;
server.on('exit', () => { serverDied = true; });
server2.on('exit', () => { serverDied = true; });
const stop = code => {
  server.kill();
  server2.kill();
  rmSync(dir, { recursive: true, force: true });
  process.exitCode = code;
};
const pa11yCi = createRequire(import.meta.url).resolve('pa11y-ci/bin/pa11y-ci.js');
// Le serveur met un instant à écouter : on l'attend, et on échoue s'il ne répond pas (sinon pa11y-ci
// testerait un port vide, ou un autre programme sur ce port).
let up = false;
for (let i = 0; i < 50 && !serverDied && !up; i++) {
  up = await Promise.all([base, oauthBase].map(b => fetch(`${b}/status.php`).then(r => r.ok, () => false))).then(r => r.every(Boolean));
  if (!up) await new Promise(r => setTimeout(r, 200));
}
if (!up || serverDied) {
  console.error(`Le serveur n'a pas démarré sur ${base}`);
  stop(1);
} else {
  // Un client enregistré comme le fait Claude : sa page d'accord a besoin de son identifiant.
  const reg = await fetch(`${oauthBase}/api/v1/oauth/register`, {
    method: 'POST', headers: { 'content-type': 'application/json' },
    body: JSON.stringify({ client_name: 'Claude', redirect_uris: ['https://claude.ai/api/mcp/auth_callback'] }),
  }).then(r => r.json());
  const ask = new URLSearchParams({
    response_type: 'code', client_id: reg.client_id, redirect_uri: 'https://claude.ai/api/mcp/auth_callback', state: 'etat',
    code_challenge: 'E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM', code_challenge_method: 'S256', resource: `${oauthBase}/api/v1/mcp`,
  });
  addPages(oauthBase, ['/compte', `/compte/autoriser?${ask}`]);
// Le mode clair est remis avant chaque page claire : le navigateur garde le choix d'une page à l'autre.
const light = origin => [`navigate to ${origin}/compte`, 'click element button[data-set-mode="light"]'];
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
  urls: urls.map(u => (typeof u === 'string' ? { url: u, actions: [...light(new URL(u).origin), `navigate to ${u}`, 'wait for element html[data-mode="light"] to be added'] } : u)),
};
writeFileSync(join(dir, 'pa11yci.json'), JSON.stringify(config));
  const pa11y = spawn(process.execPath, [pa11yCi, '--config', join(dir, 'pa11yci.json')], { stdio: 'inherit' });
  pa11y.on('error', err => { console.error(err); stop(1); });
  pa11y.on('exit', code => stop(code ?? 1));
}
