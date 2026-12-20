import { Board, Pen } from "./board.js";

const $ = (id) => document.getElementById(id);
const COLORS = ["#000000", "#e53935", "#fb8c00", "#fdd835", "#43a047", "#1e88e5", "#8e24aa", "#6d4c41", "#ffffff"];

const board = new Board($("board"));
let ws = null;
let me = "";
const pen = new Pen(board, (m) => {
  if (ws && ws.readyState === WebSocket.OPEN) ws.send(JSON.stringify(m));
});

function randomCode() {
  const a = "ABCDEFGHJKLMNPQRSTUVWXYZ";
  return Array.from({ length: 4 }, () => a[Math.floor(Math.random() * a.length)]).join("");
}

function buildToolbar() {
  const box = $("swatches");
  for (const c of COLORS) {
    const b = document.createElement("button");
    b.type = "button";
    b.className = "swatch" + (c === pen.color ? " selected" : "");
    b.style.background = c;
    b.title = c;
    b.onclick = () => {
      pen.color = c;
      box.querySelectorAll(".swatch").forEach((x) => x.classList.toggle("selected", x === b));
    };
    box.appendChild(b);
  }
  $("width").oninput = (e) => (pen.width = Number(e.target.value));
  $("clear-mine").onclick = () => pen.clearMine();
}

// Countdown: the server sends the remaining time; we interpolate locally.
let deadline = 0;
function setTimeLeft(ms) {
  deadline = performance.now() + ms;
}
setInterval(() => {
  const el = $("timer");
  if (!deadline) return (el.textContent = "");
  const s = Math.max(0, Math.ceil((deadline - performance.now()) / 1000));
  el.textContent = `${s}s`;
  el.classList.toggle("low", s <= 10);
}, 200);

function renderState(st) {
  renderPlayers(st.players);
  const word = $("word");
  word.replaceChildren();
  const label = document.createElement("span");
  label.className = "label";
  if (st.phase === "playing" && st.word) {
    label.textContent = "Draw:";
    word.append(label, st.word);
  } else if (st.phase === "playing") {
    label.textContent = "Guess:";
    word.append(label, st.hint || "");
  } else if (st.phase === "round_over") {
    label.textContent = "The word was";
    word.append(label, st.word || "");
  } else {
    word.textContent = st.canStart ? "Ready to start!" : `Waiting for players (${st.players.length}/${st.minPlayers})…`;
  }
  setTimeLeft(st.phase === "lobby" ? 0 : st.timeLeftMs);
  if (st.phase === "lobby") deadline = 0;
  const start = $("start-btn");
  start.classList.toggle("hidden", st.phase !== "lobby");
  start.disabled = !st.canStart;
}

function renderPlayers(players) {
  const ul = $("player-list");
  ul.replaceChildren();
  for (const p of players) {
    const li = document.createElement("li");
    if (p.id === me) li.classList.add("me");
    const name = document.createElement("span");
    name.textContent = p.name + (p.id === me ? " (you)" : "");
    const role = document.createElement("span");
    role.className = "role " + p.role;
    role.textContent = p.role || "waiting";
    const score = document.createElement("span");
    score.className = "score";
    score.textContent = p.score;
    li.classList.toggle("offline", !p.connected);
    li.append(name, role, score);
    ul.appendChild(li);
  }
  const self = players.find((p) => p.id === me);
  const canDraw = !!self && self.role === "artist";
  pen.setEnabled(canDraw);
  $("toolbar").classList.toggle("hidden", !canDraw);
  $("board").classList.toggle("can-draw", canDraw);
}

function handle(m) {
  switch (m.type) {
    case "welcome":
      me = m.you;
      $("room-code").textContent = m.room;
      $("join").classList.add("hidden");
      $("game").classList.remove("hidden");
      board.resize();
      break;
    case "snapshot":
      pen.setEnabled(false); // any in-progress local stroke is superseded
      board.load(m.strokes || []);
      pen.setIdentity(me);
      break;
    case "state":
      renderState(m);
      break;
    case "tick":
      setTimeLeft(m.timeLeftMs);
      break;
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
    case "error":
      if (m.stroke) {
        // The server rejected one of our strokes: drop our local copy so our
        // screen matches everyone else's.
        pen.forget([m.stroke]);
        board.remove([m.stroke]);
      }
      if (!me) {
        $("join-error").textContent = m.message;
        $("join-btn").disabled = false;
      }
      else console.warn("server:", m.message);
      break;
  }
}

function connect(roomCode, name) {
  if (ws) ws.close();
  const proto = location.protocol === "https:" ? "wss" : "ws";
  const q = new URLSearchParams({ room: roomCode, name });
  ws = new WebSocket(`${proto}://${location.host}/ws?${q}`);
  $("conn-status").textContent = "connecting…";
  ws.onopen = () => ($("conn-status").textContent = "connected");
  ws.onmessage = (e) => {
    let m;
    try {
      m = JSON.parse(e.data);
    } catch {
      return;
    }
    handle(m);
  };
  ws.onclose = () => {
    if (!me) $("join-btn").disabled = false;
    $("conn-status").textContent = "disconnected";
    pen.setEnabled(false);
  };
}

$("start-btn").onclick = () => ws && ws.send(JSON.stringify({ type: "start" }));

$("join-form").addEventListener("submit", (e) => {
  e.preventDefault();
  if ($("join-btn").disabled) return;
  $("join-btn").disabled = true;
  $("join-error").textContent = "";
  const name = $("join-name").value.trim();
  const code = ($("join-room").value.trim() || randomCode()).toUpperCase();
  connect(code, name);
});

const params = new URLSearchParams(location.search);
if (params.get("room")) $("join-room").value = params.get("room");
buildToolbar();
