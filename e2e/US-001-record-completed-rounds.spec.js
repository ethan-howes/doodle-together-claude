// US-001: every finished round (won or timed out) is recorded exactly once.
const { test, expect } = require('@playwright/test');
const { uniqueRoom, joinPlayers, closeAll, startGame, roles, winRound, fetchHistory } = require('./helpers');

test('a won round and a timed-out round each produce one complete record', async ({ browser, baseURL, request }) => {
  const room = uniqueRoom('USA');
  const players = await joinPlayers(browser, baseURL, room, ['Ann', 'Bob', 'Cat']);
  try {
    // Round 1: won.
    const r1 = await startGame(players);
    const winner = await winRound(players, r1);

    // Reloading during the results screen resumes the session and re-sends
    // round_over; that must not record the round twice.
    await players[0].page.reload();
    await expect(players[0].page.locator('#game')).toBeVisible();

    let h = await fetchHistory(request, room);
    expect(h.room).toBe(room);
    expect(h.rounds).toHaveLength(1);
    const rec = h.rounds[0];
    expect(rec).toMatchObject({ room, round: 1, word: r1.word, outcome: 'win' });
    expect(rec.winner.name).toBe(winner.name);
    expect(rec.artists.map((a) => a.name).sort()).toEqual(r1.artists.map((a) => a.name).sort());
    const pts = Object.fromEntries(rec.points.map((p) => [p.name, p.points]));
    expect(pts[winner.name]).toBe(100);
    for (const a of r1.artists) expect(pts[a.name]).toBe(50);
    expect(Date.parse(rec.endedAt)).toBeGreaterThanOrEqual(Date.parse(rec.startedAt));
    expect(rec.durationMs).toBeGreaterThanOrEqual(0);

    // Round 2 starts by itself after the intermission; let it time out.
    const r2 = await roles(players);
    for (const p of players) {
      await expect(p.page.locator('#overlay-title')).toContainText("Time's up", { timeout: 15_000 });
    }
    h = await fetchHistory(request, room);
    expect(h.rounds).toHaveLength(2);
    expect(h.rounds[0]).toMatchObject({ round: 2, word: r2.word, outcome: 'loss', points: [] });
    expect(h.rounds[0].winner).toBeUndefined();
    expect(h.rounds[1].round).toBe(1); // newest first
  } finally {
    await closeAll(players);
  }
});
