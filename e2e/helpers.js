// Shared helpers for the Playwright specs: join players, play rounds.
const { expect } = require('@playwright/test');

/**
 * uniqueRoom returns a fresh room code (prefix + time + randomness, at most
 * 12 chars) so parallel specs, and runs against a reused history file,
 * never share a room.
 */
function uniqueRoom(prefix) {
  const time = Date.now().toString(36).slice(-5);
  const rnd = Math.random().toString(36).slice(2, 6);
  return (prefix + time + rnd).replace(/[^a-z0-9]/gi, '').slice(0, 12).toUpperCase();
}

/**
 * joinPlayers opens one browser context per player (each its own
 * localStorage/sessionStorage, like separate people) and joins them to room.
 * onContext(ctx, name), if given, runs on each new context before its page
 * opens (e.g. to install routes).
 */
async function joinPlayers(browser, baseURL, room, names, { onContext } = {}) {
  const players = [];
  for (const name of names) {
    const ctx = await browser.newContext({ baseURL });
    if (onContext) await onContext(ctx, name);
    const page = await ctx.newPage();
    await page.goto(`/?room=${room}`);
    await page.locator('#join-name').fill(name);
    await page.locator('#join-room').fill(room);
    await page.locator('#join-btn').click();
    await expect(page.locator('#game')).toBeVisible();
    players.push({ name, ctx, page });
  }
  return players;
}

async function closeAll(players) {
  await Promise.all(players.map((p) => p.ctx.close()));
}

/**
 * roles waits until the round is running for everyone and returns the
 * word plus who is drawing and who is guessing.
 */
async function roles(players) {
  const out = { word: '', artists: [], guessers: [] };
  for (const p of players) {
    await expect(p.page.locator('#word')).toContainText(/Draw|Guess:/);
    const secret = p.page.locator('#word .secret');
    if (await secret.count()) {
      out.word = (await secret.textContent()).trim();
      out.artists.push(p);
    } else {
      out.guessers.push(p);
    }
  }
  expect(out.artists).toHaveLength(2);
  expect(out.word).not.toBe('');
  return out;
}

/** startGame presses Start on the first player's screen and returns roles. */
async function startGame(players) {
  await expect(players[0].page.locator('#start-btn')).toBeEnabled();
  await players[0].page.locator('#start-btn').click();
  return roles(players);
}

/** winRound has the first guesser type the word; waits for the result screen. */
async function winRound(players, r) {
  const g = r.guessers[0];
  await g.page.locator('#chat-input').fill(r.word);
  await g.page.locator('#chat-input').press('Enter');
  // The overlay is hidden while a round is playing, so requiring it to be
  // visible proves this round ended (the title text alone may be stale).
  for (const p of players) {
    await expect(p.page.locator('#overlay')).toBeVisible();
    await expect(p.page.locator('#overlay-title')).toContainText('got it');
  }
  return g;
}

/** fetchHistory reads the room's history from the JSON API. */
async function fetchHistory(request, room, query = '') {
  const res = await request.get(`/api/rooms/${room}/history${query}`);
  expect(res.status()).toBe(200);
  return res.json();
}

/**
 * historyWithRounds polls the API until the room has exactly n rounds (the
 * record may land a moment after the result screen shows) and returns it.
 */
async function historyWithRounds(request, room, n) {
  let h;
  await expect
    .poll(async () => {
      h = await fetchHistory(request, room);
      return h.rounds.length;
    })
    .toBe(n);
  return h;
}

module.exports = { uniqueRoom, joinPlayers, closeAll, roles, startGame, winRound, fetchHistory, historyWithRounds };
