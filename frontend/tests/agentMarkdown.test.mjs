import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createElement } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { createServer } from 'vite';

const vite = await createServer({
  root: fileURLToPath(new URL('../', import.meta.url)),
  server: { middlewareMode: true, ws: false, watch: null },
  optimizeDeps: { noDiscovery: true },
});
after(() => vite.close());
const { AgentMarkdown } = await vite.ssrLoadModule('/src/components/agent/AgentMarkdown.tsx');
const render = text => renderToStaticMarkup(createElement(AgentMarkdown, { text, onOpenLink: assert.fail }));

test('agent replies render tables, emphasis, lists and literal shell commands', () => {
  const html = render([
    '**Status**', '',
    '| Metric | Value |', '|---|---|', '| CPU | 1% |', '',
    '- Run `htop`', '- Check RAM', '',
    '```sh', 'ls -l *.log', '```',
  ].join('\n'));
  assert.match(html, /<strong>Status<\/strong>/);
  assert.match(html, /<th>Metric<\/th>/);
  assert.match(html, /<td>1%<\/td>/);
  assert.match(html, /<li>Run <code>htop<\/code><\/li>/);
  assert.match(html, /<pre><code[^>]*>ls -l \*\.log/);
  assert.equal(html.match(/aria-label="Copy code"/g)?.length, 1);
  assert.match(html, />sh<\/span>/);
});

test('agent replies cannot load images, inject HTML or navigate directly', () => {
  const html = render([
    '![alt](https://example.org/pixel) <img src="local">',
    '<script>alert(1)</script>', '',
    '[local](file:///tmp/test) [script](javascript:alert) [web](https://example.org/)',
  ].join('\n'));
  assert.doesNotMatch(html, /<(img|script|a)\b|\bhref=/);
  assert.equal(html.match(/<button\b/g)?.length, 1);
  assert.match(html, />web<\/button>/);
});
