import indexnow from './indexnow.js';
import site from './src/_data/site.json' with { type: 'json' };

// Cloudflare Pages: production on main, preview elsewhere (no analytics beacon on a preview).
if (!process.env.ELEVENTY_ENV && process.env.CF_PAGES) {
  process.env.ELEVENTY_ENV = process.env.CF_PAGES_BRANCH === 'main' ? 'production' : 'preview';
}

export default function config(eleventyConfig) {
  eleventyConfig.addPassthroughCopy('src/images');
  eleventyConfig.addPassthroughCopy('src/fonts');
  eleventyConfig.addPassthroughCopy('src/assets');
  eleventyConfig.addPassthroughCopy({ 'src/_headers': '_headers', 'src/og-fr.png': 'og-fr.png', 'src/og-en.png': 'og-en.png', 'src/favicon.svg': 'favicon.svg', 'src/favicon.ico': 'favicon.ico', 'src/apple-touch-icon.png': 'apple-touch-icon.png' });
  // JSON-LD: only facts the page already states (name, licence, repository, languages); no rating, review or price.
  eleventyConfig.addFilter('jsonld', (p, site) => JSON.stringify({
    '@context': 'https://schema.org',
    '@graph': [
      { '@type': 'WebSite', '@id': `${site.url}/#website`, name: site.name, url: `${site.url}/`, inLanguage: ['fr', 'en'] },
      { '@type': 'Person', '@id': site.author.id, name: site.author.name, url: site.author.url, sameAs: site.author.sameAs },
      {
        '@type': 'SoftwareApplication', '@id': `${site.url}/#app`, name: site.name, url: `${site.url}${p.url}`, description: p.description,
        applicationCategory: 'FinanceApplication', inLanguage: ['fr', 'en'], isAccessibleForFree: true,
        license: 'https://www.gnu.org/licenses/agpl-3.0.html', creator: { '@id': site.author.id }, sameAs: site.repo, image: `${site.url}/og-${p.lang}.png`, isPartOf: { '@id': `${site.url}/#website` },
      },
    ],
  }).replace(/</g, '\\u003c'));
  eleventyConfig.on('eleventy.after', ({ dir }) => indexnow(dir.output, site.url));
  eleventyConfig.addWatchTarget('src/assets/');
  return { dir: { input: 'src', output: '_site' }, htmlTemplateEngine: 'njk' };
}
