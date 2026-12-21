package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"doodle-together/internal/history"
	"doodle-together/internal/room"
)

// roundsIn waits until the store holds exactly n rounds for code and
// returns them, newest first. (Records are appended before round_over is
// sent, so this normally returns at once; waiting also catches a
// duplicate appended later.)
func roundsIn(t *testing.T, s history.Store, code string, n int) []history.Record {
	t.Helper()
	deadline := time.Now().Add(waitTimeout)
	for {
		got := s.List(code, 0)
		if len(got) == n {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("room %s has %d history records, want %d: %+v", code, len(got), n, got)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func names(ps []history.Person) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = p.Name
	}
	slices.Sort(out)
	return out
}

// playerName maps a test client to its display name ("P1".."Pn", in dial
// order), which is what history records.
func playerName(tb table, c *tclient) string {
	for i, x := range tb.all {
		if x == c {
			return fmt.Sprintf("P%d", i+1)
		}
	}
	return ""
}

func TestHistoryRecordsWin(t *testing.T) {
	store := history.NewMemory(history.Options{})
	ts, _ := newTestServer(t, wordsCfg(room.Config{Intermission: time.Hour, History: store}, "zeppelin"))
	tb := startRound(t, ts, "hwin", 4)
	g := tb.guessers[0]
	g.send(chat("zeppelin"))
	g.waitFor(room.OutRoundOver)

	rec := roundsIn(t, store, "hwin", 1)[0]
	if rec.Room != "HWIN" || rec.Round != 1 || rec.Word != "zeppelin" || rec.Outcome != history.OutcomeWin {
		t.Fatalf("record: %+v", rec)
	}
	if rec.Winner == nil || rec.Winner.ID != g.id || rec.Winner.Name != playerName(tb, g) {
		t.Fatalf("winner: %+v", rec.Winner)
	}
	wantArtists := []string{playerName(tb, tb.artists[0]), playerName(tb, tb.artists[1])}
	slices.Sort(wantArtists)
	if got := names(rec.Artists); !slices.Equal(got, wantArtists) {
		t.Fatalf("artists %v, want %v", got, wantArtists)
	}
	pts := map[string]int{}
	for _, a := range rec.Points {
		pts[a.ID] = a.Points
		if a.Name == "" {
			t.Fatalf("award without a name: %+v", a)
		}
	}
	if len(pts) != 3 || pts[g.id] != 100 || pts[tb.artists[0].id] != 50 || pts[tb.artists[1].id] != 50 {
		t.Fatalf("points: %+v", rec.Points)
	}
	if rec.Points[0].ID != g.id || rec.Points[1].Name > rec.Points[2].Name {
		t.Fatalf("points not sorted (highest first, then by name): %+v", rec.Points)
	}
	if rec.EndedAt.Before(rec.StartedAt) || rec.DurationMs != rec.EndedAt.Sub(rec.StartedAt).Milliseconds() {
		t.Fatalf("times: %v → %v (%dms)", rec.StartedAt, rec.EndedAt, rec.DurationMs)
	}
}

func TestHistoryRecordsTimeout(t *testing.T) {
	store := history.NewMemory(history.Options{})
	cfg := wordsCfg(room.Config{TickInterval: 10 * time.Millisecond, RoundDuration: 150 * time.Millisecond,
		Intermission: time.Hour, History: store}, "kettle")
	ts, _ := newTestServer(t, cfg)
	tb := startRound(t, ts, "hloss", 3)
	tb.all[0].waitFor(room.OutRoundOver)

	rec := roundsIn(t, store, "hloss", 1)[0]
	if rec.Outcome != history.OutcomeLoss || rec.Word != "kettle" || rec.Winner != nil || len(rec.Points) != 0 || rec.Points == nil {
		t.Fatalf("record: %+v", rec)
	}
	if rec.DurationMs < 150 {
		t.Fatalf("duration %dms, want >= 150", rec.DurationMs)
	}
	if len(rec.Artists) != 2 {
		t.Fatalf("artists: %+v", rec.Artists)
	}
}

// An artist who leaves (grace period over) aborts the round; the record
// still names them as an artist.
func TestHistoryRecordsAbortWithDepartedArtist(t *testing.T) {
	store := history.NewMemory(history.Options{})
	ts, _ := newTestServer(t, room.Config{TickInterval: 10 * time.Millisecond, ReconnectGrace: 50 * time.Millisecond,
		Intermission: time.Hour, History: store})
	tb := startRound(t, ts, "habort", 3)
	gone := tb.artists[0]
	gone.conn.CloseNow()
	ro := tb.guessers[0].waitFor(room.OutRoundOver)
	if ro.str("outcome") != "aborted" {
		t.Fatalf("round_over: %v", ro)
	}

	rec := roundsIn(t, store, "habort", 1)[0]
	if rec.Outcome != history.OutcomeAborted || rec.Winner != nil || len(rec.Points) != 0 || rec.Word != tb.word {
		t.Fatalf("record: %+v", rec)
	}
	if !slices.ContainsFunc(rec.Artists, func(p history.Person) bool { return p.ID == gone.id && p.Name == playerName(tb, gone) }) {
		t.Fatalf("departed artist missing from %+v", rec.Artists)
	}
}

// A player who reconnects during the results screen is re-sent round_over;
// that must not record the round again. The next round gets its own record.
func TestHistoryNoDuplicateOnResume(t *testing.T) {
	store := history.NewMemory(history.Options{})
	cfg := wordsCfg(room.Config{TickInterval: 10 * time.Millisecond, Intermission: 400 * time.Millisecond,
		RoundDuration: time.Hour, History: store}, "rocket", "banjo")
	ts, _ := newTestServer(t, cfg)
	tb := startRound(t, ts, "hdup", 3)
	g := tb.guessers[0]
	g.send(chat("rocket"))
	g.waitFor(room.OutRoundOver)
	g.conn.CloseNow()
	back := dial(t, ts, "hdup", "x", "token", g.welcome.str("token"))
	back.waitFor(room.OutRoundOver)
	roundsIn(t, store, "hdup", 1)

	// Round 2 starts after the intermission and is won too.
	st := back.waitFor(room.OutState, func(m msg) bool { return m.str("phase") == "playing" && m["round"] == 2.0 })
	var guesser *tclient
	for _, c := range append(tb.others(g), back) {
		if roleOf(st, c.id) == "guesser" {
			guesser = c
		}
	}
	if guesser == nil {
		t.Fatal("no guesser in round 2")
	}
	guesser.send(chat("banjo"))
	guesser.waitFor(room.OutRoundOver)
	got := roundsIn(t, store, "hdup", 2)
	if got[0].Round != 2 || got[0].Word != "banjo" || got[1].Round != 1 {
		t.Fatalf("history: %+v", got)
	}
}

// End to end through the HTTP API, with a file-backed store reopened as a
// "restarted server" would.
func TestHistoryAPIAndPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "h.jsonl")
	store, err := history.OpenFile(path, history.Options{Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	ts, _ := newTestServer(t, wordsCfg(room.Config{Intermission: time.Hour, History: store}, "lantern"))
	tb := startRound(t, ts, "hapi", 3)
	tb.guessers[0].send(chat("lantern"))
	tb.guessers[0].waitFor(room.OutRoundOver)
	roundsIn(t, store, "hapi", 1)

	var body struct {
		Room   string           `json:"room"`
		Rounds []history.Record `json:"rounds"`
	}
	resp, err := http.Get(ts.URL + "/api/rooms/hapi/history")
	if err != nil {
		t.Fatal(err)
	}
	json.NewDecoder(resp.Body).Decode(&body)
	resp.Body.Close()
	if resp.StatusCode != 200 || body.Room != "HAPI" || len(body.Rounds) != 1 || body.Rounds[0].Word != "lantern" {
		t.Fatalf("GET history: %d %+v", resp.StatusCode, body)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	reopened, err := history.OpenFile(path, history.Options{Logf: t.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.List("hapi", 0); len(got) != 1 || got[0].Word != "lantern" || got[0].Winner == nil {
		t.Fatalf("after reopen: %+v", got)
	}
}

// The record is in the store by the time anyone hears the round is over,
// so a client refreshing history on round_over always sees it.
func TestHistoryRecordedBeforeRoundOver(t *testing.T) {
	store := history.NewMemory(history.Options{})
	ts, _ := newTestServer(t, wordsCfg(room.Config{Intermission: time.Hour, History: store}, "zeppelin"))
	tb := startRound(t, ts, "hord", 3)
	tb.guessers[0].send(chat("zeppelin"))
	tb.artists[0].waitFor(room.OutRoundOver)
	if got := store.List("hord", 0); len(got) != 1 {
		t.Fatalf("history at round_over: %d records, want 1", len(got))
	}
}

// Players leaving after the round ended (during the results screen) don't
// add or change records: the round already has its one record.
func TestHistoryLeavingAfterRoundEnds(t *testing.T) {
	store := history.NewMemory(history.Options{})
	ts, _ := newTestServer(t, wordsCfg(room.Config{TickInterval: 10 * time.Millisecond, ReconnectGrace: 30 * time.Millisecond,
		Intermission: time.Hour, History: store}, "zeppelin"))
	tb := startRound(t, ts, "hleave", 3)
	g := tb.guessers[0]
	g.send(chat("zeppelin"))
	g.waitFor(room.OutRoundOver)
	before := roundsIn(t, store, "hleave", 1)[0]

	// The winner and an artist leave for good during the intermission.
	g.conn.CloseNow()
	tb.artists[0].conn.CloseNow()
	tb.artists[1].waitFor(room.OutSystem, func(m msg) bool { return m.str("kind") == "leave" })
	tb.artists[1].waitFor(room.OutSystem, func(m msg) bool { return m.str("kind") == "leave" })

	// The "leave" notice goes out just before the removal is applied, so
	// give the room a moment to finish it before checking nothing changed.
	time.Sleep(50 * time.Millisecond)
	after := roundsIn(t, store, "hleave", 1)[0]
	if after.Outcome != history.OutcomeWin || after.Winner == nil || after.Winner.Name != before.Winner.Name ||
		len(after.Points) != 3 || len(after.Artists) != 2 {
		t.Fatalf("record changed after players left:\nbefore %+v\nafter  %+v", before, after)
	}
}

func TestHubDefaultsToMemoryHistory(t *testing.T) {
	ts, hub := newTestServer(t, wordsCfg(room.Config{Intermission: time.Hour}, "zeppelin"))
	if hub.History() == nil {
		t.Fatal("no default history store")
	}
	tb := startRound(t, ts, "hdef", 3)
	tb.guessers[0].send(chat("zeppelin"))
	tb.guessers[0].waitFor(room.OutRoundOver)
	roundsIn(t, hub.History(), "hdef", 1)
}
