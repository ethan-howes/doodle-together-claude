package room

import (
	"context"
	"sync"
	"time"

	"github.com/coder/websocket"
)

const (
	sendQueueSize  = 512
	writeTimeout   = 10 * time.Second
	flushTimeout   = 2 * time.Second
	pingInterval   = 20 * time.Second
	maxMessageSize = 64 << 10
)

// client is one WebSocket connection. The room goroutine never writes to the
// socket directly: it enqueues encoded frames on send, and a dedicated writer
// goroutine drains them. A client whose queue fills up is too slow to keep up
// and is disconnected instead of stalling the whole room.
type client struct {
	conn     *websocket.Conn
	playerID string // set by the room when the join is accepted

	send      chan []byte
	done      chan struct{} // closed to make the writer close the socket
	closeOnce sync.Once
	reason    string // close reason, set before done is closed
	code      websocket.StatusCode
}

func newClient(conn *websocket.Conn) *client {
	return &client{
		conn: conn,
		send: make(chan []byte, sendQueueSize),
		done: make(chan struct{}),
	}
}

// enqueue queues a frame without blocking; it reports false if the queue is
// full or the client is already closing.
func (c *client) enqueue(b []byte) bool {
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.send <- b:
		return true
	default:
		return false
	}
}

// kick asks the writer to close the connection with the given status code
// and reason. Only the first call has an effect; safe from any goroutine.
func (c *client) kick(code websocket.StatusCode, reason string) {
	c.closeOnce.Do(func() {
		c.code = code
		c.reason = reason
		close(c.done)
	})
}

// kicked reports whether kick has been called.
func (c *client) kicked() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}

// writeLoop drains the send queue to the socket and sends keepalive pings
// until the context ends, the client is kicked or a write fails.
func (c *client) writeLoop(ctx context.Context) {
	ping := time.NewTicker(pingInterval)
	defer ping.Stop()
	for {
		select {
		case b := <-c.send:
			if err := c.write(ctx, b); err != nil {
				c.conn.CloseNow()
				return
			}
		case <-c.done:
			// Flush what is already queued (e.g. a final error message), but
			// bounded: a client kicked for being slow must not hold us up.
			fctx, cancel := context.WithTimeout(ctx, flushTimeout)
			c.flush(fctx)
			cancel()
			_ = c.conn.Close(c.code, c.reason)
			return
		case <-ping.C:
			pctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.conn.Ping(pctx)
			cancel()
			if err != nil {
				c.conn.CloseNow()
				return
			}
		case <-ctx.Done():
			c.conn.CloseNow()
			return
		}
	}
}

func (c *client) flush(ctx context.Context) {
	for {
		select {
		case b := <-c.send:
			if c.conn.Write(ctx, websocket.MessageText, b) != nil {
				return
			}
		default:
			return
		}
	}
}

func (c *client) write(ctx context.Context, b []byte) error {
	wctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	return c.conn.Write(wctx, websocket.MessageText, b)
}
