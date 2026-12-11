import { defineConfig } from 'astro/config';
import tailwind from '@astrojs/tailwind';
import { docsLinks } from './docs-links.mjs';

// The web image serves this build at the root of bugbarn.wiebe.xyz. GitHub Pages
// serves it under /bugbarn/, so deploy-site.yml sets SITE_BASE (#304).
const base = process.env.SITE_BASE || '/';

export default defineConfig({
  site: 'https://bugbarn.wiebe.xyz',
  base,
  integrations: [tailwind()],
  markdown: { rehypePlugins: [[docsLinks, { base }]] },
  output: 'static',
});
