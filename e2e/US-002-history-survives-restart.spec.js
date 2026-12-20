// US-002: history written by one server process is served by the next one.
const { test, expect, request: pwRequest } = require('@playwright/test');
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { uniqueRoom, joinPlayers, closeAll, startGame, winRound } = require('./helpers');

const PORT = 18081;
const BASE = `http://127.0.0.1:${PORT}`;
const BIN = path.join(__dirname, '..', '.e2e-bin', 'server');

async function startServer(historyFile) {
  const proc = spawn(BIN, ['-addr', `127.0.0.1:${PORT}`, '-round', '6s', '-intermission', '2s', '-history-file', historyFile], { stdio: 'pipe' });
  let log = '';
  proc.stderr.on('data', (d) => (log += d));
  proc.stdout.on('data', (d) => (log += d));
  const exited = new Promise((resolve) => proc.once('exit', (code) => resolve(code)));
  for (let i = 0; i < 100; i++) {
    if (proc.exitCode !== null) throw new Error(`server exited (${proc.exitCode}):\n${log}`);
    try {
      const res = await fetch(`${BASE}/healthz`);
      if (res.ok) return { proc, exited, log: () => log };
    } catch {}
    await new Promise((r) => setTimeout(r, 100));
  }
  proc.kill('SIGKILL');
  throw new Error(`server did not come up:\n${log}`);
}

async function stopServer(s) {
  s.proc.kill('SIGTERM'); // graceful: must flush pending history
  const code = await s.exited;
  expect(code, s.log()).toBe(0);
}

test('rounds are still listed after a graceful restart on the same file', async ({ browser }) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'doodle-hist-'));
  const file = path.join(dir, 'history.jsonl');
  const room = uniqueRoom('USB');

  let srv = await startServer(file);
  let word;
  const players = await joinPlayers(browser, BASE, room, ['Ann', 'Bob', 'Cat']);
  try {
    const r = await startGame(players);
    word = r.word;
    await winRound(players, r);
  } finally {
    await closeAll(players);
    await stopServer(srv);
  }
  expect(fs.readFileSync(file, 'utf8')).toContain(word);

  srv = await startServer(file);
  try {
    const api = await pwRequest.newContext({ baseURL: BASE });
    const res = await api.get(`/api/rooms/${room.toLowerCase()}/history`);
    expect(res.status()).toBe(200);
    const h = await res.json();
    expect(h.rounds).toHaveLength(1);
    expect(h.rounds[0]).toMatchObject({ room, round: 1, word, outcome: 'win' });
    await api.dispose();
  } finally {
    await stopServer(srv);
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
