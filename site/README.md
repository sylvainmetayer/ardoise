# Site d'Ardoise

Page de présentation statique (Eleventy 3), en français (`/`) et en anglais (`/en/`), pour https://ardoise.sylvain.dev.

- Lancer : `npm install && npm start` (ou `mise run dev`).
- Construire : `npm run build`, résultat dans `_site/`. Tester : `npm test` (construit, puis `node --test`).
- Publier : Cloudflare Pages, commande `npm run build`, sortie `_site` (`wrangler.toml`). La version de Node est dans `wrangler.toml`, `mise.toml` et `.node-version` (le test vérifie qu'elles concordent).
- Statistiques : renseigner `beaconToken` dans `src/_data/site.json` après le `tofu apply` ; la balise n'est émise qu'en production.
- Textes : `src/_data/pages.js` (une entrée par langue). Captures : `src/images/` (données d'exemple inventées).
- Image de partage (`src/og-fr.png`, `src/og-en.png`, 1200x630) : sources dans `og/` ; `og/render.sh` les refait avec Firefox headless et Python (les deux doivent être installés).
