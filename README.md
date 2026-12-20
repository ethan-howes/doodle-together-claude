# Doodle Together

A real-time multiplayer drawing and guessing game in Go. In each round, **two artists share one canvas and draw at the same time** while everyone else watches live and races to guess the secret word in chat.

## Run it

```sh
make run            # or: go run ./cmd/server -addr :8080
```

Open <http://localhost:8080>, enter a name and either a room code or nothing (you'll get a new room). Use **Copy invite link** to bring friends in. With 3 or more players, press **Start game**.

Requires Go 1.26+. The frontend is plain HTML/CSS/JS embedded in the binary, so there's no build step and no Node.

## How a round works

- The server assigns **2 artists** and makes everyone else a **guesser**. Roles rotate every round, so over *n* rounds everyone draws and everyone guesses.
- Only the artists see the word. Guessers see its shape (`_ _ _ _ _ _`).
- Artists draw with mouse, touch or pen. Strokes from both artists merge live on every screen. **Clear mine** erases only your own strokes, never your partner's.
- Guessers type in the chat box. The first correct guess wins the round for the room. Matching ignores case, spacing and punctuation, and allows typos (1 for 4–7 letter words, 2 for 8+). A near miss gets a private "close!" hint.
- **Scoring:** +100 for the guesser who gets it, +50 for each artist. If the 90-second timer runs out, the word is revealed and nobody scores.
- **Refreshing or losing your connection** keeps your seat, role and score for 30 seconds. The page rejoins automatically.

## Round history

Each finished round (won, timed out or aborted) is recorded for its room. The newest 50 rounds per room are kept.

- **Storage:** records are appended to a JSON Lines file given by `-history-file`, which defaults to `data/history.jsonl` (created with owner-only permissions). Pass `-history-file ""` to keep history in memory only, so it is lost on restart. The `data/` directory is git-ignored.
- **Reading it:** `GET /api/rooms/{code}/history` returns the room's rounds, newest first. The optional `limit` must be a whole number from 1 to 50; anything else is a `400`. Requests are rate-limited per IP (`429` when exceeded). Anyone who knows a room code can read its history.

```sh
curl 'http://localhost:8080/api/rooms/ABCD/history?limit=1'
```

```json
{"room":"ABCD","rounds":[
  {"room":"ABCD","round":1,"word":"tractor","outcome":"win",
   "startedAt":"2026-12-20T12:00:00Z","endedAt":"2026-12-20T12:00:31Z","durationMs":31000,
   "artists":[{"id":"p1","name":"Ann"},{"id":"p2","name":"Bob"}],
   "winner":{"id":"p3","name":"Cat"},
   "points":[{"id":"p3","name":"Cat","points":100},{"id":"p1","name":"Ann","points":50},{"id":"p2","name":"Bob","points":50}]}
]}
```

`outcome` is `win`, `loss` (time ran out) or `aborted`. `winner` is omitted unless the outcome is `win`, and `points` and `artists` are always arrays.

Player `id`s (`p1`, `p2`…) are only meaningful within one record: a room that is recreated (after a restart, or once it has been empty for 30s) numbers its players from `p1` again. Use the names.

**Deploying:**
- Give `-history-file` an absolute path in a directory only the server's user can write to (a relative path is resolved against the working directory). The server refuses a symlinked history file.
- The API rate limit (10 requests/s, burst 50) is per client IPv4 address or IPv6 `/64`. It deliberately ignores `X-Forwarded-For`, which clients can forge, so behind a reverse proxy every player shares one limit. In that case, rate-limit `/api/` at the proxy instead.
- Anyone who knows or guesses a room code can read its history (as anyone can join it), and a group that reuses an old code sees the earlier group's rounds. Pick a less guessable code for private games.

The in-game **History** button (top bar) opens a panel listing the room's rounds, newest first. Each row shows the round number, the word, the outcome (Won, Time's up or Aborted), the local time it ended, who drew it, and who guessed it (won rounds only). The panel updates live when a round ends while it is open, and closes with ✕ or Escape.

## Test it

```sh
make verify   # build + go vet + gofmt check + go test -race ./...
make e2e      # plays two full rounds in three headless Chrome browsers (needs Chrome)
```

The server has two test-only flags, `-round` and `-intermission`, which set the round length and the pause between rounds (defaults 90s and 6s). The Playwright specs run the real binary with `-round 10s -intermission 4s` so they can finish quickly. Leave both at their defaults for a real game.

What the tests cover:

| Area | Where |
|---|---|
| Guess matching (case, whitespace, punctuation, typo tolerance, short words) | `internal/game/match_test.go` |
| Scoring, round and role state transitions, rotation fairness for 3–9 players | `internal/game/game_test.go` |
| Strokes from one artist reach every client, complete and in order | `integration/stroke_test.go` |
| Two artists drawing at the same moment: nothing lost, crossed or reordered, and every client agrees on stacking | `integration/merge_test.go` |
| A correct guess ends the round for everyone (2 artists + 2 guessers) | `integration/guess_test.go` |
| Guessers never receive the word, checked against every raw frame | `integration/game_test.go`, `reconnect_test.go` |
| Refresh or drop mid-round, then rejoin the same seat | `integration/reconnect_test.go`, `e2e/browser_test.go` |
| Rate limits, room/server caps, graceful shutdown | `integration/limits_test.go`, `internal/room/ratelimit_test.go` |
| A full game in real browsers (two rounds, simultaneous drawing, refresh) | `e2e/browser_test.go` |
| Round history: recording, survival across restart, the history API, and the History panel | `e2e/US-001-*.spec.js` through `e2e/US-004-*.spec.js` (Playwright, `npx playwright test`) |

## Design in one paragraph

Each room is a **single goroutine** (`internal/room`) that owns all of its state and handles events (joins, strokes, chat, timer) one at a time. That serialization gives every client the same total order. The game rules live in a pure, clock-free state machine (`internal/game`) that's tested without any networking. **A stroke is its own add-only object** with ID `<player>:<seq>`. The server builds the ID from the sender's identity, so an artist can only ever extend their own strokes. Two simultaneous artists' points can interleave freely but never mix, and late joiners get a snapshot of the full stroke log. Each client has its own writer goroutine and a bounded queue, so a slow client is dropped instead of stalling a room. The judgment calls behind all this are written up in [DECISIONS.md](DECISIONS.md), and the milestone plan is in [PLAN.md](PLAN.md).

```
cmd/server/        entrypoint (flags, graceful shutdown)
internal/server/   HTTP routes: /, /ws, /healthz
internal/room/     hub, room actor, WebSocket clients, canvas, protocol
internal/game/     rules: roles, rotation, timer, matching, scoring
internal/words/    embedded word list and shuffled deck
web/static/        embedded frontend (index.html, style.css, js/app.js, js/board.js)
integration/       multi-client WebSocket tests against the real server
e2e/               headless-browser test (build tag e2e)
```

## Limits

Rooms hold up to 16 players and a server up to 500 rooms. Each connection may send up to 300 messages/s and each player up to 3 chat lines/s. Each artist can put up to 100k points on a round's canvas. On SIGTERM the server tells every browser it's going away, and they reconnect when it's back. All of these are fields of `room.Config`.

## Protocol

Every WebSocket message is one JSON object with a `type` field. Connect to `/ws?room=CODE&name=NAME[&token=TOKEN]`.

- **Client → server:** `stroke_start {seq,color,width}`, `stroke_points {seq,pts:[[x,y],…]}`, `stroke_end {seq}`, `clear`, `start`, `chat {text}`.
- **Server → client:** `welcome {you,room,token,resumed?,sessionExpired?}`, `state` (built for each player; carries `word` only for artists, or for everyone after the round), `snapshot {strokes}`, `stroke_start|points|end`, `stroke_clear`, `tick`, `round_over`, `chat`, `system`, `error`.

Coordinates are normalized to 0–1. See `internal/room/protocol.go` for the exact shapes.
