# PRD: Round-History Persistence

## Introduction

Today all game state lives in memory. When a round ends, players see a results overlay for about 6 seconds and then it is gone. On a server restart everything is lost. This feature records every completed round (its word, outcome, artists, winner and points) in a durable store, and lets players browse their room's past rounds in an in-game **History** panel. The history survives server restarts and room re-creation, because it is keyed by room code.

## Goals

- Every round that ends (win, loss/timeout, aborted) produces exactly one persisted history record.
- Records survive a server restart: a room reopened under the same code shows its earlier rounds.
- Players can see the room's recent rounds in the UI without leaving the game.
- Persistence never blocks or slows the room actor: disk I/O happens off the room goroutine.
- Storage stays bounded: at most 50 records are retained per room.

## User Stories

### US-001: Record each completed round
**Description:** As a player, I want every finished round to be recorded so that the room's results are not lost when the overlay disappears.

**Acceptance Criteria:**
- [ ] When a round ends as `win`, `loss` or `aborted`, exactly one record is stored for that room.
- [ ] The record contains: room code, round number, word, outcome, start time, end time, duration (ms), artists (id + name), winner (id + name, win only), and points awarded per player (id, name, points).
- [ ] Re-sending `round_over` on resume does not create a duplicate record.
- [ ] `go vet`, `gofmt` and `go test -race ./...` pass.

### US-002: History survives a server restart
**Description:** As a returning player, I want my room's past rounds to still be there after the server restarts, so that we can pick up where we left off.

**Acceptance Criteria:**
- [ ] With `-history-file` set, records are appended to that file as JSON Lines.
- [ ] A new server process started on the same file returns the earlier records for that room code.
- [ ] A corrupt or truncated trailing line (crash mid-write) is skipped with a log line, and the server still starts.
- [ ] Graceful shutdown flushes pending records before the process exits.
- [ ] Records are retained per room, newest 50; older ones are dropped at load/compaction.

### US-003: Fetch history over HTTP
**Description:** As a client (the browser UI or a tool), I want a JSON endpoint for a room's history, so that the UI can load it on demand.

**Acceptance Criteria:**
- [ ] `GET /api/rooms/{code}/history` returns `200` and `{"room":"CODE","rounds":[...]}`, newest first.
- [ ] Room codes are case-insensitive (`abcd` = `ABCD`), with the same validation as joining. An invalid code returns `400`.
- [ ] A room with no history returns `200` with `rounds: []`.
- [ ] An optional `?limit=N` (1–50, default 50) caps the result.
- [ ] Responses never include a word for a round that hasn't ended (only completed rounds are stored).

### US-004: In-game History panel
**Description:** As a player in a room, I want to open a History panel showing the past rounds, so that I can see what words came up and who won.

**Acceptance Criteria:**
- [ ] The top bar has a **History** button. Clicking it opens a panel listing the room's past rounds, newest first.
- [ ] Each row shows: round #, word, outcome (Won / Time's up / Aborted), artists' names, winner name (if any), and the time it ended (local time, HH:MM).
- [ ] The panel shows "No rounds played yet" when the room has no history.
- [ ] When a round ends while the panel is open, the new round appears at the top without a manual refresh.
- [ ] The panel can be closed with its close button or the Escape key.
- [ ] Verify in browser using dev-browser skill.

## Functional Requirements

- FR-1: Add an `internal/history` package that defines a `Record` type and a `Store` interface: `Append(Record)`, `List(room string, limit int) []Record`, `Close() error`.
- FR-2: Provide `history.NewMemory(perRoom int)` (in-memory, used for tests and when persistence is disabled) and `history.OpenFile(path string, perRoom int)` (JSONL-backed).
- FR-3: The file store must write records from a dedicated writer goroutine fed by a buffered channel. `Append` must never block on disk I/O. If the buffer is full, the record is still kept in memory and the write is dropped with a log line.
- FR-4: `OpenFile` must load existing records, skip unparsable lines, keep the newest 50 per room, and rewrite (compact) the file atomically (temp file + rename) when the file holds more than 2× the retained records.
- FR-5: `Close` must drain the queue, fsync and close the file. It must be idempotent.
- FR-6: `game` must record the round's start time, so `RoundResult` exposes `StartedAt` and `EndedAt`.
- FR-7: `room.Config` gains `History history.Store`. If it is nil, an in-memory store is used. `Room.roundEnded` appends one record per round end.
- FR-8: The server registers `GET /api/rooms/{code}/history`, which reads from the hub's store.
- FR-9: The `round_over` WebSocket message stays as it is. The UI refreshes the open panel when `round_over` arrives.
- FR-10: `cmd/server` gains a `-history-file` flag (default `data/history.jsonl`; `""` disables persistence and uses memory), creates the parent directory if needed, and closes the store after `hub.Shutdown`.
- FR-11: `data/` is added to `.gitignore`.

## Non-Goals (Out of Scope)

- No persistence of strokes/drawings, chat, or live room/game state. Rooms still don't survive a restart; only history does.
- No cross-room or global leaderboards, and no per-player profiles or accounts.
- No deleting or editing history from the UI or API.
- No database (SQLite/Postgres) and no new third-party runtime dependencies.
- No access control on history beyond knowing the room code (same trust model as joining).
- No pagination beyond `limit`.

## Interface Contract (what the specs assert)

**History record (JSON):**
```json
{"room":"ABCD","round":1,"word":"tractor","outcome":"win",
 "startedAt":"2026-12-20T12:00:00Z","endedAt":"2026-12-20T12:00:31Z","durationMs":31000,
 "artists":[{"id":"p1","name":"Ann"},{"id":"p2","name":"Bob"}],
 "winner":{"id":"p3","name":"Cat"},
 "points":[{"id":"p3","name":"Cat","points":100},{"id":"p1","name":"Ann","points":50},{"id":"p2","name":"Bob","points":50}]}
```
- `winner` is **omitted** (not `null`) unless `outcome` is `win`. `points` and `artists` are always arrays, `[]` when empty (never `null`).
- The response to `GET /api/rooms/{code}/history` is `{"room":"ABCD","rounds":[...]}`, newest first. `limit` must be an integer from 1 to 50. Anything else (`0`, `51`, `-1`, `x`) returns **400**, not a clamped value.

**History panel DOM:** `#history-btn` (top bar), `#history-panel` (hidden when closed), `#history-close`, `#history-empty` ("No rounds played yet", hidden when there are rows), and `#history-list` with one `li` per round. Each `li` contains the text "Round N", the word, the outcome label (`Won` / `Time's up` / `Aborted`), the artists' names, the winner's name, and a `<time>` element showing local `HH:MM`.

## Design Considerations

- The panel reuses the existing `.panel` styling and opens as an overlay-style drawer over the canvas area, so it doesn't shrink the drawing surface.
- The word is shown in history only for completed rounds. It was already revealed to everyone in `round_over`, so this leaks nothing.

## Technical Considerations

- The room actor must stay non-blocking. `Store.Append` is called on the room goroutine, so the file store hands the record to its own writer goroutine.
- The clock comes from `cfg.Now`, so tests stay deterministic.
- On abort, the leaving artist has already been removed from the game. The artists are captured at round start (room side), so the record still names them.
- Room code validation is shared with `ServeWS`.
- Playwright specs (`e2e/US-00x-*.spec.js`) run against a real server binary started by Playwright's `webServer` config, using a temporary history file and short round timings set by flags (`-round`, `-intermission`, test-only).

## Success Metrics

- 100% of ended rounds appear in history (verified by integration tests for win, loss and abort).
- Restart test: records written by one store instance are read back by a fresh instance.
- No change in round-end latency: append is a channel send.

## Open Questions

These were answered with my own best guess while you were away. Each one is an **assumption**, also logged in `DECISIONS.md`. Please confirm or override:

- **A1 Scope of "round history":** only completed-round results are stored, not drawings, chat or live room state. *Override if you meant restoring in-progress games after a restart.*
- **A2 Storage:** a stdlib JSON Lines file (`-history-file`, default `data/history.jsonl`), with no SQLite or other database dependency.
- **A3 Visibility:** anyone who knows the room code can read its history (in-game panel + `GET /api/rooms/{code}/history`). Room codes get reused, so a new group under an old code sees the old group's rounds.
- **A4 Retention:** the newest 50 rounds per room, with compaction at startup when the file exceeds 2× the retained records.
- **A5 Aborted rounds** are recorded, with outcome `aborted` and no points.
- **A6 E2E tooling:** a Playwright suite is added in `e2e/` alongside the existing Go/chromedp test, as CLAUDE.md requires. This brings in Node dev tooling (`package.json`, `@playwright/test`) in a Go repo.
- **A7 Test-only server flags** (`-round`, `-intermission`) are added so Playwright can play short rounds against the real binary.
- Deferred: should the panel also show cumulative per-player scores across all persisted rounds? (Not in this PRD.)
