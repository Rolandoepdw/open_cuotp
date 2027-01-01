package pool

import (
	"encoding/json"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"
)

var wsUpgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// Native Android workers do not send a browser Origin; authentication is
	// the bearer device token checked before this upgrade.
	CheckOrigin: func(r *http.Request) bool { return true },
}

type client struct {
	hub       *Hub
	deviceID  int64
	conn      *websocket.Conn
	send      chan []byte
	done      chan struct{}
	closeOnce sync.Once
	lastSeen  atomic.Int64
}

func (c *client) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.conn.Close()
	})
}

func (c *client) enqueue(v any) bool {
	b, err := json.Marshal(v)
	if err != nil {
		return false
	}
	select {
	case <-c.done:
		return false
	default:
	}
	select {
	case c.send <- b:
		return true
	case <-c.done:
		return false
	default:
		// Slow or stuck consumer: drop the connection; worker will reconnect.
		c.close()
		return false
	}
}

func (c *client) writePump() {
	for {
		select {
		case <-c.done:
			return
		case b := <-c.send:
			_ = c.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
			if err := c.conn.WriteMessage(websocket.TextMessage, b); err != nil {
				c.close()
				return
			}
		}
	}
}

func (c *client) readPump() {
	defer func() {
		if c.hub.unregister(c) {
			c.hub.mgr.onDisconnect(c.deviceID)
		}
		c.close()
	}()
	windowStart := time.Now()
	msgCount := 0
	c.conn.SetReadLimit(64 << 10)
	for {
		_, data, err := c.conn.ReadMessage()
		if err != nil {
			return
		}
		now := time.Now()
		if now.Sub(windowStart) >= 10*time.Second {
			windowStart = now
			msgCount = 0
		}
		msgCount++
		if msgCount > 200 {
			// Authenticated worker abusing message rate: drop and let it reconnect.
			return
		}
		c.lastSeen.Store(c.hub.mgr.now().UnixMilli())
		c.hub.mgr.handleMessage(c, data)
	}
}

// Hub tracks live worker connections: one active socket per device id.
type Hub struct {
	mu      sync.RWMutex
	clients map[int64]*client
	mgr     *Manager
}

func newHub(m *Manager) *Hub {
	return &Hub{clients: map[int64]*client{}, mgr: m}
}

func (h *Hub) register(c *client) (old *client) {
	h.mu.Lock()
	old = h.clients[c.deviceID]
	h.clients[c.deviceID] = c
	h.mu.Unlock()
	return old
}

// unregister removes c only if it is still the current client for its device.
func (h *Hub) unregister(c *client) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if cur, ok := h.clients[c.deviceID]; ok && cur == c {
		delete(h.clients, c.deviceID)
		return true
	}
	return false
}

// Send queues a JSON message to a connected device.
func (h *Hub) Send(deviceID int64, v any) bool {
	h.mu.RLock()
	c := h.clients[deviceID]
	h.mu.RUnlock()
	if c == nil {
		return false
	}
	return c.enqueue(v)
}

// Online reports whether the device has an active socket.
func (h *Hub) Online(deviceID int64) bool {
	h.mu.RLock()
	_, ok := h.clients[deviceID]
	h.mu.RUnlock()
	return ok
}

// OnlineIDs returns a snapshot of connected device ids.
func (h *Hub) OnlineIDs() map[int64]bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[int64]bool, len(h.clients))
	for id := range h.clients {
		out[id] = true
	}
	return out
}

// CloseDevice terminates the current socket for a device, if any.
func (h *Hub) CloseDevice(deviceID int64) {
	h.mu.RLock()
	c := h.clients[deviceID]
	h.mu.RUnlock()
	if c != nil {
		c.close()
	}
}

func (h *Hub) closeStale(nowMs int64, maxAge time.Duration) {
	threshold := nowMs - maxAge.Milliseconds()
	h.mu.RLock()
	var stale []*client
	for _, c := range h.clients {
		if c.lastSeen.Load() < threshold {
			stale = append(stale, c)
		}
	}
	h.mu.RUnlock()
	for _, c := range stale {
		c.close()
	}
}
