// US-004: the in-game History panel.
const { test, expect } = require('@playwright/test');
const { uniqueRoom, joinPlayers, closeAll, startGame, winRound } = require('./helpers');

test('panel shows an empty state, live-updates when a round ends, and closes', async ({ browser, baseURL }) => {
  const room = uniqueRoom('USD');
  const players = await joinPlayers(browser, baseURL, room, ['Ann', 'Bob', 'Cat']);
  try {
    const page = players[0].page;
    await page.locator('#history-btn').click();
    const panel = page.locator('#history-panel');
    await expect(panel).toBeVisible();
    await expect(page.locator('#history-empty')).toHaveText('No rounds played yet');
    await expect(page.locator('#history-list li')).toHaveCount(0);

    const r = await startGame(players);
    const winner = await winRound(players, r);

    // The open panel picks up the new round without a manual refresh.
    const rows = page.locator('#history-list li');
    await expect(rows).toHaveCount(1);
    const row = rows.first();
    await expect(row).toContainText('Round 1');
    await expect(row).toContainText(r.word);
    await expect(row).toContainText('Won');
    await expect(row).toContainText(winner.name);
    for (const a of r.artists) await expect(row).toContainText(a.name);
    await expect(row.locator('time')).toHaveText(/^\d{2}:\d{2}$/);
    await expect(page.locator('#history-empty')).toBeHidden();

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

test('names and words are rendered as text, not HTML', async ({ browser, baseURL }) => {
  const room = uniqueRoom('USD');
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
