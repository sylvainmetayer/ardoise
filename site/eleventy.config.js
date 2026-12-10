// Cloudflare Pages: production on main, preview elsewhere (no analytics beacon on a preview).
if (!process.env.ELEVENTY_ENV && process.env.CF_PAGES) {
  process.env.ELEVENTY_ENV = process.env.CF_PAGES_BRANCH === 'main' ? 'production' : 'preview';
}

export default function config(eleventyConfig) {
  eleventyConfig.addPassthroughCopy('src/images');
  eleventyConfig.addPassthroughCopy('src/fonts');
  eleventyConfig.addPassthroughCopy('src/assets');
  eleventyConfig.addPassthroughCopy({ 'src/_headers': '_headers', 'src/og-fr.png': 'og-fr.png', 'src/og-en.png': 'og-en.png', 'src/favicon.svg': 'favicon.svg' });
  eleventyConfig.addWatchTarget('src/assets/');
  return { dir: { input: 'src', output: '_site' }, htmlTemplateEngine: 'njk' };
}
