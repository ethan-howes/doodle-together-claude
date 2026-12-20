// Board renders the shared canvas. Every stroke is kept as its own object
// keyed by its global ID ("<player>:<seq>"), so points arriving interleaved
// from several artists are always appended to the right stroke and never mix.
// Coordinates are normalized to [0,1]; widths are relative to REF_WIDTH px.
//
// Stacking order: `order` is the server's order (stroke_start frames arrive
// in it, including the echo of our own). Our strokes sit in `pending` from
// pointer-down until their echo, painted on top meanwhile. Live painting
// draws new segments on top of everything, which for overlapping concurrent
// strokes can differ from server order, so when that may have happened the
// board is marked dirty and repainted from the log. Every client therefore
// converges on the same picture.

const REF_WIDTH = 800;

export class Board {
  constructor(canvas) {
    this.canvas = canvas;
    this.ctx = canvas.getContext("2d");
    this.strokes = new Map(); // id -> {id, player, color, width, pts, done}
    this.order = [];          // confirmed ids, in server (stacking) order
    this.pending = [];        // our own strokes awaiting their server echo
    this.dirty = false;       // painted order may differ from stacking order
    this.redrawQueued = false;
    new ResizeObserver(() => this.resize()).observe(canvas);
    this.resize();
  }

  // resize matches the backing store to the element size (and device pixel
  // ratio), then repaints everything from the stroke log.
  resize() {
    const dpr = window.devicePixelRatio || 1;
    const w = Math.round(this.canvas.clientWidth * dpr);
    const h = Math.round(this.canvas.clientHeight * dpr);
    if (w === 0 || h === 0) return;
    if (this.canvas.width !== w || this.canvas.height !== h) {
      this.canvas.width = w;
      this.canvas.height = h;
    }
    this.redraw();
  }

  // load replaces all strokes (server snapshot).
  load(list) {
    this.strokes.clear();
    this.order = [];
    this.pending = [];
    for (const s of list) {
      this.strokes.set(s.id, { ...s, pts: s.pts ? [...s.pts] : [] });
      this.order.push(s.id);
    }
    this.redraw();
  }

  // start handles a server stroke_start: a new remote stroke, or the echo
  // confirming where one of ours was stacked.
  start(s) {
    const i = this.pending.indexOf(s.id);
    if (i >= 0) {
      this.pending.splice(i, 1);
      const st = this.strokes.get(s.id);
      // If others were stacked while ours was pending, ours is no longer on top.
      if (this.order.length !== st.seenOrderLen) this.markDirty();
      this.order.push(s.id);
      return;
    }
    if (this.strokes.has(s.id)) return;
    this.strokes.set(s.id, { id: s.id, player: s.player, color: s.color, width: s.width, pts: [], done: false });
    this.order.push(s.id);
  }

  // startLocal adds one of our own strokes before the server has placed it.
  startLocal(s) {
    this.strokes.set(s.id, { ...s, pts: [], done: false, seenOrderLen: this.order.length });
    this.pending.push(s.id);
  }

  topId() {
    if (this.pending.length) return this.pending[this.pending.length - 1];
    return this.order[this.order.length - 1];
  }

  // append adds points and paints only the new segment.
  append(id, pts) {
    const s = this.strokes.get(id);
    if (!s || pts.length === 0) return;
    const prev = s.pts.length ? s.pts[s.pts.length - 1] : null;
    s.pts.push(...pts);
    this.paintSegment(s, prev, pts);
    // Painting a stroke that isn't topmost puts it above strokes that
    // should cover it; repaint properly once things settle.
    if (id !== this.topId()) this.dirty = true;
  }

  end(id) {
    const s = this.strokes.get(id);
    if (s) s.done = true;
    if (this.dirty) this.markDirty();
  }

  markDirty() {
    this.dirty = true;
    if (this.redrawQueued) return;
    this.redrawQueued = true;
    requestAnimationFrame(() => {
      this.redrawQueued = false;
      this.redraw();
    });
  }

  remove(ids) {
    const gone = new Set(ids || []);
    if (gone.size === 0) return;
    for (const id of gone) this.strokes.delete(id);
    this.order = this.order.filter((x) => !gone.has(x));
    this.pending = this.pending.filter((x) => !gone.has(x));
    this.redraw();
  }

  // ownStrokeSeqMax returns the highest seq used by player in the current log,
  // so a reconnecting client never reuses a stroke ID.
  ownStrokeSeqMax(player) {
    let max = 0;
    for (const id of [...this.order, ...this.pending]) {
      const [p, seq] = id.split(":");
      if (p === player) max = Math.max(max, Number(seq) || 0);
    }
    return max;
  }

  redraw() {
    const { ctx, canvas } = this;
    this.dirty = false;
    ctx.fillStyle = "#ffffff";
    ctx.fillRect(0, 0, canvas.width, canvas.height);
    for (const id of [...this.order, ...this.pending]) {
      const s = this.strokes.get(id);
      if (s && s.pts.length) this.paintSegment(s, null, s.pts);
    }
  }

  paintSegment(s, prev, pts) {
    const { ctx, canvas } = this;
    const W = canvas.width, H = canvas.height;
    ctx.strokeStyle = s.color;
    ctx.fillStyle = s.color;
    ctx.lineWidth = (s.width * W) / REF_WIDTH;
    ctx.lineCap = "round";
    ctx.lineJoin = "round";
    const all = prev ? [prev, ...pts] : pts;
    if (all.length === 1) {
      ctx.beginPath();
      ctx.arc(all[0][0] * W, all[0][1] * H, ctx.lineWidth / 2, 0, Math.PI * 2);
      ctx.fill();
      return;
    }
    ctx.beginPath();
    ctx.moveTo(all[0][0] * W, all[0][1] * H);
    for (let i = 1; i < all.length; i++) ctx.lineTo(all[i][0] * W, all[i][1] * H);
    ctx.stroke();
  }
}

// Pen turns pointer input (mouse, touch, stylus) into strokes. Points are
// drawn locally right away and sent in batches every FLUSH_MS to keep the
// message rate bounded.
const FLUSH_MS = 30;

export class Pen {
  constructor(board, send) {
    this.board = board;
    this.send = send;
    this.enabled = false;
    this.me = "";
    this.seq = 0;
    this.color = "#000000";
    this.width = 4;
    this.active = new Map(); // pointerId -> {seq, id, pending: []}
    const el = board.canvas;
    el.addEventListener("pointerdown", (e) => this.down(e));
    el.addEventListener("pointermove", (e) => this.move(e));
    el.addEventListener("pointerup", (e) => this.up(e));
    el.addEventListener("pointercancel", (e) => this.up(e));
    el.addEventListener("contextmenu", (e) => this.enabled && e.preventDefault());
    setInterval(() => this.flush(), FLUSH_MS);
  }

  // setIdentity sets the local player ID and resumes seq numbering after any
  // of our strokes already on the board (needed after a reconnect).
  setIdentity(me) {
    this.me = me;
    this.seq = Math.max(this.seq, this.board.ownStrokeSeqMax(me));
  }

  setEnabled(on) {
    this.enabled = on;
    if (!on) for (const pid of [...this.active.keys()]) this.finish(pid);
  }

  point(e) {
    const r = this.board.canvas.getBoundingClientRect();
    const clamp = (v) => Math.min(1, Math.max(0, v));
    // Round to 4 decimals: plenty of precision, much smaller JSON.
    const q = (v) => Math.round(clamp(v) * 10000) / 10000;
    return [q((e.clientX - r.left) / r.width), q((e.clientY - r.top) / r.height)];
  }

  down(e) {
    if (!this.enabled || !this.me) return;
    if (e.pointerType === "mouse" && e.button !== 0) return; // left button only
    e.preventDefault();
    this.board.canvas.setPointerCapture(e.pointerId);
    const seq = ++this.seq;
    const id = `${this.me}:${seq}`;
    const st = { seq, id, pending: [] };
    this.active.set(e.pointerId, st);
    this.board.startLocal({ id, player: this.me, color: this.color, width: this.width });
    this.send({ type: "stroke_start", seq, color: this.color, width: this.width });
    this.add(st, this.point(e));
  }

  move(e) {
    const st = this.active.get(e.pointerId);
    if (!st) return;
    e.preventDefault();
    const evs = e.getCoalescedEvents ? e.getCoalescedEvents() : [e];
    for (const ev of evs.length ? evs : [e]) this.add(st, this.point(ev));
  }

  up(e) {
    if (this.active.has(e.pointerId)) this.finish(e.pointerId);
  }

  add(st, p) {
    st.pending.push(p);
    this.board.append(st.id, [p]);
  }

  finish(pointerId) {
    const st = this.active.get(pointerId);
    this.active.delete(pointerId);
    this.flushOne(st);
    this.board.end(st.id);
    this.send({ type: "stroke_end", seq: st.seq });
  }

  flush() {
    for (const st of this.active.values()) this.flushOne(st);
  }

  flushOne(st) {
    while (st.pending.length) {
      const pts = st.pending.splice(0, 256);
      this.send({ type: "stroke_points", seq: st.seq, pts });
    }
  }

  // clearMine wipes only this player's strokes; the server echoes the IDs.
  clearMine() {
    this.send({ type: "clear" });
  }

  // forget stops tracking strokes the server removed or rejected (e.g. our
  // own clear arriving mid-stroke), so we don't keep sending points for them.
  forget(ids) {
    const gone = new Set(ids || []);
    for (const [pid, st] of this.active) if (gone.has(st.id)) this.active.delete(pid);
  }
}
