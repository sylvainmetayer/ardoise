// Run after `eleventy` (npm test does both): reads the built _site/.
import { test } from 'node:test';
import assert from 'node:assert/strict';
import { existsSync, readFileSync } from 'node:fs';
import { dirname, join } from 'node:path';
import { fileURLToPath } from 'node:url';

const root = join(dirname(fileURLToPath(import.meta.url)), '..');
const out = (p) => join(root, '_site', p);
const page = { fr: readFileSync(out('index.html'), 'utf8'), en: readFileSync(out('en/index.html'), 'utf8') };
const read = (f) => readFileSync(join(root, f), 'utf8');

test('les deux pages existent, avec le bon lang et leur hreflang croisé', () => {
  assert.match(page.fr, /<html lang="fr">/);
  assert.match(page.en, /<html lang="en">/);
  assert.match(page.fr, /<link rel="alternate" hreflang="en" href="https:\/\/ardoise\.sylvain\.dev\/en\/">/);
  assert.match(page.en, /<link rel="alternate" hreflang="fr" href="https:\/\/ardoise\.sylvain\.dev\/">/);
  for (const f of ['404.html', 'robots.txt', 'sitemap.xml', '_headers', 'favicon.svg']) assert.ok(existsSync(out(f)), f);
});

test('aucun lien interne ni ressource cassés', () => {
  for (const [lang, html] of Object.entries(page)) {
    const ids = new Set([...html.matchAll(/\sid="([^"]+)"/g)].map((m) => m[1]));
    for (const [, url] of html.matchAll(/(?:href|src|srcset)="([^"]+)"/g)) {
      if (/^(https?:|mailto:)/.test(url)) continue;
      const [path, hash] = url.split(' ')[0].split('#');
      if (path) {
        const file = out(path.endsWith('/') ? `${path}index.html` : path);
        assert.ok(existsSync(file), `${lang}: ${url} introuvable`);
      }
      if (hash !== undefined && !path) assert.ok(ids.has(hash), `${lang}: ancre #${hash} introuvable`);
    }
  }
  for (const f of ['tokens.css', 'base.css']) assert.ok(existsSync(out(`assets/${f}`)), f);
  for (const [, url] of read('src/assets/tokens.css').matchAll(/url\("([^"]+)"\)/g)) assert.ok(existsSync(out(url)), url);
});

test('aucune image sans alt', () => {
  for (const [lang, html] of Object.entries(page)) {
    const imgs = [...html.matchAll(/<img\b[^>]*>/g)].map((m) => m[0]);
    assert.ok(imgs.length > 0, `${lang}: aucune image`);
    for (const img of imgs) assert.match(img, /\salt="[^"]{20,}"/, `${lang}: alt manquant ou vide dans ${img}`);
  }
});

test('le même nombre de sections dans les deux langues', () => {
  const count = (h) => [...h.matchAll(/<section\b/g)].length;
  assert.equal(count(page.fr), count(page.en));
  assert.ok(count(page.fr) >= 6);
});

test('Node: wrangler.toml, mise.toml et .node-version portent la même version', () => {
  const wrangler = /^NODE_VERSION\s*=\s*"([^"]+)"/m.exec(read('wrangler.toml'))?.[1];
  assert.equal(/^node\s*=\s*"([^"]+)"/m.exec(read('mise.toml'))?.[1], wrangler);
  assert.equal(read('.node-version').trim(), wrangler);
});

test('balise analytics seulement avec un jeton, pas de script en ligne', () => {
  const token = JSON.parse(read('src/_data/site.json')).beaconToken;
  for (const html of Object.values(page)) {
    assert.equal(/cloudflareinsights/.test(html), Boolean(token));
    assert.doesNotMatch(html, /<script(?![^>]*\ssrc=)/);
    assert.doesNotMatch(html, /\sstyle="/);
  }
});

test('balises Open Graph et Twitter dans les deux langues, fichiers og présents', () => {
  const meta = (html, key) => new RegExp(`<meta (?:property|name)="${key}" content="([^"]+)"`).exec(html)?.[1];
  for (const [lang, html] of Object.entries(page)) {
    for (const k of ['og:title', 'og:description', 'og:url', 'og:locale', 'og:image', 'og:image:alt']) assert.ok(meta(html, k), `${lang}: ${k}`);
    assert.equal(meta(html, 'og:image'), `https://ardoise.sylvain.dev/og-${lang}.png`);
    assert.equal(meta(html, 'og:image:width'), '1200');
    assert.equal(meta(html, 'og:image:height'), '630');
    assert.equal(meta(html, 'twitter:card'), 'summary_large_image');
    assert.equal(meta(html, 'og:locale'), lang === 'fr' ? 'fr_FR' : 'en_GB');
    assert.ok(existsSync(out(`og-${lang}.png`)), `og-${lang}.png`);
  }
  assert.ok(existsSync(join(root, 'og/render.sh')));
});

test('le lien du code de MoneyBuster est dans les deux pages', () => {
  for (const html of Object.values(page)) assert.match(html, /href="https:\/\/gitlab\.com\/eneiluj\/moneybuster"/);
});
