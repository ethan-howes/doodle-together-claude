Build a real-time multiplayer drawing/guessing game in Go:

- Players join a room via a room code + display name
- A round needs at least 2 "artists" + 1 "guesser" (with more players,
  multiple guessers); roles are assigned by the server and rotate each
  round so everyone gets a turn in each role
- Each round, the server picks a secret word and shows it only to the
  artists — guessers never see it
- The two (or more) artists share ONE canvas and can draw simultaneously.
  Their strokes must merge correctly in real time on every client's screen
  — no stroke should silently overwrite or corrupt another artist's work,
  even when both are drawing at the exact same moment
- Guessers see the canvas updating live via WebSocket (but not the word)
  and submit guesses via a chat box. The first correct guess (trimmed,
  case-insensitive match, reasonable typo tolerance) ends the round as a
  win for everyone in that room
- A round timer (90s). If no correct guess before it runs out, the round
  ends as a loss and the word is revealed to everyone
- Score tracking across rounds: points to the guesser who got it right,
  and to the artists for a successful round
- A real HTML5 canvas frontend: freehand mouse/touch drawing, a player
  list showing names/roles/scores, a round timer, and a guess/chat box —
  this needs to actually be playable, not just an API
- A basic reconnect story: if a player refreshes mid-round, they rejoin
  the same room/round rather than losing their spot
- Tests: unit tests for guess-matching, scoring, and round/role state
  transitions, plus an integration test that opens multiple simulated
  WebSocket clients and verifies (a) strokes from one artist are received
  correctly by all other clients, and (b) a correct guess actually ends
  the round for everyone
