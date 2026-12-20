// Doodle Together client: connects to a room over WebSocket and renders
// the game. The server is authoritative for everything; this file only
// displays state and forwards input.
import { Board, Pen } from "./board.js";

const $ = (id) => document.getElementById(id);
const el = (tag, cls, text) => {
  const e = document.createElement(tag);
  if (cls) e.className = cls;
  if (text !== undefined) e.textContent = text;
  return e;
};
const COLORS = ["#000000", "#5f6368", "#e53935", "#fb8c00", "#fdd835", "#43a047", "#00acc1", "#1e88e5", "#8e24aa", "#ec407a", "#6d4c41", "#ffffff"];

const board = new Board($("board"));
let ws = null;
let me = "";
let roomCode = "";
let state = null; // last "state" message
let players = new Map(); // id -> player view (for names in chat)
let lastResult = null; // last "round_over" message

const pen = new Pen(board, send);

function send(m) {
  if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(m));
}

function randomCode() {
  const a = "ABCDEFGHJKLMNPQRSTUVWXYZ";
  return Array.from({ length: 4 }, () => a[Math.floor(Math.random() * a.length)]).join("");
}

// ---------- toolbar ----------

function buildToolbar() {
  const box = $("swatches");
  for (const c of COLORS) {
    const b = el("button", "swatch" + (c === pen.color ? " selected" : ""));
    b.type = "button";
    b.style.background = c;
    b.title = c === "#ffffff" ? "white (eraser)" : c;
    b.setAttribute("aria-label", b.title);
    b.onclick = () => {
      pen.color = c;
      box.querySelectorAll(".swatch").forEach((x) => x.classList.toggle("selected", x === b));
    };
    box.appendChild(b);
  }
  $("width").oninput = (e) => (pen.width = Number(e.target.value));
  $("clear-mine").onclick = () => pen.clearMine();
}

// ---------- countdown ----------

// The server sends the remaining time; we interpolate locally, so clock
// differences between server and browser don't matter.
let deadline = 0;
function setTimeLeft(ms) {
  deadline = ms > 0 ? performance.now() + ms : 0;
  renderTimer();
}
function secondsLeft() {
  return deadline ? Math.max(0, Math.ceil((deadline - performance.now()) / 1000)) : 0;
}
function renderTimer() {
  const t = $("timer");
  const playing = state && state.phase === "playing";
  if (!playing || !deadline) {
    t.textContent = "";
  } else {
    const s = secondsLeft();
    t.textContent = `${s}s`;
    t.classList.toggle("low", s <= 10);
  }
  if (state && state.phase === "round_over" && deadline) {
    $("overlay-foot").textContent = `Next round in ${secondsLeft()}s…`;
  }
}
setInterval(renderTimer, 200);

// ---------- rendering ----------

function myRole() {
  const p = state && state.players.find((x) => x.id === me);
  return p ? p.role : "";
}

function renderState(st) {
  state = st;
  players = new Map(st.players.map((p) => [p.id, p]));
  renderPlayers(st.players);
  renderBanner(st);
  renderOverlay(st);
  $("round-label").textContent = st.round ? `round ${st.round}` : "";
  setTimeLeft(st.phase === "lobby" ? 0 : st.timeLeftMs);

  const role = myRole();
  const canDraw = st.phase === "playing" && role === "artist";
  pen.setEnabled(canDraw);
  $("toolbar").classList.toggle("hidden", !canDraw);
  $("board").classList.toggle("can-draw", canDraw);
  $("chat-input").placeholder =
    st.phase === "playing" && role === "guesser" ? "Type your guess…" :
    st.phase === "playing" && role === "artist" ? "Chat (no spoilers!)…" : "Chat…";
}

function renderPlayers(list) {
  const ul = $("player-list");
  ul.replaceChildren();
  const sorted = [...list].sort((a, b) => b.score - a.score);
  for (const p of sorted) {
    const li = el("li");
    li.classList.toggle("me", p.id === me);
    li.classList.toggle("offline", !p.connected);
    const name = el("span", "pname", p.name + (p.id === me ? " (you)" : "") + (p.connected ? "" : " – reconnecting…"));
    li.append(name);
    if (p.role) li.append(el("span", "role " + p.role, p.role === "artist" ? "✏️ artist" : "guesser"));
    li.append(el("span", "score", p.score));
    ul.appendChild(li);
  }
}

function renderBanner(st) {
  const word = $("word");
  word.replaceChildren();
  if (st.phase === "playing" && st.word) {
    const partner = st.players.find((p) => p.role === "artist" && p.id !== me);
    word.append(el("span", "label", partner ? `Draw with ${partner.name}:` : "Draw:"), el("span", "secret", st.word));
  } else if (st.phase === "playing") {
    word.append(el("span", "label", "Guess:"), st.hint || "");
  } else if (st.phase === "round_over") {
    word.append(el("span", "label", "The word was"), st.word || "");
  }
}

function renderOverlay(st) {
  const ov = $("overlay");
  const title = $("overlay-title"), body = $("overlay-body"), pts = $("overlay-points"), foot = $("overlay-foot");
  const start = $("start-btn");
  pts.replaceChildren();
  foot.textContent = "";
  start.classList.add("hidden");
  ov.classList.remove("lobby");

  if (st.phase === "playing") {
    ov.classList.add("hidden");
    return;
  }
  ov.classList.remove("hidden");
  if (st.phase === "lobby") {
    ov.classList.add("lobby");
    title.textContent = st.round ? "Back in the lobby" : "Waiting for players";
    const n = st.players.filter((p) => p.connected).length;
    body.textContent = st.canStart
      ? `${n} players here. Ready when you are!` // canStart implies n >= 3
      : `${n}/${st.minPlayers} players. Share the invite link to get more friends in.`;
    start.classList.remove("hidden");
    start.disabled = !st.canStart;
    return;
  }
  // round_over
  const r = lastResult && lastResult.round === st.round ? lastResult : null;
  if (!r) {
    title.textContent = "Round over";
    body.textContent = `The word was “${st.word}”.`;
    return;
  }
  if (r.outcome === "win") {
    title.textContent = r.winner === me ? "You got it! 🎉" : `${r.winnerName} got it! 🎉`;
  } else if (r.outcome === "loss") {
    title.textContent = "Time's up! ⏰";
  } else {
    title.textContent = "Round cancelled";
  }
  body.textContent = `The word was “${r.word}”.` + (r.outcome === "aborted" ? " Too many players left." : "");
  for (const [id, n] of Object.entries(r.points || {})) {
    const p = players.get(id);
    const li = el("li");
    li.append(el("b", "", `+${n}`), ` ${p ? p.name : "someone"}${id === me ? " (you)" : ""}`);
    pts.appendChild(li);
  }
}

// ---------- round history ----------

// The History panel lists the room's finished rounds, newest first, from
// GET /api/rooms/{code}/history. It fetches on open, whenever a round ends
// while it is open, and after a reconnect (a round may have ended during
// the gap). Text is always set with textContent (never HTML) because names
// and words come from other players. It is a non-modal panel: opening it
// doesn't move focus, so typing in chat isn't interrupted.
const OUTCOME_LABEL = { win: "Won", loss: "Time's up", aborted: "Aborted" };
let historyOpen = false;
let historyReq = 0; // bumped to cancel: only the latest request may render
let historyRoom = ""; // room whose rounds the list currently shows

// setHistoryOpen shows or hides the panel. On close, focus returns to the
// History button if it was inside the panel (unless restoreFocus is false,
// e.g. when the whole game screen is being hidden).
function setHistoryOpen(open, restoreFocus = true) {
  historyOpen = open;
  $("history-panel").classList.toggle("hidden", !open);
  $("history-btn").setAttribute("aria-expanded", String(open));
  if (open) {
    loadHistory();
    return;
  }
  historyReq++; // drop any response still in flight
  if (restoreFocus && $("history-panel").contains(document.activeElement)) $("history-btn").focus();
}

// showHistoryStatus shows exactly one of: the list (or the empty message
// when it has no rows), a loading note, or an error with a retry button.
function showHistoryStatus(status, message = "") {
  const rows = $("history-list").children.length;
  $("history-empty").classList.toggle("hidden", status !== "ready" || rows > 0);
  $("history-loading").classList.toggle("hidden", status !== "loading");
  $("history-error").classList.toggle("hidden", status !== "error");
  $("history-error-text").textContent = message;
}

async function loadHistory() {
  if (!historyOpen || !roomCode) return;
  const req = ++historyReq;
  if (historyRoom !== roomCode) {
    // Never show another room's rounds, not even while loading.
    $("history-list").replaceChildren();
    historyRoom = roomCode;
  }
  if (!$("history-list").children.length) showHistoryStatus("loading");
  let rounds;
  try {
    const res = await fetch(`/api/rooms/${encodeURIComponent(roomCode)}/history`, { cache: "no-store" });
    if (!res.ok) throw new Error(res.status === 429 ? "Too many requests – try again in a moment." : `Couldn't load history (error ${res.status}).`);
    rounds = (await res.json()).rounds;
    if (!Array.isArray(rounds)) throw new SyntaxError("bad response");
  } catch (err) {
    if (req !== historyReq) return;
    const msg = err instanceof TypeError ? "Couldn't load history – are you offline?" :
      err instanceof SyntaxError ? "Couldn't load history (unexpected response)." : err.message;
    $("history-list").replaceChildren(); // don't pass off old rows as current
    showHistoryStatus("error", msg);
    return;
  }
  if (req !== historyReq) return;
  renderHistory(rounds);
  showHistoryStatus("ready");
}

// hhmm formats a time as local 24-hour HH:MM.
function hhmm(d) {
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}

function renderHistory(rounds) {
  const list = $("history-list");
  list.replaceChildren();
  for (const r of rounds) {
    const outcome = Object.hasOwn(OUTCOME_LABEL, r.outcome) ? r.outcome : "unknown";
    const li = el("li");
    const head = el("div", "hist-head");
    head.append(el("span", "hist-round", `Round ${r.round}`), el("span", "hist-word", r.word), el("span", "badge " + outcome, OUTCOME_LABEL[outcome] || "?"));
    const ended = new Date(r.endedAt);
    if (!isNaN(ended) && ended.getFullYear() > 2000) {
      // HH:MM on screen; the full date for tooltips and screen readers
      // (history survives restarts, so rows may be from other days).
      const t = el("time", "", hhmm(ended));
      t.dateTime = r.endedAt;
      t.title = ended.toLocaleString();
      t.setAttribute("aria-label", ended.toLocaleString());
      head.append(t);
    }
    const artists = (Array.isArray(r.artists) ? r.artists : []).map((a) => a.name).join(" & ");
    let detail = artists ? `Drawn by ${artists}` : "";
    if (r.winner) detail += `${detail ? " · " : ""}${r.winner.name} guessed it`;
    li.append(head);
    if (detail) li.append(el("div", "hist-detail", detail));
    list.appendChild(li);
  }
}

// ---------- chat ----------

// addMessage appends to the chat log, keeping it scrolled to the bottom
// unless the reader has scrolled up (always scroll for our own lines).
function addMessage(node, mine = false) {
  const list = $("messages");
  const nearBottom = list.scrollHeight - list.scrollTop - list.clientHeight < 40;
  list.appendChild(node);
  while (list.children.length > 200) list.firstChild.remove();
  if (nearBottom || mine) list.scrollTop = list.scrollHeight;
}

function chatLine(m) {
  const li = el("li", m.private ? "private" : "");
  li.append(el("span", "name", m.name + ":"), m.text);
  addMessage(li, m.from === me);
}

function systemLine(kind, text) {
  addMessage(el("li", "sys " + kind, text));
}

// ---------- protocol ----------

function handle(m) {
  switch (m.type) {
    case "welcome":
      me = m.you;
      roomCode = m.room;
      awaitingWelcome = false;
      saveSession(m.room, { token: m.token, name: myName });
      welcomedAt = performance.now();
      if (m.resumed) systemLine("join", "Reconnected.");
      if (m.sessionExpired) {
        lastResult = null;
        systemLine("blocked", "You were away too long, so you've rejoined as a new player.");
      }
      $("room-code").textContent = m.room;
      loadHistory(); // if open: catch up on rounds that ended while we were away
      $("join").classList.add("hidden");
      $("game").classList.remove("hidden");
      history.replaceState(null, "", `?room=${encodeURIComponent(m.room)}`);
      board.resize();
      break;
    case "snapshot":
      pen.setEnabled(false); // any in-progress local stroke is superseded
      board.load(m.strokes || []);
      pen.setIdentity(me);
      break;
    case "state":
      setConnected(true);
      renderState(m);
      break;
    case "tick":
      setTimeLeft(m.timeLeftMs);
      break;
    case "round_over":
      lastResult = m;
      loadHistory(); // the server records the round before announcing it
      break; // the state message that follows renders it
    case "stroke_start":
      board.start(m);
      break;
    case "stroke_points":
      board.append(m.id, m.pts);
      break;
    case "stroke_end":
      board.end(m.id);
      break;
    case "stroke_clear":
      pen.forget(m.ids);
      board.remove(m.ids);
      break;
    case "chat":
      chatLine(m);
      break;
    case "system":
      systemLine(m.kind, m.text);
      break;
    case "error":
      if (m.stroke) {
        // The server rejected one of our strokes: drop our local copy so
        // our screen matches everyone else's.
        pen.forget([m.stroke]);
        board.remove([m.stroke]);
      }
      if (awaitingWelcome) {
        // Refused join. If we were trying to resume, the session is gone
        // (e.g. the grace period ran out and the name was taken): start over.
        clearSession(pendingRoom);
        joinRefused = true;
        showJoin(m.message);
      } else if (!m.stroke) {
        systemLine("blocked", m.message);
      }
      break;
  }
}

// ---------- connection & reconnect ----------

// The session token lets a refresh or a dropped connection rejoin as the
// same player. It lives in sessionStorage: it survives reloads of this tab,
// but each tab is its own player.
const sessionKey = (code) => `doodle.session.${code}`;
function loadSession(code) {
  try {
    return JSON.parse(sessionStorage.getItem(sessionKey(code)) || "null");
  } catch {
    return null;
  }
}
function saveSession(code, s) {
  sessionStorage.setItem(sessionKey(code), JSON.stringify(s));
}
function clearSession(code) {
  if (code) sessionStorage.removeItem(sessionKey(code));
}

const CLOSE_REPLACED = 4001; // server: this session was opened elsewhere
let myName = "";
let pendingRoom = "";
let reconnectAttempts = 0;
let reconnectTimer = 0;
let welcomedAt = 0; // when the current connection was accepted
let awaitingWelcome = false; // this connection hasn't been accepted yet
let joinRefused = false;

function connect(code, name, token) {
  clearTimeout(reconnectTimer);
  if (ws) {
    const old = ws;
    ws = null; // detach first so its close handler is ignored
    old.close();
  }
  myName = name;
  pendingRoom = code;
  awaitingWelcome = true;
  joinRefused = false;
  const proto = location.protocol === "https:" ? "wss" : "ws";
  const q = new URLSearchParams({ room: code, name });
  if (token) q.set("token", token);
  const sock = new WebSocket(`${proto}://${location.host}/ws?${q}`);
  ws = sock;
  setStatus(me ? "reconnecting…" : "connecting…");
  // Every handler checks it still belongs to the current socket, so a stale
  // socket's late events can't disturb a newer connection.
  sock.onopen = () => {
    if (sock === ws) setStatus("connected");
  };
  sock.onmessage = (e) => {
    if (sock !== ws) return;
    let m;
    try {
      m = JSON.parse(e.data);
    } catch {
      return;
    }
    handle(m);
  };
  sock.onclose = (e) => {
    if (sock !== ws) return;
    ws = null;
    setConnected(false);
    if (joinRefused || !me) {
      $("join-btn").disabled = false;
      setStatus("");
      return;
    }
    if (e.code === CLOSE_REPLACED) {
      setStatus("opened in another tab – reload here to play in this one", true);
      return;
    }
    // Network blip or server restart: retry with backoff. The server keeps
    // our place for a while (the reconnect grace period). The backoff only
    // resets once a connection has stayed up, so a server that accepts and
    // immediately drops us isn't hammered.
    if (welcomedAt && performance.now() - welcomedAt > 10000) reconnectAttempts = 0;
    welcomedAt = 0;
    reconnectAttempts++;
    if (reconnectAttempts > 12) {
      setStatus("disconnected – reload to rejoin", true);
      return;
    }
    const delay = Math.min(5000, 500 * 2 ** (reconnectAttempts - 1));
    setStatus(`connection lost – retrying in ${Math.max(1, Math.round(delay / 1000))}s…`, true);
    const s = loadSession(roomCode);
    reconnectTimer = setTimeout(() => connect(roomCode, myName, s && s.token), delay);
  };
}

// setConnected greys out input that can't work without a connection.
function setConnected(on) {
  $("chat-input").disabled = !on;
  $("chat-form").querySelector("button").disabled = !on;
  if (!on) {
    pen.setEnabled(false);
    $("start-btn").disabled = true;
  }
}

function showJoin(error) {
  clearTimeout(reconnectTimer);
  setHistoryOpen(false, false);
  me = "";
  $("game").classList.add("hidden");
  $("join").classList.remove("hidden");
  $("join-error").textContent = error || "";
  $("join-btn").disabled = false;
}

function setStatus(text, bad = false) {
  const s = $("conn-status");
  s.textContent = text;
  s.classList.toggle("bad", bad);
}

// ---------- wiring ----------

$("join-form").addEventListener("submit", (e) => {
  e.preventDefault();
  if ($("join-btn").disabled) return;
  $("join-btn").disabled = true;
  $("join-error").textContent = "";
  const name = $("join-name").value.trim();
  const code = ($("join-room").value.trim() || randomCode()).toUpperCase();
  const s = loadSession(code);
  connect(code, name, s && s.name === name ? s.token : "");
});

$("history-btn").addEventListener("click", () => setHistoryOpen(!historyOpen));
$("history-close").addEventListener("click", () => setHistoryOpen(false));
$("history-retry").addEventListener("click", () => loadHistory());
document.addEventListener("keydown", (e) => {
  if (e.key === "Escape" && historyOpen && !e.defaultPrevented && !e.isComposing) setHistoryOpen(false);
});

$("chat-form").addEventListener("submit", (e) => {
  e.preventDefault();
  const input = $("chat-input");
  const text = input.value.trim();
  if (!text) return;
  send({ type: "chat", text });
  input.value = "";
});

$("start-btn").onclick = () => send({ type: "start" });

$("copy-link").onclick = async () => {
  const link = `${location.origin}/?room=${encodeURIComponent(roomCode)}`;
  try {
    await navigator.clipboard.writeText(link);
    $("copy-link").textContent = "Copied!";
  } catch {
    prompt("Copy this invite link:", link);
  }
  setTimeout(() => ($("copy-link").textContent = "Copy invite link"), 1500);
};

const params = new URLSearchParams(location.search);
const urlRoom = (params.get("room") || "").toUpperCase();
if (urlRoom) $("join-room").value = urlRoom;
// After a refresh, rejoin the same room as the same player automatically.
const resumable = urlRoom && loadSession(urlRoom);
if (resumable && resumable.token) {
  $("join-name").value = resumable.name;
  $("join-btn").disabled = true;
  connect(urlRoom, resumable.name, resumable.token);
}
const savedName = localStorage.getItem("doodle.name");
if (savedName) $("join-name").value = savedName;
$("join-name").addEventListener("change", (e) => localStorage.setItem("doodle.name", e.target.value.trim()));
buildToolbar();
