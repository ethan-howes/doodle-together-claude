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
    role.textContent = p.role;
    li.append(name, role);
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
      renderPlayers(m.players);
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
