// Every link and asset path in the build resolves under the base it was built
// with: "/" in the web image, "/bugbarn/" on GitHub Pages (#304).
// Runs against the built site with the same SITE_BASE the build had.
import assert from 'node:assert/strict';
import { existsSync, readdirSync, readFileSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';

const dist = fileURLToPath(new URL('../dist/', import.meta.url));
const base = (process.env.SITE_BASE || '/').replace(/\/$/, '');
// The root host serves the dashboard from another app.
const servedElsewhere = base ? [] : ['/app/'];

function inBuild(path) {
  const file = join(dist, path);
  if (!existsSync(file)) return false;
  return !statSync(file).isDirectory() || existsSync(join(file, 'index.html'));
}

test(`every root-relative path resolves under ${base}/`, () => {
  const pages = readdirSync(dist, { recursive: true }).filter((f) => f.endsWith('.html'));
  // Every docs markdown file is a page, so a build that lost the docs collection
  // (#312) fails here with the count instead of passing on the landing pages.
  const docsDir = fileURLToPath(new URL('../src/content/docs/', import.meta.url));
  const docsCount = readdirSync(docsDir, { recursive: true }).filter((f) => f.endsWith('.md')).length;
  const docsPages = pages.filter((f) => f.replaceAll('\\', '/').startsWith('docs/')).length;
  assert.ok(docsPages >= docsCount, `the build has ${docsPages} docs pages for ${docsCount} docs files (${pages.length} pages in all)`);
  assert.ok(pages.length > 5, `expected the built pages, got ${pages.length}`);

  const broken = [];
  let checked = 0;
  for (const page of pages) {
    const html = readFileSync(join(dist, page), 'utf8');
    // A relative link to a markdown file is a docs link the build did not rewrite.
    for (const [, ref] of html.matchAll(/\shref="(?![a-z]+:|\/|#)([^"#]*\.md)/g)) broken.push(`${page}: ${ref} is a markdown file`);
    for (const [, ref] of html.matchAll(/\s(?:href|src)="(\/(?!\/)[^"#?]*)/g)) {
      if (servedElsewhere.includes(ref)) continue;
      checked++;
      if (ref !== base && !ref.startsWith(`${base}/`)) broken.push(`${page}: ${ref} is outside the base`);
      else if (!inBuild(ref.slice(base.length))) broken.push(`${page}: ${ref} is not in the build`);
    }
  }
  assert.ok(checked > 0, 'no paths found to check');
  assert.deepEqual(broken, []);
});
