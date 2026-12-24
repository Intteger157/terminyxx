import assert from 'node:assert/strict';
import { test } from 'node:test';
import xterm from '@xterm/xterm';
import { filterModels, enqueueMessage, recoverMessage, contextUsage, parseAgentCommand, claudeMCPCommand, clientConfig, defaultAccess, eligible, hasTools, interactiveScreen, registerScreen, snapshot } from '../src/lib/mcp.ts';

const plain = { reset() {}, process: text => text };

test('commands default to off and can be enabled independently of terminal reads', () => {
  assert.deepEqual(defaultAccess, { read: 'ask', commands: 'off', showCommands: false });
  assert.equal(hasTools({ read: 'off', commands: 'off', showCommands: true }), false);
  assert.ok(hasTools(defaultAccess));
  assert.equal(hasTools({ read: 'off', commands: 'off' }), false);
  for (const commands of ['ask', 'allow']) assert.ok(hasTools({ read: 'off', commands }));
});

test('a snapshot only includes the requested terminal and joins wrapped rows', () => {
  const active = {
    length: 5, baseY: 0, cursorY: 3,
    getLine: (i) => ({ isWrapped: i === 2, translateToString: () => ['other', 'exam', 'ple', '$', ''][i] }),
  };
  const screen = registerScreen('ssh', { buffer: { active }, write() {} }, assert.fail, plain);
  screen.write('sample', 1);
  assert.equal(snapshot('ssh', 1, 3), 'example\n$');
  assert.equal(snapshot('ssh', 1, 201), null);
  assert.equal(snapshot('other', 1, 3), null);
  screen.dispose();
  assert.equal(snapshot('ssh', 1, 3), null);
});

test('a new SSH grant reads only its own xterm output while visible history survives', async (t) => {
  const create = () => new xterm.Terminal({ cols: 40, rows: 5, scrollback: 200 });
  const term = create();
  const screen = registerScreen('tab', term, create, plain);
  t.after(() => { screen.dispose(); term.dispose(); });
  const write = (text, generation) => new Promise(resolve => screen.write(text, generation, resolve));
  await write('old session\r\n', 1);
  assert.match(snapshot('tab', 1, 200), /old session/);
  assert.equal(snapshot('tab', 2, 200), null);
  await write('new session', 2);
  assert.equal(interactiveScreen('tab', 1), null);
  assert.equal(interactiveScreen('tab', 2), term);
  await write('late old data', 1);
  assert.match(term.buffer.active.getLine(0).translateToString(true), /old session/);
  assert.equal(snapshot('tab', 1, 200), null);
  assert.equal(snapshot('tab', 2, 200), 'new session');
  screen.resize(16, 5);
  await write('\x1b[?1049h\x1b[Halternate', 2);
  assert.equal(interactiveScreen('tab', 2), null);
  assert.equal(snapshot('tab', 2, 200), 'alternate');
  await write('\x1b[?1049l', 2);
  assert.equal(interactiveScreen('tab', 2), term);
  assert.equal(snapshot('tab', 2, 200), 'new session');
  await write('third', 3);
  assert.equal(snapshot('tab', 3, 200), 'third');
  for (const generation of [undefined, 0, 1, 2, 4]) assert.equal(snapshot('tab', generation, 200), null);
});

test('only connected regular SSH tabs can be shared', () => {
  const ssh = { status: 'connected', profile: {} };
  assert.ok(eligible(ssh));
  for (const patch of [{ status: 'connecting' }, { profile: { sftpOnly: true } }, { rdp: {} }, { stream: {} }, { container: {} }])
    assert.equal(eligible({ ...ssh, ...patch }), false);
});

test('agent output appears above the editable prompt without writing to SSH', async (t) => {
  const term = new xterm.Terminal({ cols: 40, rows: 5, scrollback: 100, allowProposedApi: true });
  const screen = registerScreen('agent', term, assert.fail, plain);
  t.after(() => { screen.dispose(); term.dispose(); });
  const input = [];
  term.onData(s => input.push(s));
  const write = (s) => new Promise(resolve => screen.write(s, 1, resolve));
  const drain = () => new Promise(resolve => term.write('', resolve));
  await write('hello\r\n$ abcd\x1b[2D');
  screen.showAgentOutput(1, { command: 'status' });
  screen.showAgentOutput(1, { result: { stdout: 'first\nsecond', stderr: 'error\n', exitCode: 7, truncated: true } });
  await drain();
  await drain();
  assert.equal(snapshot('agent', 1, 100), 'hello\n[agent] $ status\nfirst\nsecond\nerror\n[output truncated]\n[exit 7]\n$ abcd');
  assert.equal(term.buffer.active.cursorX, 4);
  await write('X');
  assert.match(snapshot('agent', 1, 100), /\$ abXd$/);
  screen.showAgentOutput(1, { error: 'failed\x1b[6n\x1b[2J\x07' });
  await drain();
  assert.deepEqual(input, []);
  assert.match(snapshot('agent', 1, 100), /hello[\s\S]*failed/);
});

test('agent transcript waits for full-screen programs and drops stale events', async (t) => {
  const create = () => new xterm.Terminal({ cols: 40, rows: 6, scrollback: 100 });
  const term = create();
  const screen = registerScreen('tui', term, create, plain);
  t.after(() => { screen.dispose(); term.dispose(); });
  const write = (s, generation = 1) => new Promise(resolve => screen.write(s, generation, resolve));
  const drain = () => new Promise(resolve => term.write('', resolve));
  await write('$ ');
  const entering = write('\x1b[?1049h\x1b[Hhtop');
  screen.showAgentOutput(1, { command: 'uptime' });
  await entering;
  await drain();
  assert.equal(snapshot('tui', 1, 100), 'htop');
  await write('\x1b[?1049l');
  await drain();
  assert.equal(snapshot('tui', 1, 100), '[agent] $ uptime\n$ ');
  await write('\x1b[?1049h');
  screen.showAgentOutput(1, { command: 'stale' });
  await write('\x1b[?1049l\r\nnew session', 2);
  screen.showAgentOutput(1, { command: 'stale' });
  await drain();
  for (let i = 0; i < term.buffer.active.length; i++) assert.doesNotMatch(term.buffer.active.getLine(i).translateToString(true), /stale/);
});

test('agent output preserves a colored wrapped command and its cursor', async (t) => {
  const term = new xterm.Terminal({ cols: 16, rows: 5, scrollback: 100 });
  const screen = registerScreen('wrapped', term, assert.fail, plain);
  t.after(() => { screen.dispose(); term.dispose(); });
  await new Promise(resolve => screen.write('\x1b[1;32mdemo\x1b[0m$ echo 1234567890\x1b[3D', 1, resolve));
  const x = term.buffer.active.cursorX;
  screen.showAgentOutput(1, { command: 'pwd' });
  await new Promise(resolve => term.write('', resolve));
  const b = term.buffer.active;
  assert.equal(b.cursorX, x);
  assert.equal(snapshot('wrapped', 1, 100), '[agent] $ pwd\ndemo$ echo 1234567890');
  const cell = b.getLine(b.baseY + b.cursorY - 1).getCell(0);
  assert.ok(cell.isBold());
  assert.equal(cell.getFgColor(), 2);
});

test('configuration references the client environment', () => {
  const url = 'http://127.0.0.1:47727/mcp';
  assert.match(clientConfig('codex', url), /bearer_token_env_var = "TERMINYXX_MCP_TOKEN"/);
  const c = JSON.parse(clientConfig('claude', url)).mcpServers.terminyxx;
  assert.equal(c.url, url);
  assert.equal(c.headers.Authorization, 'Bearer ${TERMINYXX_MCP_TOKEN}');
});

test('Claude Code setup adds a user server with a literal token reference and the selected port', () => {
  for (const port of [1024, 47727, 53001, 65535]) {
    const url = `http://127.0.0.1:${port}/mcp`;
    assert.equal(claudeMCPCommand(url),
      `claude mcp add --transport http --scope user terminyxx ${url} --header 'Authorization: Bearer \${TERMINYXX_MCP_TOKEN}'`);
  }
  for (const url of ['http://127.0.0.1:1023/mcp', 'http://127.0.0.1:65536/mcp',
    'http://example.org:47727/mcp', 'http://127.0.0.1:47727/mcp; exit']) {
    assert.equal(claudeMCPCommand(url), null);
  }
});

test('context uses the current window and commands stay out of user prompts', () => {
  assert.deepEqual(contextUsage({ used: 1250, limit: 10000 }), { percent: 12.5, label: '1,250 / 10,000 tokens' });
  assert.equal(contextUsage({ used: 420, limit: 0 }), null);
  assert.equal(contextUsage({ used: -1, limit: 100 }), null);
  assert.deepEqual(parseAgentCommand(' /compact '), { name: '/compact', arg: '' });
  assert.deepEqual(parseAgentCommand('/model example-v1'), { name: '/model', arg: 'example-v1' });
  assert.ok(parseAgentCommand('/model bad;value').error);
  assert.ok(parseAgentCommand('/unknown').error);
  assert.equal(parseAgentCommand('Read /etc/hosts'), null);
});

test('follow-ups retain order, and a stopped queue stays paused until resumed', () => {
  const first = enqueueMessage({ draft: 'next', queue: [], paused: false }, 'next', true);
  assert.deepEqual(first, { draft: '', queue: ['next'], paused: false });
  const second = enqueueMessage({ ...first, draft: 'last' }, 'last', true);
  assert.deepEqual(second.queue, ['next', 'last']);
  const paused = enqueueMessage({ ...second, paused: true }, 'after stop', false);
  assert.equal(paused.paused, true);
  assert.deepEqual(paused.queue, ['next', 'last', 'after stop']);
  assert.equal(enqueueMessage({ draft: '', queue: [], paused: true }, 'fresh', false).paused, false);
});

test('failed turns never overwrite a new draft or automatically retry ahead of queued work', () => {
  const draft = { draft: 'in progress', queue: ['next'], paused: false };
  assert.deepEqual(recoverMessage(draft, 'failed'), { draft: 'in progress', queue: ['failed', 'next'], paused: true });
  assert.deepEqual(recoverMessage({ ...draft, queue: [] }, 'failed'), { draft: 'in progress', queue: ['failed'], paused: true });
  assert.deepEqual(recoverMessage({ ...draft, draft: '', queue: [] }, 'failed'), { draft: 'failed', queue: [], paused: false });
});

test('model picker searches CLI names and IDs, prefers exact IDs and accepts context aliases', () => {
  const models = [
    { id: 'gpt-6.3-astra', name: 'GPT-6.3-Astra' },
    { id: 'gpt-6.2-sol', name: 'GPT-6.2 Sol' },
    { id: 'sol', name: 'Sol' },
  ];
  assert.deepEqual(filterModels(models, 'GPT 6.3 astra'), [models[0]]);
  assert.deepEqual(filterModels(models, 'sol'), [models[2], models[1]]);
  assert.deepEqual(filterModels(models, 'unlisted'), []);
  assert.deepEqual(filterModels(models, ''), models);
  assert.deepEqual(parseAgentCommand('/model sonnet[1m]'), { name: '/model', arg: 'sonnet[1m]' });
  assert.ok(parseAgentCommand('/model x[bad]').error);
});
