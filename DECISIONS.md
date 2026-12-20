# Decisions log

Judgment calls I made while building autonomously, with the reasoning, so they can be reviewed later.

## Tooling / workflow
- **Module path** is `doodle-together` (not a `github.com/...` path), because I don't know the GitHub remote. Change it with `go mod edit -module` if the project gets published.
- **Lint** is `go vet` + `gofmt -l`, because no third-party linter (golangci-lint/staticcheck) is installed and I didn't want to add tooling without asking.
- **verify/review/docs agents:** these didn't load at first (no `name:` frontmatter). For M0 I ran `make verify` by hand. The user fixed the frontmatter during M1, and from then on the real `verify`, `review` and `docs` agents are used.

## Networking / canvas (M1–M2)
- **Join uses query params** (`/ws?room=&name=[&token=]`) instead of a separate `join` message. The upgrade happens first and errors are sent as an `error` frame before closing, because browsers can't read the body of a failed HTTP upgrade.
- **Room codes** are 1–12 ASCII letters/digits, case-insensitive (stored upper-case). Leaving the code blank on the join screen generates a 4-letter code.
- **Display names** must be unique per room (case-insensitive). A duplicate is refused rather than silently renamed, so the player list stays unambiguous.
- **Stroke IDs are `<playerID>:<seq>`, built by the server** from the sender's player ID. A client can only address its own strokes, so ownership is enforced by construction.
- **The sender doesn't get its own stroke frames echoed back.** It already drew them locally. Its own `stroke_clear` *is* echoed, since that's the confirmation.
- **"Clear" only clears your own strokes**, never your co-artist's. A shared "clear all" would let one artist wipe the other's work, which the spec rules out ("no stroke should silently overwrite … another artist's work").
- **Stacking order = the order strokes started at the server.** Live incremental drawing can briefly layer overlapping simultaneous strokes differently, but any full redraw (resize, snapshot) uses the server order, so every client ends up identical.
- **Limits:** 512 points/batch, 20k points/stroke, 5k strokes and 200k points per canvas, 8 concurrent strokes per player, 64 KB per frame. Points are clamped to [0,1] and must be exactly `[x,y]`.
- **Slow clients:** the per-client queue holds 512 frames. A client that overflows it is disconnected (and treated like any other disconnect) instead of stalling the room.

## Game rules (M3–M4)
- **Starting:** a round needs 3+ *connected* players (2 artists + 1 guesser). The first round starts when a player presses **Start**, which avoids a surprise start while friends are still joining. After that, rounds follow automatically after a 6s results screen, as long as there are still enough players. Otherwise the game returns to the lobby.
- **Artists per round:** always 2, even with more players (the spec says "at least 2"). Everyone else guesses.
- **Rotation:** round *k*'s artists are the 2 connected players starting at offset `2k mod n` in join order. Within *n* rounds, everyone is both artist and guesser, for any *n* ≥ 3 (tested for 3–9). Joins and leaves shift the rotation, which is acceptable.
- **Mid-round joiners** become guessers immediately and can score.
- **Typo tolerance:** after normalizing (lower-case, punctuation stripped, whitespace/hyphen/underscore collapsed), use Levenshtein distance: 0 edits for words ≤3 letters, 1 for 4–7, 2 for 8+. One edit beyond that gets a private "close!" hint, for words of 4+ letters only.
- **Close guesses aren't shown to other players** (only to the guesser, with the hint), because a near-miss would leak most of the word. Ordinary wrong guesses are shown as chat. A correct guess is never shown; everyone sees "X guessed it!" instead.
- **Artists can chat**, but a message that would give the word away is blocked with a private notice. That means any run of words that would count as a correct guess, or, for words of 4+ letters, the word hidden inside a longer string ("pineapples", "i c e cream"). Short words (≤3) only match as whole words, so "cat" doesn't block "concatenate".
- **Round deadlines use a precise timer** that fires at the deadline. The 1s ticker only resyncs countdowns, so rounds end on time rather than up to a tick late.
- **When a round ends mid-stroke**, the server finishes that stroke for everyone and keeps it. Late points or ends for it from the artist are ignored silently, not rejected, so the artist's own screen keeps it too.
- **Scoring:** +100 for the guesser who's right, +50 for each artist on a win, nothing on a timeout. Artists who are briefly disconnected still get their points.
- **A guess arriving after the deadline** can't win. The round expires as a loss first.
- **Stroke and point budgets are per player** (2,500 strokes and 100k points each per round). A shared room budget would let one artist exhaust it and get the partner's strokes rejected.
- **`stroke_start` is echoed to its author** (points and ends aren't). That's what lets an artist's client learn the server's stacking order for its own strokes. Clients repaint from the log whenever live painting may have layered strokes differently, so everyone converges on an identical picture.
- **Rejected stroke messages name the stroke** (`error.stroke`), and the client drops its locally drawn copy so it never diverges silently.
- **A player leaving mid-round** (after the reconnect grace period, from M6 on): if fewer than 2 artists or 0 guessers remain, the round is **aborted**. Nobody scores, the word is revealed, and the usual intermission follows. We abort rather than pause, because a paused round with a missing artist could stall indefinitely, and replacing the artist mid-drawing would hand the word to a former guesser. If enough players remain, the round keeps going.
- **Nobody draws in the lobby**, so the canvas is only touched during rounds. It's cleared at each round start and stays visible during the results screen.
- **Guessers see a hint of the word's shape**: one underscore per letter, with word gaps kept (`_ _ _   _ _ _ _ _`). That's standard for the genre and reveals only the length.
- **Timer sync:** state carries `timeLeftMs`, plus a `tick` resync every tick interval (1s). Clients interpolate locally, so clock skew between server and browser doesn't matter.
- **A guess that contains the word** ("is it a rocket?") counts as correct. The guesser clearly got it, and showing the line to others would leak the answer.
- **Chat sent right at a phase boundary** is judged after the server settles the clock. A guess typed during one round but arriving after the next round has started is judged against the new round (and the sender's new role). That's rare, harmless, and avoids keeping stale rounds around.
- **Chat cleaning:** whitespace of any kind becomes a plain space, and all other non-printable characters (control, zero-width, bidi overrides) are dropped. Max 200 characters.

## Frontend / testing (M5)
- **Browser end-to-end test** (`e2e/`, `make e2e`) drives three real headless Chrome instances through a round: join, start, both artists drawing at the same time, the guesser seeing both drawings, a correct guess, and the result and scores in every browser. It sits behind the `e2e` build tag so `make verify` doesn't require Chrome. It uses one Chrome process per player, because background tabs in a shared window get their input and rendering throttled.
- **chromedp is pinned to v0.16.0** (test-only dependency). v0.17+ redesigned the API around generic `Action[T]`. The classic API is stable and well documented, and the dependency never ships in the binary.
- **The display name is remembered** in `localStorage` for convenience. The room comes from the `?room=` invite link.
- **White is the eraser.** Instead of a separate eraser tool, artists paint white (labelled "white (eraser)"). That keeps the stroke model add-only.

## Reconnect (M6)
- **The session token is kept in `sessionStorage`, not `localStorage`** (the plan said localStorage). sessionStorage survives a refresh but is separate per tab, so two tabs in one browser can be two players, which you need for testing and for sharing a laptop. With localStorage, every tab would resume the same player and they'd keep replacing each other.
- **The grace period is 30s.** During it, the player stays in the list marked offline ("reconnecting…") and keeps their role, score and name (nobody else can take the name). An offline artist's round continues, and their partner can keep drawing. An offline guesser doesn't count toward starting the *next* round.
- **A resume reuses the player ID**, so stroke ownership and IDs carry over. The client continues its stroke numbering from the highest seq of its own strokes in the snapshot.
- **The same session opened twice** (e.g. a duplicated tab): the newer connection wins. The older one is closed with code 4001, and its client shows "opened in another tab" and doesn't auto-reconnect, so tabs don't ping-pong.
- **Auto-reconnect after a network drop:** exponential backoff from 0.5s up to 5s, for about 45s, which covers the grace period. If the server refuses the resume (session expired and the name taken), the client goes back to the join screen with the reason.
- **Tokens are 128-bit random hex**, sent as a query parameter on the WebSocket URL. That's fine for a game (encrypted under HTTPS). They're bearer secrets for a game seat, not authentication.
- **Resuming an expired session** (grace period over) joins as a *new* player if the name is free. The welcome is flagged `sessionExpired` and the client tells the user they're a new player (score reset). That beats refusing outright, which would just send the user to the join screen to type the same thing again.
- **A player offline when a round started** has no role in it. If they come back mid-round they become a guesser, the same as a brand-new mid-round joiner, so they can play and win instead of watching.

## Hardening (M7)
- **Message rate limit per connection:** 300 msgs/s, burst 600, enforced in the reader goroutine before anything reaches the room. That's roughly 10× what a fast pen sends (one points batch per 30ms per active stroke). A client over it is disconnected (1008) rather than having messages dropped. Silently dropping stroke messages would make that client's canvas diverge.
- **Chat rate limit per player:** 3/s, burst 8 (generous, so a fast guesser rattling off guesses isn't cut off). Excess lines are refused with a "slow down" notice. The connection stays.
- **Caps:** 16 players per room, counting offline players still within their grace period, whose seats are reserved. Resuming a seat is always allowed. and 500 live rooms per server. Both are configurable. Empty rooms close 30s after their last player is removed.
- **Graceful shutdown:** on SIGINT/SIGTERM the HTTP server stops accepting, then every room closes its clients with 1001 "going away". The browser treats that like a dropped connection and reconnects with backoff. Room state is in memory, so after a restart players come back as new players (and are told their session expired). Persisting rooms across restarts was out of scope.
- **Not verified on a real phone.** Touch input uses Pointer Events (tested via Chrome's mouse emulation) and the mobile layout was only reviewed in CSS.

## Round-history persistence (feature 2, built unattended)
PRD clarifying questions, answered by me because the user was away:
- **Q1 What is persisted? → completed rounds only** (room, round number, word, outcome win/timeout/abort, artists, winner, points awarded, start/end times). No stroke data or chat. Drawings would make the store huge, and chat is noisy and more privacy-sensitive.
- **Q2 Storage → an append-only JSON Lines file using only the stdlib** (`-history-file`, default `data/history.jsonl`; empty string disables it). SQLite would add either cgo or a large pure-Go dependency for what is an append-and-read-recent workload. JSONL is human-readable and easy to compact.
- **Q3 Who sees it? → players in the room, via an in-game "History" panel**, plus a read-only `GET /api/rooms/{code}/history` JSON endpoint. History is keyed by room code, so it is still there if the room is reopened after a restart.
- **Q4 Retention → the last 50 rounds per room**, compacted at startup and when the file grows past 2× the live record count. That keeps the file bounded without a background job.
- **Q5 Testing** → the CLAUDE.md workflow asks for Playwright specs per user story. The existing browser test is Go/chromedp (an M5 decision). I'm adding Playwright alongside it in `e2e/`, as the workflow requires, and leaving the chromedp test untouched.
- **Q6 Aborted rounds are recorded** (outcome `aborted`, no points), so the history shows every round that started.
- **Q7 Test-only flags** `-round` / `-intermission` on the server binary let the Playwright `webServer` play short rounds.
- **Process:** the user said they'd be away "for a while", which under CLAUDE.md is the limited-time case, so I stopped after the PRD for approval. The user approved the PRD as written on 2026-12-20, including assumptions A1–A7, and said to build without stopping. From then on, every milestone ran unattended.
- **Playwright runs on the system Google Chrome** (`channel: 'chrome'`), not Playwright's bundled Chromium. `npx playwright install --with-deps` needs root and doesn't support Fedora. Playwright's `webServer` builds the binary into `.e2e-bin/` (gitignored) and serves on port 18080 with 6s rounds. `reuseExistingServer` is off, so a dev server on that port can never be tested by mistake.
- **`dev-browser` was installed with `npm -g --prefix ~/.local`** because a plain global install needed root.
- **H1 "verify clean"** means: the Go suite passes, and Playwright runs with every spec failing only because the feature is missing (404s, unknown `-history-file` flag, missing `#history-btn`). The CLAUDE.md rule requires these specs to fail until the feature lands. From H3/H4 on, the matching specs must pass.
- **H1 skips `security-auditor`.** Its only production change is two duration flags read at startup (no auth, networking, user input or concurrency). H2–H4 do get the audit.
- **Spec players use separate browser contexts and `fill()`.** dev-browser exploration showed the join name is pre-filled from `localStorage`, so typing into a shared context appended names ("AnnBobCat").
- **H1 review follow-ups.** The specs now poll the API (`historyWithRounds`) instead of reading right after the result screen, and test `limit` and "live round hidden" with 2 rounds. The panel is watched from a player who doesn't press Start, so the drawer can't cover the Start button. US-002 uses a random port and always cleans up. Rounds are 10s for headroom. `-round`/`-intermission` reject values under 1s. **Deferred:** the throwaway `-history-file` for the shared test server moves to H3, because the flag doesn't exist yet and passing it now would stop the server from starting. Aborted rounds are tested in Go (H3), not Playwright, because an abort needs the 30s grace period to expire. The JSON and DOM contract the specs assert is now written into the PRD.
- **H2 review/audit follow-ups.**
  - A failed write (possibly mid-line) marks the file dirty, and the next write rewrites it from memory, including the failed records. Failed repairs back off for a minute, and `Close` reports one that never succeeded.
  - `Append` validates with the same rules as loading.
  - If the file can't be rewritten at startup, the store opens anyway and just terminates a cut-short line with a newline.
  - New files are 0600 and an existing file keeps its mode. Symlinked paths are refused (`O_NOFOLLOW`). Stale compaction temp files are removed on open.
  - Default room cap lowered from 2000 to 1000.
- **Accepted risk: history is readable by anyone who knows or guesses a room code** (security audit M1). That includes a new group reusing an old code, who will see the earlier group's names and play times. Scoping history to a room "instance" would break US-002 (a room reopened under the same code shows its history), which was the point of the feature. Display names are the only personal data, and they're already visible to anyone who joins that code. Mitigation: H3 rate-limits the API per client (IPv4 address or IPv6 /64; 10/s, burst 50). The H3 audit corrected my estimate: probing all 24^4 generated 4-letter codes takes one client about 9 hours, not two days. Hand-picked short codes fall much faster. It's a brake, not a lock, and the README tells operators so.
- **Accepted risk: someone cycling room codes can push other rooms' history out** (audit M2). Retention is a global LRU over 1000 rooms. Creating a record takes a full round with 3+ connected players, and there are at most 500 live rooms, so flooding is slow and visible. A per-IP room-creation limit is out of scope for this feature.
- **H3 review/audit follow-ups.**
  - The limiter keys IPv6 by /64, because rotating addresses within a /64 would otherwise reset the bucket. It tracks at most 100k clients and refuses new ones (fail closed) when full.
  - **No second hourly bucket.** The audit suggested one as optional, but Playwright's parallel and repeated runs all come from 127.0.0.1 and would trip it. The /64 keying closes the main bypass.
  - Record names come from the round-start snapshot, and points tie-break by name, then ID.
  - `hub.Shutdown` timing out now logs that late rounds may be missing from history. Waiting longer would hold up the process exit, which isn't worth it for a few records.
  - Player IDs in records are per room instance. The README says to use names; the UI never uses IDs.
- **History panel UX (H4 review follow-ups).**
  - The panel is a non-modal drawer, so opening it doesn't take focus away from chat. On desktop it sits above the results overlay on purpose: right after a round is when people look at it, and ✕ or Escape is one click away. Up to 980px wide it becomes a bottom sheet (65vh), because the canvas there is too short for a side drawer.
  - It refetches after a reconnect, in case a round ended during the gap.
  - It never shows another room's rows, even while loading.
  - On failure it shows an error with Retry instead of "No rounds played yet".
  - Times stay `HH:MM` as the PRD says, with the full date in the tooltip and `aria-label`, since rows can be from other days now that history survives restarts.
- **Not done, suggested follow-up: security headers on static files** (CSP `default-src 'self'`, `frame-ancestors 'none'`, `nosniff`, `Referrer-Policy: no-referrer`). Raised by the H4 audit as pre-existing and low severity. The page has no inline scripts or styles, so a strict CSP should be a small middleware. I left it out of this feature to keep scope.
