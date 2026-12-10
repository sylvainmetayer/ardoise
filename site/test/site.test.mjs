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
    assert.doesNotMatch(html, /<script(?![^>]*(?:\ssrc=|type="application\/ld\+json"))/); // le JSON-LD est une donnée, pas du code : la CSP ne l'exécute pas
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

const metaOf = (html, key) => new RegExp(`<meta (?:property|name)="${key}" content="([^"]*)"`).exec(html)?.[1];
const decode = (s) => s.replaceAll('&#39;', "'").replaceAll('&quot;', '"').replaceAll('&amp;', '&');

test('titre et description uniques, de bonne longueur, un seul h1, canonical', () => {
  const seen = new Set();
  for (const [lang, html] of Object.entries(page)) {
    const title = decode(/<title>(.*?)<\/title>/.exec(html)[1]);
    const desc = decode(metaOf(html, 'description'));
    assert.ok(title.length >= 20 && title.length <= 60, `${lang}: titre ${title.length} car.`);
    assert.ok(desc.length >= 70 && desc.length <= 160, `${lang}: description ${desc.length} car.`);
    for (const s of [title, desc]) { assert.ok(!seen.has(s), `${lang}: doublon`); seen.add(s); }
    assert.equal([...html.matchAll(/<h1[\s>]/g)].length, 1, `${lang}: un seul h1`);
    assert.doesNotMatch(html, /noindex/, `${lang}: ne doit pas être en noindex`);
    assert.match(html, new RegExp(`<link rel="canonical" href="https://ardoise\\.sylvain\\.dev${lang === 'fr' ? '/' : '/en/'}">`));
    assert.equal(metaOf(html, 'twitter:image'), `https://ardoise.sylvain.dev/og-${lang}.png`);
    assert.ok(metaOf(html, 'twitter:title') && metaOf(html, 'twitter:description') && metaOf(html, 'twitter:image:alt'), `${lang}: twitter`);
  }
});

test('hreflang réciproques avec x-default, et sitemap avec ses alternates', () => {
  for (const html of Object.values(page)) {
    for (const [l, u] of [['fr', '/'], ['en', '/en/'], ['x-default', '/']]) assert.match(html, new RegExp(`<link rel="alternate" hreflang="${l}" href="https://ardoise\\.sylvain\\.dev${u}">`));
  }
  const sm = readFileSync(out('sitemap.xml'), 'utf8');
  assert.equal([...sm.matchAll(/<url>/g)].length, 2);
  for (const u of ['/', '/en/']) assert.match(sm, new RegExp(`<loc>https://ardoise\\.sylvain\\.dev${u}</loc>`));
  assert.equal([...sm.matchAll(/hreflang="x-default"/g)].length, 2);
  assert.match(readFileSync(out('robots.txt'), 'utf8'), /^Sitemap: https:\/\/ardoise\.sylvain\.dev\/sitemap\.xml$/m);
  assert.match(readFileSync(out('404.html'), 'utf8'), /noindex/);
});

test('JSON-LD valide, factuel, sans note ni prix', () => {
  for (const [lang, html] of Object.entries(page)) {
    const raw = /<script type="application\/ld\+json">(.*?)<\/script>/s.exec(html)?.[1];
    assert.ok(raw, `${lang}: JSON-LD`);
    const ld = JSON.parse(raw);
    const app = ld['@graph'].find((n) => n['@type'] === 'SoftwareApplication');
    assert.ok(ld['@graph'].some((n) => n['@type'] === 'WebSite'));
    assert.equal(app.name, 'Ardoise');
    assert.equal(app.sameAs, 'https://github.com/sylvainmetayer/ardoise');
    assert.match(app.license, /agpl-3\.0/);
    assert.equal(app.url, `https://ardoise.sylvain.dev${lang === 'fr' ? '/' : '/en/'}`);
    assert.doesNotMatch(raw, /aggregateRating|review|offers|price/i);
  }
});

test('images : dimensions, chargement différé hors première vue, WebP', () => {
  for (const [lang, html] of Object.entries(page)) {
    const imgs = [...html.matchAll(/<img\b[^>]*>/g)].map((m) => m[0]);
    for (const img of imgs) {
      assert.match(img, /\swidth="\d+"/, lang);
      assert.match(img, /\sheight="\d+"/, lang);
      assert.match(img, /src="[^"]+\.webp"/, lang);
      assert.match(img, /fetchpriority="high"|loading="lazy" decoding="async"/, `${lang}: ${img}`);
    }
  }
});

test('CSS chargé par des <link>, sans @import ; styles d\'impression ; licence liée', () => {
  assert.doesNotMatch(read('src/assets/style.css'), /@import/);
  assert.match(read('src/assets/style.css'), /@media print/);
  for (const html of Object.values(page)) {
    assert.match(html, /href="\/assets\/tokens\.css"[\s\S]*href="\/assets\/base\.css"[\s\S]*href="\/assets\/style\.css"/);
    assert.match(html, /href="https:\/\/github\.com\/sylvainmetayer\/ardoise\/blob\/main\/LICENSE"/);
  }
});

test('style du texte : pas de tiret cadratin, de point médian ni de capitales espacées', () => {
  for (const html of [...Object.values(page), read('src/_data/pages.js')]) {
    assert.doesNotMatch(html, /[\u2014\u00b7\u2022]/);
    assert.doesNotMatch(html, /\b(?:[A-Z] ){3,}[A-Z]\b/);
  }
});
