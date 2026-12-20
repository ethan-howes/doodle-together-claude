// US-001: every finished round (won or timed out) is recorded exactly once.
// (Aborted rounds need the 30s reconnect grace to expire, so they are
// covered by the Go integration tests instead.)
const { test, expect } = require('@playwright/test');
const { uniqueRoom, joinPlayers, closeAll, startGame, roles, winRound, historyWithRounds } = require('./helpers');

test('a won round and a timed-out round each produce one complete record', async ({ browser, baseURL, request }) => {
  const room = uniqueRoom('USA');
  const players = await joinPlayers(browser, baseURL, room, ['Ann', 'Bob', 'Cat']);
  try {
    // Round 1: won.
    const r1 = await startGame(players);
    const winner = await winRound(players, r1);

    // Reloading during the results screen resumes the session, and the
    // server re-sends round_over. That must not record the round again
    // (checked by the exact counts below). Reload straight away, while the
    // intermission is still running.
    await players[0].page.reload();
    await expect(players[0].page.locator('#overlay-title')).toContainText('got it');

    let h = await historyWithRounds(request, room, 1);
    expect(h.room).toBe(room);
    const rec = h.rounds[0];
    expect(rec).toMatchObject({ room, round: 1, word: r1.word, outcome: 'win' });
    expect(rec.winner.name).toBe(winner.name);
    expect(rec.artists.map((a) => a.name).sort()).toEqual(r1.artists.map((a) => a.name).sort());
    const pts = Object.fromEntries(rec.points.map((p) => [p.name, p.points]));
    expect(pts).toEqual({ [winner.name]: 100, [r1.artists[0].name]: 50, [r1.artists[1].name]: 50 });
    expect(Date.parse(rec.endedAt)).toBeGreaterThanOrEqual(Date.parse(rec.startedAt));
    expect(rec.durationMs).toBeGreaterThanOrEqual(0);

    // Round 2 starts by itself after the intermission; let it time out.
    const r2 = await roles(players);
    for (const p of players) {
      await expect(p.page.locator('#overlay-title')).toContainText("Time's up", { timeout: 20_000 });
    }
    h = await historyWithRounds(request, room, 2);
    expect(h.rounds[0]).toMatchObject({ round: 2, word: r2.word, outcome: 'loss', points: [] });
    expect(h.rounds[0]).not.toHaveProperty('winner');
    expect(h.rounds[1].round).toBe(1); // newest first
  } finally {
    await closeAll(players);
  }
});
