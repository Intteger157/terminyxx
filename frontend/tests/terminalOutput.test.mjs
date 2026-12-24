import assert from 'node:assert/strict';
import { test } from 'node:test';
import { openTerminalOutput } from '../src/lib/terminalOutput.ts';

test('waits for the ready marker and acknowledges only parsed UTF-8 bytes', async (t) => {
  const saved = globalThis.WebSocket;
  t.after(() => { globalThis.WebSocket = saved; });
  let socket;
  const acks = [];
  globalThis.WebSocket = class {
    static OPEN = 1;
    readyState = 1;
    constructor() { socket = this; }
    send(data) { acks.push(...data); }
    close() { this.readyState = 3; }
  };
  const writes = [];
  const channel = openTerminalOutput(async () => 'local', (text, done, generation) => writes.push({ text, done, generation }));
  t.after(channel.close);
  let ready = false;
  channel.ready.then(() => { ready = true; });
  await new Promise((resolve) => setImmediate(resolve));
  assert.equal(ready, false);
  assert.equal(socket.binaryType, 'arraybuffer');
  socket.onmessage({ data: 'ready:42' });
  await channel.ready;
  const emit = (s) => socket.onmessage({ data: new TextEncoder().encode(s).buffer });
  emit('я'.repeat(32767));
  emit('✓');
  assert.equal(writes[0].done, undefined);
  assert.equal(writes[1].text, '✓');
  assert.equal(writes[1].generation, 42);
  assert.deepEqual(acks, []);
  writes[1].done();
  assert.deepEqual(acks, [1]);
  emit('a'.repeat(65535));
  channel.close();
  writes[2].done();
  emit('stale');
  assert.deepEqual(acks, [1]);
  assert.equal(writes.length, 3);
});

test('an output socket cannot change its generation after startup', async (t) => {
  const saved = globalThis.WebSocket;
  t.after(() => { globalThis.WebSocket = saved; });
  let socket;
  globalThis.WebSocket = class {
    constructor() { socket = this; }
    close() {}
  };
  for (const marker of ['ready', 'ready:7', 'ready:invalid']) {
    const channel = openTerminalOutput(async () => 'local', assert.fail);
    await new Promise(resolve => setImmediate(resolve));
    socket.onmessage({ data: marker });
    await channel.ready;
    socket.onmessage({ data: 'ready:9' });
    socket.onmessage({ data: new ArrayBuffer(16) });
    channel.close();
  }
});

test('missing or slow WebSocket setup releases shell startup for Wails fallback', async (t) => {
  const failed = openTerminalOutput(async () => { throw new Error('unavailable'); }, assert.fail);
  await failed.ready;
  t.mock.timers.enable({ apis: ['setTimeout'] });
  const slow = openTerminalOutput(() => new Promise(() => {}), assert.fail);
  t.mock.timers.tick(1500);
  await slow.ready;
});
