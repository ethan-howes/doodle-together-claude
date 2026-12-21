// @ts-check
// Browser specs for the round-history feature (one file per PRD user story).
// The Go/chromedp test in e2e/browser_test.go is separate: `make e2e`.
const { defineConfig } = require('@playwright/test');
const os = require('node:os');
const path = require('node:path');

const PORT = 18080;
// A fresh history file per run, so specs never see earlier runs' rounds
// and nothing is written to the repo's data/ directory.
const HISTORY = path.join(os.tmpdir(), `doodle-e2e-history-${process.pid}-${Date.now()}.jsonl`);

module.exports = defineConfig({
  testDir: './e2e',
  testMatch: '*.spec.js',
  timeout: 60_000,
  expect: { timeout: 10_000 },
  fullyParallel: true,
  reporter: 'list',
  use: {
    baseURL: `http://127.0.0.1:${PORT}`,
    // Use the system Chrome: Playwright's bundled browser deps installer
    // doesn't support Fedora.
    channel: 'chrome',
    trace: 'retain-on-failure',
  },
  webServer: {
    // Build once (US-002 also launches this binary itself), then serve with
    // short rounds so specs finish quickly. `exec` lets Playwright's
    // teardown signal reach the server itself, not just the shell.
    command: `go build -o .e2e-bin/server ./cmd/server && exec ./.e2e-bin/server -addr 127.0.0.1:${PORT} -history-file ${JSON.stringify(HISTORY)} -round 10s -intermission 4s`,
    url: `http://127.0.0.1:${PORT}/healthz`,
    reuseExistingServer: false,
    timeout: 120_000,
  },
});
