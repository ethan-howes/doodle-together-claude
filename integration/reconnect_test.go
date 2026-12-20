package integration

import (
	"reflect"
	"strings"
	"testing"
	"time"

	"doodle-together/internal/room"
)

func playerField(state msg, id, field string) any {
	for _, raw := range state["players"].([]any) {
		p := raw.(map[string]any)
		if p["id"] == id {
			return p[field]
		}
	}
	return nil
}

// TestReconnectMidRound is the plan's reconnect test: an artist drops
// mid-round and comes back with its token. It gets the same player, role
// and score, the canvas including its own stroke, the word, and the time
// left; the others see it go offline and come back; the round never stopped.
func TestReconnectMidRound(t *testing.T) {
	ts, _ := newTestServer(t, wordsCfg(room.Config{TickInterval: 20 * time.Millisecond}, "rocket"))
	tb := startRound(t, ts, "rejoin", 3)
	artist, watcher := tb.artists[0], tb.guessers[0]
	token := artist.welcome.str("token")
	if len(token) != 32 {
		t.Fatalf("token %q", token)
	}

	pts := []room.Point{{0.1, 0.2}, {0.3, 0.4}}
	artist.send(strokeStart(1))
	artist.send(strokePoints(1, pts...))
	artist.send(strokeEnd(1))
	watcher.waitFor(room.OutStrokeEnd)
	before := watcher.waitFor(room.OutTick)

	artist.conn.CloseNow()
	st := watcher.waitFor(room.OutState, func(m msg) bool { return playerField(m, artist.id, "connected") == false })
	if playerField(st, artist.id, "role") != "artist" || st.str("phase") != "playing" {
		t.Fatalf("offline artist lost its role or the round stopped: %v", st)
	}

	back := dial(t, ts, "rejoin", "ignored-on-resume", "token", token)
	if back.id != artist.id || back.welcome["resumed"] != true || back.welcome.str("token") != token {
		t.Fatalf("resume welcome: %v (want player %s)", back.welcome, artist.id)
	}
	snap := back.waitFor(room.OutSnapshot)
	strokes := snap["strokes"].([]any)
	if len(strokes) != 1 || !reflect.DeepEqual(points(msg(strokes[0].(map[string]any))), pts) {
		t.Fatalf("snapshot after resume: %v", strokes)
	}
	mine := back.waitFor(room.OutState)
	if roleOf(mine, back.id) != "artist" || mine.str("word") != "rocket" || mine.str("phase") != "playing" ||
		playerField(mine, back.id, "name") != "P"+back.id[1:] {
		t.Fatalf("resumed state: %v", mine)
	}
	if left := mine["timeLeftMs"].(float64); left <= 0 || left > before["timeLeftMs"].(float64) {
		t.Fatalf("timeLeftMs %v (was %v before the drop)", left, before["timeLeftMs"])
	}
	watcher.waitFor(room.OutState, func(m msg) bool { return playerField(m, artist.id, "connected") == true })
	watcher.waitFor(room.OutSystem, func(m msg) bool { return m.str("text") == "P"+artist.id[1:]+" is back" })

	// It can keep drawing, continuing its stroke numbering.
	back.send(strokeStart(2))
	if s := watcher.waitFor(room.OutStrokeStart); s.str("id") != room.StrokeID(artist.id, 2) {
		t.Fatalf("stroke after resume: %v", s)
	}
}

// TestScoreSurvivesReconnect: points earned before a drop are still there.
func TestScoreSurvivesReconnect(t *testing.T) {
	ts, _ := newTestServer(t, wordsCfg(room.Config{Intermission: time.Hour}, "rocket"))
	tb := startRound(t, ts, "score", 3)
	g := tb.guessers[0]
	g.send(chat("rocket"))
	g.waitFor(room.OutRoundOver)
	g.conn.CloseNow()
	tb.artists[0].waitFor(room.OutState, func(m msg) bool { return playerField(m, g.id, "connected") == false })

	back := dial(t, ts, "score", "x", "token", g.welcome.str("token"))
	// The results screen is restored too.
	if ro := back.waitFor(room.OutRoundOver); ro.str("winner") != g.id {
		t.Fatalf("round_over on resume: %v", ro)
	}
	st := back.waitFor(room.OutState)
	if playerField(st, g.id, "score") != 100.0 || st.str("phase") != "round_over" {
		t.Fatalf("state after resume: %v", st)
	}
}

// TestGraceExpiry: a player who doesn't come back in time is removed (here
// an artist, so the round is aborted), and their old token no longer
// resumes anything.
func TestGraceExpiry(t *testing.T) {
	cfg := room.Config{TickInterval: 10 * time.Millisecond, ReconnectGrace: 150 * time.Millisecond}
	ts, _ := newTestServer(t, cfg)
	tb := startRound(t, ts, "expire", 3)
	artist, watcher := tb.artists[0], tb.guessers[0]
	token := artist.welcome.str("token")
	artist.conn.CloseNow()

	ro := watcher.waitFor(room.OutRoundOver)
	if ro.str("outcome") != "aborted" {
		t.Fatalf("round_over %v", ro)
	}
	st := watcher.waitFor(room.OutState, func(m msg) bool { return len(m["players"].([]any)) == 2 })
	if playerField(st, artist.id, "id") != nil {
		t.Fatalf("expired player still listed: %v", st)
	}
	again := dial(t, ts, "expire", "Newcomer", "token", token)
	if again.id == artist.id || again.welcome["resumed"] == true {
		t.Fatalf("expired token resumed the old player: %v", again.welcome)
	}
}

// TestNameReservedWhileOffline: nobody can take an offline player's name.
func TestNameReservedWhileOffline(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	a := dial(t, ts, "reserve", "Sam")
	b := dial(t, ts, "reserve", "Kim")
	a.conn.CloseNow()
	b.waitFor(room.OutState, func(m msg) bool { return playerField(m, a.id, "connected") == false })
	c := dialRaw(t, ts, "reserve", "sam")
	c.waitFor(room.OutError)
}

// TestSecondConnectionReplacesFirst: opening the same session twice (e.g.
// a duplicated tab) keeps one player; the older connection is closed with
// the "replaced" code so its client knows not to reconnect.
func TestSecondConnectionReplacesFirst(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	first := dial(t, ts, "dupe", "Sam")
	other := dial(t, ts, "dupe", "Kim")
	second := dial(t, ts, "dupe", "Sam", "token", first.welcome.str("token"))
	if second.id != first.id {
		t.Fatalf("got player %s, want %s", second.id, first.id)
	}
	if code := first.closedWith(); code != room.CloseReplaced {
		t.Fatalf("first connection closed with %d, want %d", code, room.CloseReplaced)
	}
	st := other.waitFor(room.OutState, func(m msg) bool { return playerField(m, first.id, "connected") == true })
	if n := len(st["players"].([]any)); n != 2 {
		t.Fatalf("%d players, want 2", n)
	}
	// The replaced connection's close must not mark the player offline.
	second.send(chat("still here"))
	for _, f := range other.collect([]string{room.OutState}, func(m msg) bool { return m.str("text") == "still here" }) {
		if playerField(f, first.id, "connected") == false {
			t.Fatal("player shown offline after its old connection was replaced")
		}
	}
}

// TestResumedGuesserNeverSeesWord: a guesser who drops and resumes still
// gets only the hint, and no frame it ever receives contains the word.
func TestResumedGuesserNeverSeesWord(t *testing.T) {
	ts, _ := newTestServer(t, wordsCfg(room.Config{}, "zeppelin"))
	tb := startRound(t, ts, "gsecret", 3)
	g := tb.guessers[0]
	g.conn.CloseNow()
	tb.artists[0].waitFor(room.OutState, func(m msg) bool { return playerField(m, g.id, "connected") == false })
	back := dial(t, ts, "gsecret", "x", "token", g.welcome.str("token"))
	st := back.waitFor(room.OutState)
	if roleOf(st, back.id) != "guesser" || st.str("word") != "" || st.str("hint") == "" {
		t.Fatalf("resumed guesser state: %v", st)
	}
	back.send(chat("sync"))
	back.waitFor(room.OutChat)
	for _, f := range append(g.rawFrames(), back.rawFrames()...) {
		if strings.Contains(f, "zeppelin") {
			t.Fatalf("guesser received the word: %s", f)
		}
	}
}

// TestTokenOnlyGoesToOwner: no client ever receives another's token.
func TestTokenOnlyGoesToOwner(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	tb := startRound(t, ts, "tokens", 4)
	tb.all[0].send(chat("sync"))
	for _, c := range tb.all {
		c.waitFor(room.OutChat)
	}
	for _, c := range tb.all {
		for _, o := range tb.all {
			if o == c {
				continue
			}
			for _, f := range c.rawFrames() {
				if strings.Contains(f, o.welcome.str("token")) {
					t.Fatalf("%s received %s's token", c.id, o.id)
				}
			}
		}
	}
}

// TestDropAcrossRoundBoundary: a player offline when the next round starts
// gets no role then, but on returning mid-round becomes a guesser and can
// win, like someone joining mid-round.
func TestDropAcrossRoundBoundary(t *testing.T) {
	cfg := wordsCfg(room.Config{TickInterval: 10 * time.Millisecond, RoundDuration: 300 * time.Millisecond,
		Intermission: 100 * time.Millisecond}, "rocket", "banana")
	ts, _ := newTestServer(t, cfg)
	tb := startRound(t, ts, "boundary", 4)
	g := tb.guessers[0]
	g.conn.CloseNow()
	watcher := tb.artists[0]
	st := watcher.waitFor(room.OutState, func(m msg) bool { return m["round"] == 2.0 && m.str("phase") == "playing" })
	if r := playerField(st, g.id, "role"); r != "" {
		t.Fatalf("offline player got role %v at round start", r)
	}
	back := dial(t, ts, "boundary", "x", "token", g.welcome.str("token"))
	mine := back.waitFor(room.OutState)
	if roleOf(mine, back.id) != "guesser" {
		t.Fatalf("returning player role %q", roleOf(mine, back.id))
	}
	back.send(chat("banana"))
	if ro := back.waitFor(room.OutRoundOver); ro.str("winner") != back.id || ro.str("outcome") != "win" {
		t.Fatalf("round_over %v", ro)
	}
}

// TestExpiredSessionIsFlagged: resuming a session that expired joins as a
// new player and says so.
func TestExpiredSessionIsFlagged(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{TickInterval: 10 * time.Millisecond, ReconnectGrace: 30 * time.Millisecond})
	a := dial(t, ts, "stale", "Sam")
	b := dial(t, ts, "stale", "Kim")
	a.conn.CloseNow()
	b.waitFor(room.OutSystem, func(m msg) bool { return m.str("kind") == "leave" })
	again := dial(t, ts, "stale", "Sam", "token", a.welcome.str("token"))
	if again.welcome["sessionExpired"] != true || again.welcome["resumed"] == true || again.id == a.id {
		t.Fatalf("welcome %v", again.welcome)
	}
}

// TestResumeIgnoresName: a valid token resumes even with a bad name; a bad
// name without a valid token is refused.
func TestResumeIgnoresName(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	a := dial(t, ts, "noname", "Sam")
	back := dial(t, ts, "noname", "", "token", a.welcome.str("token"))
	if back.id != a.id {
		t.Fatalf("resume with empty name gave player %s", back.id)
	}
	dialRaw(t, ts, "noname", "", "token", "bogus").waitFor(room.OutError)
}

// TestReplacedMidStrokeEndsStroke: a connection replaced while drawing has
// its open stroke finished, so it doesn't linger as active.
func TestReplacedMidStrokeEndsStroke(t *testing.T) {
	ts, _ := newTestServer(t, room.Config{})
	tb := startRound(t, ts, "midstroke", 3)
	artist, watcher := tb.artists[0], tb.guessers[0]
	artist.send(strokeStart(1))
	artist.send(strokePoints(1, room.Point{0.5, 0.5}))
	watcher.waitFor(room.OutStrokePoints)
	dial(t, ts, "midstroke", "x", "token", artist.welcome.str("token"))
	if e := watcher.waitFor(room.OutStrokeEnd); e.str("id") != room.StrokeID(artist.id, 1) {
		t.Fatalf("stroke_end %v", e)
	}
}
