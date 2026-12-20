# Doodle Together: Milestone Plan

## Context
`doodle-spec.md` describes a real-time multiplayer drawing and guessing game in Go. In each round, two or more artists draw on one shared canvas, guessers watch it live and guess in chat, and each round has a 90-second timer. Players keep scores, can reconnect, and play in a real HTML5 frontend. The repo is empty apart from the spec. We'll build in layers so each layer is proven before the next goes on top: **sync one artist's canvas over WebSocket → merge strokes from several artists → add the game and guessing layer**. Once approved, this plan is copied to `PLAN.md` at the repo root. That's the only file written in this step. No code yet.

## Key design decisions (apply throughout)
- **Stack:** Go 1.22+, `github.com/coder/websocket` (maintained, context-aware), and the standard library for HTTP. The frontend is plain HTML, CSS and JS served through `embed.FS`, with no build step.
- **One goroutine owns each room (actor model).** All room state changes go through one channel that a single goroutine processes. This gives one total order of events per room, needs no locks around game state, and makes the merge deterministic.
- **Stroke model (merge without corruption):** each stroke is its own append-only object with ID `{playerID, seq}`. Messages are `stroke_start{id,color,width}`, `stroke_points{id,pts[]}` (batched every ~16–30ms) and `stroke_end{id}`. The server checks ownership and relays in room order, and clients buffer points per stroke ID. Interleaved chunks from two artists can never mix because strokes never share state, and nothing is overwritten. Coordinates are normalized to 0..1 so the drawing doesn't depend on screen size.
- **Server keeps the full stroke log** for the current round. Late joiners and reconnecting players get a `snapshot` and replay it.
- **Filter messages per client:** the secret word appears only in messages sent to artists, until the reveal. Guessers' payloads never contain it.
- **Injectable clock** (an interface over `time`), so timer and state tests are deterministic.
- **Layout:** `cmd/server/main.go`, `internal/room` (actor, hub, protocol), `internal/game` (state machine, roles, scoring, matching), `internal/words`, `web/` (static assets), and `internal/.../*_test.go` plus `integration/` for the WebSocket tests.

## Milestones
At the end of each milestone: run `verify` (build, `go vet`, `go test -race ./...`), run `review` on any non-trivial diff, then commit.

### M0: Scaffold
- `go mod init`, a basic server with `/healthz`, static file serving from `embed.FS`, and a `Makefile` (`run`, `test`, `lint`).
- **Done when:** `go build ./...` and an empty test suite pass, and the page loads.

### M1: Sync one artist's canvas over WebSocket
- `/ws?room=CODE&name=NAME` joins or creates the room. A room registry (`map[code]*Room`) is protected by a mutex, and each room runs its own actor goroutine.
- Each client gets one read goroutine and one write goroutine with a buffered send channel. A slow client is dropped instead of blocking the room.
- Protocol v1 is JSON envelopes `{type, ...}`: `join`, `welcome`, `stroke_start/points/end`, `clear`, `snapshot`.
- Frontend: an HTML5 canvas with pointer events (mouse and touch together), point batching, and rendering of remote strokes. For now, the first player to join is the only artist and everyone else watches.
- The stroke log and a snapshot are sent to late joiners.
- **Tests:** an integration test with one artist and N viewers. The artist sends a stroke and every viewer receives it with points in the same order. A late joiner's snapshot matches the log.
- **Done when:** two browser tabs show one artist's drawing live.

### M2: Merge strokes from several artists
- Allow several artists per room. The server rejects stroke messages from non-artists and from IDs the sender doesn't own.
- Clients keep active strokes in `Map<strokeID, Stroke>` and finished strokes in a list in server order. They redraw incrementally and do a full redraw on resize or snapshot.
- **Tests:** two simulated artists send interleaved point batches concurrently (goroutines, `-race`). Every client ends up with the same stroke set, each stroke has exactly the points its author sent in order, and no points are lost or swapped between strokes. The test also covers unit tests for the stroke log or validation.
- **Done when:** two artists can draw at the same time in browser tabs with no artifacts.

### M3: Game state machine (roles, words, timer)
- In `internal/game`, the states are `Lobby → RoundActive → RoundOver → (next round) RoundActive …`. A round can start once there are 3 or more players.
- **Roles:** 2 artists, and everyone else is a guesser. Rotate through the player order by an offset each round so every player takes every role over time. Role assignment is a pure function that we unit test.
- **Words:** an embedded word list, with a random pick each round (seedable for tests). Only artists receive the word.
- **Timer:** 90s, driven by the injectable clock, with a `tick` broadcast once per second. When time runs out the round is a loss and the word goes to everyone.
- **Unit tests:** valid and invalid transitions, the minimum player count, rotation coverage across N rounds, timeout → loss + reveal, and a player leaving mid-round (if artists drop below 2 → end the round or pause it; record the choice in `DECISIONS.md`).

### M4: Guessing and scoring
- **Chat and guess path:** messages from guessers are checked against the word. Artists can chat, but any message from them containing the word is blocked, so they can't leak it.
- **Matching:** trim, lowercase, collapse whitespace, then compare with Levenshtein distance. The tolerance is 0 for words of 3 characters or fewer, ≤1 for 4–7 characters and ≤2 for 8 or more. A near miss gets a private "close!" hint.
- **Scoring:** the correct guesser gets +100, each artist gets +50 for a successful round, and a timeout gives nothing. These are constants in one place.
- The first correct guess ends the round for everyone. The actor's ordering makes "first" well defined.
- **Unit tests:** the matching table (case, whitespace, typos, too-distant words, short words) and how scores add up over rounds.
- **Integration test:** 2 artists + 2 guessers. One guesser submits the right word, all 4 clients get `round_over{win, word, scores}`, and later guesses are ignored.

### M5: Playable frontend
- Join screen (room code + name), a player list with role and score, a countdown, chat and guess box, a word banner (artists only), a round-result overlay, and a color, width and clear toolbar for artists. Drawing input is turned off for guessers.
- **Done when:** a manual 3-tab play session runs through several rounds with roles rotating.

### M6: Reconnect
- On join, the server gives the client a session token, which the client stores in `localStorage`. When a player disconnects, their slot stays for a grace period (~30s) and is marked disconnected in the player list.
- If the player reconnects with the token, the server reattaches them to the same player, role and score, and sends a full snapshot: strokes, round state, remaining time, and the word if they're an artist.
- If the grace period runs out, the player is removed, and if needed we apply the M3 rule for artists dropping below 2.
- **Tests:** an integration test where a client disconnects mid-round and reconnects with its token, then gets the same role and a snapshot that matches the current strokes and time.

### M7: Hardening and documentation
- Input limits (message size, points per batch, name and guess length), basic per-client rate limiting, cleanup of idle rooms, and graceful shutdown.
- README with how to run, play and test.

## Verification (end to end)
- `go test -race ./...` passes: unit tests for matching, scoring and state transitions, plus integration tests (a) stroke fan-out and concurrent merge and (b) a correct guess ending the round for everyone, plus the reconnect test.
- `go run ./cmd/server`, then open 3 or more tabs: join a room, play through a win and a timeout, and refresh a tab mid-round to check it rejoins.

## Next step after approval
Write this plan verbatim to `PLAN.md` in the repo root. Then stop and wait for go-ahead on M0. Don't commit, since nothing has been verified yet; I'll ask whether to commit `PLAN.md` together with `doodle-spec.md`.

---

# Feature 2: Round-history persistence

PRD: `tasks/prd-round-history.md` (approved 2026-12-20). Integration branch: `staging`. One branch per milestone (`milestone/<name>`), each merged into `staging` via PR after verify + review.

| # | Milestone | Branch | User stories | Status |
|---|-----------|--------|--------------|--------|
| H1 | Playwright harness, test-only timing flags, failing specs | `milestone/e2e-harness` | US-001..US-004 (specs) | done (PR #1) |
| H2 | `internal/history` store: memory + JSONL file, retention, compaction, flush on close | `milestone/history-store` | US-002 | done (PR #2) |
| H3 | Wire history into game/room, `/api/rooms/{code}/history`, `-history-file` flag | `milestone/history-wiring` | US-001, US-002, US-003 | done (PR #3) |
| H4 | In-game History panel | `milestone/history-ui` | US-004 | done (PR #4) |

### H1: e2e harness
- Add Playwright (`package.json`, `playwright.config.js`) in the repo root. Specs go in `e2e/*.spec.js`, next to the existing chromedp Go test.
- Add server flags `-round` and `-intermission` (durations) so specs can play short rounds.
- Write one spec per user story. The specs fail until H3/H4 land.

### H2: history store
- `history.Record`, `Store` interface, `NewMemory`, `OpenFile`. The file store's writer goroutine is fed by a buffered channel.
- Unit tests: retention, newest-first ordering, room case-insensitivity, reload across instances, corrupt trailing line, compaction, idempotent Close, `-race` concurrency.

### H3: wiring
- `game.RoundResult` gains `StartedAt`/`EndedAt`. The room snapshots the artists at round start and appends a record in `roundEnded`.
- `room.Config.History` and `Hub.History()`. `GET /api/rooms/{code}/history?limit=N`.
- The `-history-file` flag (default `data/history.jsonl`) closes the store after `hub.Shutdown`. `data/` is gitignored.
- Playwright `webServer` passes a throwaway `-history-file` (H1 review finding #1; it can't be added before the flag exists).
- Integration tests for win, loss and abort records, no duplicate on resume, and the API (400/empty/limit).

### H4: UI
- A History button in the top bar, and a panel (drawer over the canvas) loaded from the API, refreshed on `round_over`. Escape closes it. Text is rendered with `textContent` only.
