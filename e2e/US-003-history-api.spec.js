// US-003: GET /api/rooms/{code}/history.
const { test, expect } = require('@playwright/test');
const { uniqueRoom, joinPlayers, closeAll, startGame, winRound, fetchHistory } = require('./helpers');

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
  for (const q of ['?limit=0', '?limit=51', '?limit=x']) {
    const res = await request.get(`/api/rooms/ABCD/history${q}`);
    expect(res.status(), q).toBe(400);
  }
});

test('codes are case-insensitive and limit caps the result', async ({ browser, baseURL, request }) => {
  const room = uniqueRoom('USC');
  const players = await joinPlayers(browser, baseURL, room, ['Ann', 'Bob', 'Cat']);
  try {
    const r = await startGame(players);
    await winRound(players, r);
    const lower = await fetchHistory(request, room.toLowerCase());
    expect(lower.room).toBe(room);
    expect(lower.rounds).toHaveLength(1);
    expect(lower.rounds[0].word).toBe(r.word);
    expect((await fetchHistory(request, room, '?limit=1')).rounds).toHaveLength(1);
  } finally {
    await closeAll(players);
  }
});

test('a round in progress is not exposed', async ({ browser, baseURL, request }) => {
  const room = uniqueRoom('USC');
  const players = await joinPlayers(browser, baseURL, room, ['Ann', 'Bob', 'Cat']);
  try {
    const r = await startGame(players);
    const res = await request.get(`/api/rooms/${room}/history`);
    expect(res.status()).toBe(200);
    expect(await res.text()).not.toContain(r.word);
  } finally {
    await closeAll(players);
  }
});
