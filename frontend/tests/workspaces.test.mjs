// Run with node --test frontend/tests/workspaces.test.mjs
import assert from 'node:assert/strict';
import { after, test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

const vite = await createServer({
  root: fileURLToPath(new URL('../', import.meta.url)),
  configFile: false,
  server: { middlewareMode: true, hmr: false, watch: null },
  optimizeDeps: { noDiscovery: true },
});
after(() => vite.close());
const { snapshot, instantiate, loadLastSession, rememberSession } = await vite.ssrLoadModule('/src/lib/workspaces.ts');

const leaf = (id) => ({ kind: 'pane', id });
const single = (id) => ({ id, focus: id, root: leaf(id) });
const groups = [
  single('one'),
  { id: 'split', focus: 'right', root: {
    kind: 'split', id: 's', dir: 'row', children: [leaf('left'), leaf('right')], sizes: [0.4, 0.6],
  } },
];
const tabs = [
  { id: 'one', profile: { id: 'alpha', password: 'secret' } },
  { id: 'left', rdp: { id: 'beta' }, rdpSession: { password: 'secret', ticket: 'secret' } },
  { id: 'right', profile: { id: 'alpha' }, container: { runtime: 'docker', name: 'app', id: '123' } },
];
const saved = new Set(['alpha', 'beta']);
const session = snapshot('Last session', groups, tabs, 'right', saved, { session: true });

test('round trip keeps duplicate hosts, split sizes, active tab and focused pane with fresh IDs', () => {
  const layout = instantiate(JSON.parse(JSON.stringify(session)), (pane, id) => ({ id, pane }));
  assert.deepEqual(layout.tabs.map((t) => t.pane.profileId), ['alpha', 'beta', 'alpha']);
  assert.equal(layout.tabs[2].pane.container.name, 'app');
  assert.equal(layout.groups.length, 2);
  assert.deepEqual(layout.groups[1].root.sizes, [0.4, 0.6]);
  assert.equal(layout.groups[1].focus, layout.tabs[2].id);
  assert.equal(layout.active, layout.groups[1].focus);
  assert.equal(new Set(layout.tabs.map((t) => t.id)).size, 3);
  assert.notEqual(layout.active, 'right');
  assert.doesNotMatch(JSON.stringify(session), /secret/);
});

test('missing hosts collapse splits and empty groups', () => {
  const layout = instantiate(session, (pane, id) => pane.profileId === 'beta' ? { id } : undefined);
  assert.equal(layout.groups.length, 1);
  assert.deepEqual(layout.groups[0].root, leaf(layout.active));
  assert.equal(instantiate(session, () => undefined).groups.length, 0);
  assert.equal(snapshot('Last session', groups, tabs, null, new Set(), { session: true }), null);
});

test('quick connections stay out of named workspaces and never persist credentials or commands', () => {
  const quick = [
    { id: 'one', profile: { id: '', name: 'demo', host: 'example.test', port: 22, username: 'test',
      authType: 'password', keyPath: '', sftpOnly: true, password: 'secret',
      proxy: { password: 'secret', command: 'secret' }, options: { startupCommands: 'secret' } } },
    { id: 'left', stream: { kind: 'telnet', host: 'example.test', port: 23 } },
    { id: 'right', stream: { kind: 'serial', device: 'COM4', baud: 9600 } },
  ];
  assert.equal(snapshot('Named', groups, quick, null, saved), null);
  const ws = snapshot('Last session', groups, quick, null, saved, { session: true });
  assert.equal(ws.panes.one.target.sftpOnly, true);
  assert.equal(ws.panes.left.target.port, 23);
  assert.equal(ws.panes.right.target.baud, 9600);
  assert.doesNotMatch(JSON.stringify(ws), /secret/);
});

test('a late write cannot undo closing all tabs, even when the previous value was empty', async (t) => {
  const writes = [];
  let release;
  const gate = new Promise((resolve) => { release = resolve; });
  globalThis.window = { go: { main: { App: {
    GetUIState: async () => '',
    SaveUIState: async (key, value) => { writes.push([key, value]); await gate; },
  } } } };
  t.after(() => { delete globalThis.window; });
  await loadLastSession();
  const writing = rememberSession(session);
  void rememberSession({ ...session, active: 0 });
  void rememberSession(null);
  release();
  await writing;
  assert.deepEqual(writes, [['session', JSON.stringify(session)], ['session', '']]);
});
