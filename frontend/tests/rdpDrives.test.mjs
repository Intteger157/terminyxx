import assert from 'node:assert/strict';
import { test } from 'node:test';
import { fileURLToPath } from 'node:url';
import { createServer } from 'vite';

test('drive timeout and recovery log metadata without paths or arbitrary operations', async (t) => {
  const vite = await createServer({
    root: fileURLToPath(new URL('../', import.meta.url)),
    configFile: false,
    server: { middlewareMode: true, hmr: false, ws: false, watch: null },
    optimizeDeps: { noDiscovery: true },
  });
  t.after(() => vite.close());
  const { DriveChannel } = await vite.ssrLoadModule('/src/lib/rdpDrives.ts');
  let tick;
  let socket;
  let now = 0;
  const logs = [];
  t.mock.method(console, 'warn', (...args) => logs.push(args.join(' ')));
  t.mock.method(performance, 'now', () => now);
  const oldWindow = globalThis.window;
  const oldSocket = globalThis.WebSocket;
  t.after(() => {
    globalThis.window = oldWindow;
    globalThis.WebSocket = oldSocket;
  });
  globalThis.window = { setInterval(fn) { tick = fn; }, clearInterval() {} };
  globalThis.WebSocket = class {
    static OPEN = 1;
    static CLOSING = 2;
    readyState = 1;
    bufferedAmount = 0;
    constructor() { socket = this; }
    send() {}
    close() {}
  };
  const channel = new DriveChannel('', () => {}, () => {}, () => {});
  channel.handle({ id: 7, op: 'rename', path: 'private-marker', to: 'private-marker' });
  channel.handle({ id: 8, op: 'private-marker' });
  now = 4000;
  tick();
  const header = new TextEncoder().encode(JSON.stringify({ id: 7, status: 0 }));
  const frame = new Uint8Array(4 + header.length);
  new DataView(frame.buffer).setUint32(0, header.length, true);
  frame.set(header, 4);
  socket.onmessage({ data: frame.buffer });
  channel.close();
  assert.equal(logs.length, 3);
  assert.match(logs[0], /request 7 .*rename.*unanswered for 4000 ms/);
  assert.match(logs[1], /unknown/);
  assert.match(logs[2], /answered after 4000 ms/);
  assert.doesNotMatch(logs.join(' '), /private-marker/);
});
