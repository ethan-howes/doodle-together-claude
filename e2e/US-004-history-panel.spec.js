// US-004: the in-game History panel.
const { test, expect } = require('@playwright/test');
const { uniqueRoom, joinPlayers, closeAll, startGame, roles, winRound } = require('./helpers');

test('panel shows an empty state, live-updates newest first, and closes', async ({ browser, baseURL }) => {
  const room = uniqueRoom('USD');
  const players = await joinPlayers(browser, baseURL, room, ['Ann', 'Bob', 'Cat']);
  try {
    // Watch from the last player's screen; Start is pressed on the first's.
    const page = players[2].page;
    await page.locator('#history-btn').click();
    const panel = page.locator('#history-panel');
    await expect(panel).toBeVisible();
    await expect(page.locator('#history-empty')).toHaveText('No rounds played yet');
    await expect(page.locator('#history-list li')).toHaveCount(0);

    const r1 = await startGame(players);
    const winner = await winRound(players, r1);

    // The open panel picks up the new round without a manual refresh.
    const rows = page.locator('#history-list li');
    await expect(rows).toHaveCount(1);
    const row = rows.first();
    await expect(row).toContainText('Round 1');
    await expect(row).toContainText(r1.word);
    await expect(row).toContainText('Won');
    await expect(row).toContainText(winner.name);
    for (const a of r1.artists) await expect(row).toContainText(a.name);
    await expect(row.locator('time')).toHaveText(/^\d{2}:\d{2}$/);
    await expect(page.locator('#history-empty')).toBeHidden();

    // Round 2 times out; it appears on top.
    const r2 = await roles(players);
    await expect(rows).toHaveCount(2, { timeout: 20_000 });
    await expect(rows.first()).toContainText('Round 2');
    await expect(rows.first()).toContainText(r2.word);
    await expect(rows.first()).toContainText("Time's up");
    await expect(rows.nth(1)).toContainText('Round 1');

    await page.keyboard.press('Escape');
    await expect(panel).toBeHidden();
    await page.locator('#history-btn').click();
    await expect(panel).toBeVisible();
    await page.locator('#history-close').click();
    await expect(panel).toBeHidden();
  } finally {
    await closeAll(players);
  }
});

test('names are rendered as text, not HTML', async ({ browser, baseURL }) => {
  const room = uniqueRoom('USD');
  // With 3 players everyone is in the row (2 artists + the winner), so this
  // doesn't depend on who draws first.
  const players = await joinPlayers(browser, baseURL, room, ['<b>x</b>', 'Bob', 'Cat']);
  try {
    const r = await startGame(players);
    await winRound(players, r);
    const page = players[1].page;
    await page.locator('#history-btn').click();
    await expect(page.locator('#history-list li')).toHaveCount(1);
    await expect(page.locator('#history-list b')).toHaveCount(0);
    await expect(page.locator('#history-list')).toContainText('<b>x</b>');
  } finally {
    await closeAll(players);
  }
});

test('a failed load shows an error (not "no rounds"), never stale rows, and can be retried', async ({ browser, baseURL }) => {
  const room = uniqueRoom('USD');
  const players = await joinPlayers(browser, baseURL, room, ['Ann', 'Bob', 'Cat']);
  try {
    const r = await startGame(players);
    await winRound(players, r);
    const page = players[2].page;
    const btn = page.locator('#history-btn');
    await btn.click();
    await expect(page.locator('#history-list li')).toHaveCount(1);
    await expect(btn).toHaveAttribute('aria-expanded', 'true');
    await page.locator('#history-close').click();
    await expect(btn).toHaveAttribute('aria-expanded', 'false');
    await expect(btn).toBeFocused(); // focus returns to the toggle

    // The API starts failing: reopening must not show the old rows or the
    // empty message, only an error with a working Retry.
    let fail = true;
    await page.route('**/api/rooms/*/history', (route) =>
      fail ? route.fulfill({ status: 500, contentType: 'application/json', body: '{"error":"boom"}' }) : route.continue());
    await btn.click();
    await expect(page.locator('#history-error')).toBeVisible();
    await expect(page.locator('#history-error')).toContainText('error 500');
    await expect(page.locator('#history-list li')).toHaveCount(0);
    await expect(page.locator('#history-empty')).toBeHidden();

    fail = false;
    await page.locator('#history-retry').click();
    await expect(page.locator('#history-list li')).toHaveCount(1);
    await expect(page.locator('#history-error')).toBeHidden();
    await expect(page.locator('#history-list li').first()).toContainText(r.word);
  } finally {
    await closeAll(players);
  }
});

test('after a reconnect, the open panel catches up on rounds it missed', async ({ browser, baseURL }) => {
  const room = uniqueRoom('USD');
  // Proxy every player's WebSocket so the test can cut one player off and
  // keep them off (refusing reconnects) for a while.
  const sockets = {}; // name -> current page-side socket route
  const blocked = new Set();
  const players = await joinPlayers(browser, baseURL, room, ['Ann', 'Bob', 'Cat'], {
    onContext: (ctx, name) =>
      ctx.routeWebSocket(/\/ws\?/, (ws) => {
        if (blocked.has(name)) return ws.close({ code: 4000, reason: 'test: offline' });
        const server = ws.connectToServer();
        ws.onClose(() => server.close());
        server.onClose(() => ws.close());
        sockets[name] = ws;
      }),
  });
  try {
    const r = await startGame(players);
    const watcher = r.guessers[0];
    const page = watcher.page;
    await page.locator('#history-btn').click();
    await expect(page.locator('#history-empty')).toBeVisible();

    // Drop the watcher's connection and keep it down until the round ends.
    blocked.add(watcher.name);
    await sockets[watcher.name].close({ code: 4000, reason: 'test: drop' });
    await expect(page.locator('#conn-status')).toContainText(/lost|retrying/);
    const others = players.filter((x) => x !== watcher);
    for (const p of others) {
      await expect(p.page.locator('#overlay-title')).toContainText("Time's up", { timeout: 20_000 });
    }
    // Stay away past the results screen: a player who resumes during it is
    // re-sent round_over, which would refresh the panel anyway. With only
    // two players connected, the room goes back to the lobby, where a
    // resume re-sends nothing: only the reconnect itself can refresh.
    for (const p of others) {
      await expect(p.page.locator('#overlay-title')).toHaveText('Back in the lobby', { timeout: 15_000 });
    }

    // Let it back in. It never got that round's round_over.
    blocked.delete(watcher.name);
    await expect(page.locator('#conn-status')).toHaveText('connected', { timeout: 15_000 });
    await expect(page.locator('#history-list li')).toHaveCount(1);
    await expect(page.locator('#history-list li').first()).toContainText(r.word);
  } finally {
    await closeAll(players);
  }
});
