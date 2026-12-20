package room

// strokeMessage validates and applies a drawing message, then relays it.
// Points and ends skip the sender, which already drew them locally;
// stroke_start goes to everyone (see StrokeStart). Rejections name the
// stroke so the sender can roll back its local copy.
func (r *Room) strokeMessage(c *client, in inbound) {
	pid := c.playerID
	reject := func(msg string) {
		e := ErrorMsg{Type: OutError, Message: msg}
		if in.Type != InClear {
			e.Stroke = StrokeID(pid, in.Seq)
		}
		r.sendTo(c, e)
	}
	if !r.isArtist(pid) {
		// When a round ends mid-stroke the server finishes the stroke for
		// everyone, but the artist's client is still sending its tail. That
		// stroke is kept, so don't tell the client to drop it: just ignore.
		if (in.Type == InStrokePoints || in.Type == InStrokeEnd) && r.canvas.Has(pid, in.Seq) {
			return
		}
		reject("only artists can draw")
		return
	}
	switch in.Type {
	case InStrokeStart:
		s, err := r.canvas.Start(pid, in.Seq, in.Color, in.Width)
		if err != nil {
			reject(err.Error())
			return
		}
		r.broadcast(StrokeStart{Type: OutStrokeStart, ID: s.ID, Player: pid, Color: s.Color, Width: s.Width}, "")
	case InStrokePoints:
		s, pts, err := r.canvas.Append(pid, in.Seq, in.Pts)
		if err != nil {
			reject(err.Error())
			return
		}
		r.broadcast(StrokePoints{Type: OutStrokePoints, ID: s.ID, Pts: pts}, pid)
	case InStrokeEnd:
		s, err := r.canvas.End(pid, in.Seq)
		if err != nil {
			reject(err.Error())
			return
		}
		r.broadcast(StrokeEnd{Type: OutStrokeEnd, ID: s.ID}, pid)
	case InClear:
		ids := r.canvas.ClearPlayer(pid)
		r.broadcast(StrokeClear{Type: OutStrokeClear, Player: pid, IDs: ids}, "")
	}
}
