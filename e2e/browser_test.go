//go:build e2e

// Package e2e plays a real game in headless Chrome against the in-process
// server. It needs Chrome installed, so it is behind the e2e build tag:
//
//	go test -tags e2e ./e2e/
//
// Set E2E_SCREENSHOTS=/some/dir to save a screenshot of every tab.
package e2e

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chromedp/cdproto/input"
	"github.com/chromedp/chromedp"

	"doodle-together/internal/game"
	"doodle-together/internal/room"
	"doodle-together/internal/server"
)

type tab struct {
	name string
	ctx  context.Context
}

func run(t *testing.T, tb tab, actions ...chromedp.Action) {
	t.Helper()
	ctx, cancel := context.WithTimeout(tb.ctx, 20*time.Second)
	defer cancel()
	if err := chromedp.Run(ctx, actions...); err != nil {
		t.Fatalf("%s: %v", tb.name, err)
	}
}

func eval[T any](t *testing.T, tb tab, js string) T {
	t.Helper()
	var out T
	run(t, tb, chromedp.Evaluate(js, &out))
	return out
}

// poll waits until the JS expression is truthy in the tab.
func poll(t *testing.T, tb tab, js string) {
	t.Helper()
	run(t, tb, chromedp.Poll(js, nil, chromedp.WithPollingInterval(50*time.Millisecond)))
}

// draw drags the mouse across the canvas along a zigzag in the given
// horizontal band (fractions of the canvas width).
func draw(tb tab, x0, x1 float64) error {
	ctx, cancel := context.WithTimeout(tb.ctx, 20*time.Second)
	defer cancel()
	var r struct{ X, Y, W, H float64 }
	if err := chromedp.Run(ctx, chromedp.Evaluate(
		`(() => { const b = document.getElementById("board").getBoundingClientRect(); return {X: b.x, Y: b.y, W: b.width, H: b.height}; })()`, &r)); err != nil {
		return err
	}
	pt := func(i int) (float64, float64) {
		f := float64(i) / 40
		y := 0.3
		if i%2 == 1 {
			y = 0.7
		}
		return r.X + r.W*(x0+(x1-x0)*f), r.Y + r.H*y
	}
	return chromedp.Run(ctx, chromedp.ActionFunc(func(ctx context.Context) error {
		x, y := pt(0)
		if err := input.DispatchMouseEvent(input.MousePressed, x, y).WithButton(input.Left).WithClickCount(1).Do(ctx); err != nil {
			return err
		}
		for i := 1; i <= 40; i++ {
			x, y = pt(i)
			if err := input.DispatchMouseEvent(input.MouseMoved, x, y).WithButton(input.Left).WithButtons(1).Do(ctx); err != nil {
				return err
			}
			time.Sleep(5 * time.Millisecond)
		}
		return input.DispatchMouseEvent(input.MouseReleased, x, y).WithButton(input.Left).WithClickCount(1).Do(ctx)
	}))
}

// inkIn counts non-white pixels of the board within a horizontal band.
func inkIn(t *testing.T, tb tab, x0, x1 float64) int {
	return eval[int](t, tb, fmt.Sprintf(`(() => {
		const c = document.getElementById("board"), g = c.getContext("2d");
		const x = Math.floor(c.width*%f), w = Math.max(1, Math.floor(c.width*(%f-%f)));
		const d = g.getImageData(x, 0, w, c.height).data;
		let n = 0;
		for (let i = 0; i < d.length; i += 4) if (d[i] < 200 || d[i+1] < 200 || d[i+2] < 200) n++;
		return n;
	})()`, x0, x1, x0))
}

type words []string

func (w *words) Next() string {
	next := (*w)[0]
	*w = append((*w)[1:], next)
	return next
}

// roles reads each tab's role from its banner once a round is under way.
func roles(t *testing.T, tabs []tab) (artists []tab, guesser tab) {
	t.Helper()
	for _, tb := range tabs {
		poll(t, tb, `/Draw|Guess:/.test(document.getElementById("word").textContent)`)
		if eval[bool](t, tb, `!!document.querySelector("#word .secret")`) {
			artists = append(artists, tb)
		} else {
			guesser = tb
		}
	}
	if len(artists) != 2 || guesser.ctx == nil {
		t.Fatalf("expected 2 artists and a guesser, got %d artists", len(artists))
	}
	return artists, guesser
}

// TestPlayGameInBrowser plays two rounds with three real browsers: a won
// round (both artists drawing at once, the guesser unable to draw, a wrong
// then a right guess) and, with roles rotated, a round lost on time.
func TestPlayGameInBrowser(t *testing.T) {
	chrome := ""
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser"} {
		if p, err := exec.LookPath(name); err == nil {
			chrome = p
			break
		}
	}
	if chrome == "" {
		t.Skip("Chrome/Chromium not installed")
	}

	w := words{"rocket", "banana"}
	cfg := room.Config{
		RoundDuration: 10 * time.Second,
		Intermission:  1500 * time.Millisecond,
		NewWords:      func() game.WordSource { return &w },
	}
	ts := httptest.NewServer(server.NewHandler(room.NewHub(cfg)))
	defer ts.Close()

	// One browser per player (like three real people): each is in the
	// foreground, so input and rendering aren't throttled, and they don't
	// share storage.
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.ExecPath(chrome), chromedp.WindowSize(1280, 900))
	if os.Geteuid() == 0 {
		opts = append(opts, chromedp.NoSandbox)
	}
	var tabs []tab
	// The third name is HTML: it must be shown as text, never parsed.
	for _, name := range []string{"Ada", "Bob", "<i>Cy</i>"} {
		alloc, cancelAlloc := chromedp.NewExecAllocator(context.Background(), opts...)
		defer cancelAlloc()
		ctx, cancel := chromedp.NewContext(alloc)
		defer cancel()
		// The first Run on a context starts its browser; it must not be a
		// short-lived child context, or the browser closes with it.
		if err := chromedp.Run(ctx); err != nil {
			t.Fatal(err)
		}
		tb := tab{name: name, ctx: ctx}
		run(t, tb,
			chromedp.Navigate(ts.URL+"/?room=E2E"),
			chromedp.WaitVisible("#join-name", chromedp.ByID),
			chromedp.SetValue("#join-name", name, chromedp.ByID),
			chromedp.Click("#join-btn", chromedp.ByID),
			chromedp.WaitVisible("#game", chromedp.ByID),
		)
		tabs = append(tabs, tb)
	}

	// Lobby: start is disabled until the third player arrives.
	poll(t, tabs[0], `!document.getElementById("start-btn").disabled`)
	for _, tb := range tabs {
		if !strings.Contains(eval[string](t, tb, `document.getElementById("player-list").innerText`), "<i>Cy</i>") ||
			eval[bool](t, tb, `!!document.querySelector("#player-list i, #messages i")`) {
			t.Fatalf("%s: HTML in a name was not rendered as plain text", tb.name)
		}
	}
	run(t, tabs[0], chromedp.Click("#start-btn", chromedp.ByID))

	// ---- Round 1: won.
	artists, guesser := roles(t, tabs)
	if strings.Contains(strings.ToLower(eval[string](t, guesser, `document.body.innerText`)), "rocket") {
		t.Fatal("the word is visible on the guesser's page")
	}
	if hint := eval[string](t, guesser, `document.getElementById("word").textContent`); !strings.Contains(hint, "_ _ _ _ _ _") {
		t.Fatalf("guesser banner = %q", hint)
	}
	if eval[bool](t, guesser, `!document.getElementById("toolbar").classList.contains("hidden")`) {
		t.Fatal("guesser has the drawing toolbar")
	}

	// The guesser tries to draw: nothing may appear anywhere.
	bands := [][2]float64{{0.05, 0.45}, {0.55, 0.95}}
	if err := draw(guesser, 0.05, 0.95); err != nil {
		t.Fatal(err)
	}
	time.Sleep(300 * time.Millisecond)
	for _, tb := range tabs {
		if n := inkIn(t, tb, 0, 1); n != 0 {
			t.Fatalf("%s: guesser's scribble appeared (%d px)", tb.name, n)
		}
	}

	// Both artists draw at the same time, in different halves.
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i, a := range artists {
		wg.Go(func() { errs[i] = draw(a, bands[i][0], bands[i][1]) })
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, tb := range tabs {
		for _, b := range bands {
			deadline := time.Now().Add(5 * time.Second)
			for inkIn(t, tb, b[0], b[1]) < 200 {
				if time.Now().After(deadline) {
					t.Fatalf("%s: no ink in band %v", tb.name, b)
				}
				time.Sleep(50 * time.Millisecond)
			}
		}
	}
	// An artist refreshes the page mid-round: it rejoins automatically as
	// the same player, still an artist with the word, with the whole canvas
	// restored, and nobody sees it as gone afterwards.
	refresher := artists[0]
	run(t, refresher, chromedp.Reload())
	poll(t, refresher, `document.querySelector("#word .secret")?.textContent === "rocket"`)
	for _, b := range bands {
		deadline := time.Now().Add(5 * time.Second)
		for inkIn(t, refresher, b[0], b[1]) < 200 {
			if time.Now().After(deadline) {
				t.Fatalf("after refresh: no ink in band %v", b)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	for _, tb := range tabs {
		poll(t, tb, `document.querySelectorAll("#player-list li").length === 3 && !document.querySelector("#player-list li.offline")`)
	}
	if n := eval[int](t, refresher, `document.querySelectorAll("#player-list li.me").length`); n != 1 {
		t.Fatalf("refreshed player not recognised as itself (%d)", n)
	}

	screenshots(t, tabs, "-1-playing")

	// A wrong guess shows up in everyone's chat; then the right one wins.
	// Typing and pressing Enter like a user (chromedp.Submit would call
	// form.submit(), which skips the submit handler and reloads).
	run(t, guesser, chromedp.SendKeys("#chat-input", "spaceship\r", chromedp.ByID))
	for _, tb := range tabs {
		poll(t, tb, `document.getElementById("messages").innerText.includes("spaceship")`)
	}
	run(t, guesser, chromedp.SendKeys("#chat-input", "Rocket\r", chromedp.ByID))
	for _, tb := range tabs {
		poll(t, tb, `document.getElementById("overlay-title").textContent.includes("got it")`)
		title := eval[string](t, tb, `document.getElementById("overlay-title").textContent`)
		want := guesser.name + " got it!"
		if tb == guesser {
			want = "You got it!"
		}
		if !strings.Contains(title, want) {
			t.Fatalf("%s overlay title %q, want %q", tb.name, title, want)
		}
		if body := eval[string](t, tb, `document.getElementById("overlay-body").textContent`); !strings.Contains(body, "rocket") {
			t.Fatalf("%s overlay body %q", tb.name, body)
		}
		// Scores in the player list: guesser 100, artists 50 each.
		got := eval[map[string]float64](t, tb, `Object.fromEntries([...document.querySelectorAll("#player-list li")].map(li =>
			[li.querySelector(".pname").textContent.replace(" (you)", ""), Number(li.querySelector(".score").textContent)]))`)
		for _, p := range tabs {
			want := 50.0
			if p == guesser {
				want = 100
			}
			if got[p.name] != want {
				t.Fatalf("%s shows %s with %v points, want %v (all: %v)", tb.name, p.name, got[p.name], want, got)
			}
		}
	}
	screenshots(t, tabs, "-1-result")

	// ---- Round 2 starts by itself, with rotated roles, and is lost on time.
	for _, tb := range tabs {
		poll(t, tb, `document.getElementById("round-label").textContent === "round 2" &&
			document.getElementById("overlay").classList.contains("hidden")`)
	}
	artists2, _ := roles(t, tabs)
	same := 0
	for _, a := range artists2 {
		for _, b := range artists {
			if a == b {
				same++
			}
		}
	}
	if same == 2 {
		t.Fatal("roles did not rotate between rounds")
	}
	for _, tb := range tabs {
		poll(t, tb, `document.getElementById("overlay-title").textContent.includes("Time's up")`)
		if body := eval[string](t, tb, `document.getElementById("overlay-body").textContent`); !strings.Contains(body, "banana") {
			t.Fatalf("%s timeout overlay body %q", tb.name, body)
		}
	}
	screenshots(t, tabs, "-2-timeout")
}

// screenshots saves each tab as <dir>/<player><suffix>.png if E2E_SCREENSHOTS
// names a directory.
func screenshots(t *testing.T, tabs []tab, suffix string) {
	dir := os.Getenv("E2E_SCREENSHOTS")
	if dir == "" {
		return
	}
	for _, tb := range tabs {
		var png []byte
		run(t, tb, chromedp.FullScreenshot(&png, 90))
		name := strings.Trim(strings.NewReplacer("<", "", ">", "", "/", "").Replace(tb.name), " ")
		if err := os.WriteFile(filepath.Join(dir, name+suffix+".png"), png, 0o644); err != nil {
			t.Fatal(err)
		}
	}
}
