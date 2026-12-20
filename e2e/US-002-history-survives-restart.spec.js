// US-002: history written by one server process is served by the next one.
// (Corrupt lines and retention are covered by internal/history unit tests.)
const { test, expect, request: pwRequest } = require('@playwright/test');
const { spawn } = require('node:child_process');
const fs = require('node:fs');
const os = require('node:os');
const path = require('node:path');
const { uniqueRoom, joinPlayers, closeAll, startGame, winRound } = require('./helpers');

// A random port per run, so a leftover server from an aborted run can't be
// mistaken for ours.
const PORT = 20000 + Math.floor(Math.random() * 10000);
const BASE = `http://127.0.0.1:${PORT}`;
const BIN = path.join(__dirname, '..', '.e2e-bin', 'server');

async function startServer(historyFile) {
  const proc = spawn(BIN, ['-addr', `127.0.0.1:${PORT}`, '-round', '10s', '-intermission', '4s', '-history-file', historyFile], { stdio: 'pipe' });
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

/** stopServer shuts down gracefully (which must flush history) and returns the exit code. */
async function stopServer(s) {
  if (!s || s.proc.exitCode !== null) return s && s.proc.exitCode;
  s.proc.kill('SIGTERM');
  return s.exited;
}

test('rounds are still listed after a graceful restart on the same file', async ({ browser }) => {
  const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'doodle-hist-'));
  const file = path.join(dir, 'history.jsonl');
  const room = uniqueRoom('USB');
  let srv;
  let players = [];
  try {
    srv = await startServer(file);
    players = await joinPlayers(browser, BASE, room, ['Ann', 'Bob', 'Cat']);
    const r = await startGame(players);
    await winRound(players, r);
    await closeAll(players);
    players = [];
    const code = await stopServer(srv);
    expect(code, srv.log()).toBe(0);
    expect(fs.readFileSync(file, 'utf8')).toContain(r.word);

    srv = await startServer(file);
    const api = await pwRequest.newContext({ baseURL: BASE });
    const res = await api.get(`/api/rooms/${room.toLowerCase()}/history`);
    expect(res.status()).toBe(200);
    const h = await res.json();
    expect(h.rounds).toHaveLength(1);
    expect(h.rounds[0]).toMatchObject({ room, round: 1, word: r.word, outcome: 'win' });
    await api.dispose();
  } finally {
    await closeAll(players);
    await stopServer(srv);
    fs.rmSync(dir, { recursive: true, force: true });
  }
});
