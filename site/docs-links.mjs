// Rehype plugin for the links in docs markdown. The files are written to read on
// GitHub (relative paths to other .md files) or from the site root ("/docs/...").
// The build turns both into routes under the base it was built with (#304).
import { dirname, posix, relative, resolve, sep } from 'node:path';
import { fileURLToPath } from 'node:url';

const docs = fileURLToPath(new URL('./src/content/docs/', import.meta.url));
const repo = 'https://github.com/webwiebe/bugbarn/blob/main/';

export function siteHref(href, source, base) {
  if (href.startsWith('#') || href.startsWith('//') || /^[a-z][a-z0-9+.-]*:/i.test(href)) return href;
  if (href.startsWith('/')) return base + href;

  const [path, hash] = href.split('#');
  const target = relative(docs, resolve(dirname(source), path)).split(sep).join('/');
  const anchor = hash ? `#${hash}` : '';
  // A link out of docs/ names a file in the repository.
  if (target.startsWith('..')) return repo + posix.join('docs', target) + anchor;
  if (target.endsWith('.md')) return `${base}/docs/${target.slice(0, -3).toLowerCase()}/${anchor}`;
  return href;
}

export function docsLinks({ base }) {
  const prefix = base.replace(/\/$/, '');
  return (tree, file) => {
    const walk = (node) => {
      const href = node.tagName === 'a' ? node.properties?.href : undefined;
      if (typeof href === 'string') node.properties.href = siteHref(href, file.path, prefix);
      node.children?.forEach(walk);
    };
    walk(tree);
  };
}
