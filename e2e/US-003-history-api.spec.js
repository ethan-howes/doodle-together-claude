// US-003: GET /api/rooms/{code}/history.
const { test, expect } = require('@playwright/test');
const { uniqueRoom, joinPlayers, closeAll, startGame, roles, winRound, fetchHistory, historyWithRounds } = require('./helpers');

test('unknown room returns an empty list', async ({ request }) => {
  const room = uniqueRoom('USC');
  const h = await fetchHistory(request, room);
  expect(h).toEqual({ room, rounds: [] });
});

test('invalid room codes are rejected with 400', async ({ request }) => {
  for (const bad of ['TOOLONGROOMCODE1', 'ab-cd', '%20']) {
    const res = await request.get(`/api/rooms/${bad}/history`);
    expect(res.status(), bad).toBe(400);
  }
});

test('invalid limits are rejected with 400', async ({ request }) => {
  for (const q of ['?limit=0', '?limit=51', '?limit=x', '?limit=-1']) {
    const res = await request.get(`/api/rooms/ABCD/history${q}`);
    expect(res.status(), q).toBe(400);
  }
});

test('codes are case-insensitive, limit caps the result, and live rounds stay hidden', async ({ browser, baseURL, request }) => {
  const room = uniqueRoom('USC');
  const players = await joinPlayers(browser, baseURL, room, ['Ann', 'Bob', 'Cat']);
  try {
    const r1 = await startGame(players);
    await winRound(players, r1);
    await historyWithRounds(request, room, 1);

    // Round 2 is now in progress: it must not appear yet.
    const r2 = await roles(players);
    let h = await fetchHistory(request, room);
    expect(h.rounds.map((x) => x.round)).toEqual([1]);

    await winRound(players, r2);
    h = await historyWithRounds(request, room.toLowerCase(), 2);
    expect(h.room).toBe(room);
    expect(h.rounds.map((x) => [x.round, x.word])).toEqual([[2, r2.word], [1, r1.word]]);

    const one = await fetchHistory(request, room, '?limit=1');
    expect(one.rounds.map((x) => x.round)).toEqual([2]);
  } finally {
    await closeAll(players);
  }
});
