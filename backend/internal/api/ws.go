package api

import (
	"net/http"
	"time"

	"github.com/gorilla/websocket"

	"magnetbox/internal/apperr"
	"magnetbox/internal/engine"
	"magnetbox/internal/logging"
)

const (
	wsWriteWait  = 10 * time.Second
	wsPingPeriod = 30 * time.Second
	wsMaxMsgSize = 1024
)

// wsMessage is the envelope pushed to browsers. "snapshot" is sent once on connect,
// "tasks" every second afterwards.
type wsMessage struct {
	Type  string           `json:"type"`
	Tasks []engine.Snapshot `json:"tasks"`
	Stats *engine.Stats    `json:"stats,omitempty"`
}

// handleWS upgrades the connection and streams task snapshots until the client leaves.
func (s *Server) handleWS(w http.ResponseWriter, r *http.Request) {
	if !s.sameOriginOnly(r) {
		s.respondError(w, r, apperr.Forbidden("origin_rejected", "来源不被允许"))
		return
	}
	upgrader := websocket.Upgrader{
		ReadBufferSize:  1024,
		WriteBufferSize: 16 << 10,
		CheckOrigin:     func(*http.Request) bool { return true }, // origin already validated above
	}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		s.log.Warn("websocket upgrade failed", "requestId", logging.RequestID(r.Context()), "err", err)
		return
	}
	defer conn.Close()

	updates, cancel := s.mg.Subscribe()
	defer cancel()

	// Reader: only used to notice disconnects and answer pings.
	readerDone := make(chan struct{})
	go func() {
		defer close(readerDone)
		conn.SetReadLimit(wsMaxMsgSize)
		_ = conn.SetReadDeadline(time.Now().Add(wsPingPeriod * 2))
		conn.SetPongHandler(func(string) error {
			return conn.SetReadDeadline(time.Now().Add(wsPingPeriod * 2))
		})
		for {
			if _, _, err := conn.ReadMessage(); err != nil {
				return
			}
		}
	}()

	send := func(msg wsMessage) error {
		_ = conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
		return conn.WriteJSON(msg)
	}
	stats := s.mg.Stats()
	if err := send(wsMessage{Type: "snapshot", Tasks: s.mg.List(false), Stats: &stats}); err != nil {
		return
	}

	ping := time.NewTicker(wsPingPeriod)
	defer ping.Stop()
	for {
		select {
		case <-readerDone:
			return
		case <-r.Context().Done():
			return
		case tasks, ok := <-updates:
			if !ok {
				return
			}
			stats := s.mg.Stats()
			if err := send(wsMessage{Type: "tasks", Tasks: tasks, Stats: &stats}); err != nil {
				s.log.Debug("websocket client gone", "requestId", logging.RequestID(r.Context()), "err", err)
				return
			}
		case <-ping.C:
			_ = conn.SetWriteDeadline(time.Now().Add(wsWriteWait))
			if err := conn.WriteMessage(websocket.PingMessage, nil); err != nil {
				return
			}
		}
	}
}
