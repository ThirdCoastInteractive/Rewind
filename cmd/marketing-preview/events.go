package main

import (
	"net/http"
	"slices"
	"time"

	"github.com/gorilla/websocket"
)

const previewStreamProtocol = "rewind.sse.v1"

// servePreviewEvents keeps the read-only sample connected without inventing
// edits or production job progress. The complete timeline is in the first page.
// On HTTP, Rewind's client carries SSE over this WebSocket subprotocol.
func servePreviewEvents(w http.ResponseWriter, r *http.Request) {
	if websocket.IsWebSocketUpgrade(r) {
		servePreviewSocket(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	controller := http.NewResponseController(w)
	ticker := time.NewTicker(20 * time.Second)
	defer ticker.Stop()
	for {
		if _, err := w.Write([]byte(": read-only marketing preview\n\n")); err != nil {
			return
		}
		if err := controller.Flush(); err != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}

func servePreviewSocket(w http.ResponseWriter, r *http.Request) {
	if !slices.Contains(websocket.Subprotocols(r), previewStreamProtocol) {
		http.Error(w, "preview event protocol required", http.StatusBadRequest)
		return
	}
	// The default upgrader rejects an Origin whose host differs from this
	// localhost preview. No authentication or production service is involved.
	upgrader := websocket.Upgrader{Subprotocols: []string{previewStreamProtocol}}
	conn, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	conn.SetReadLimit(16 << 10)
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	var request struct {
		Type string `json:"type"`
	}
	if err := conn.ReadJSON(&request); err != nil || request.Type != "request" {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})
	_ = conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if err := conn.WriteJSON(map[string]any{"type": "headers", "status": http.StatusOK, "headers": map[string]string{"content-type": "text/event-stream", "cache-control": "no-store"}}); err != nil {
		return
	}
	if err := conn.WriteJSON(map[string]string{"type": "data", "data": ": read-only marketing preview\n\n"}); err != nil {
		return
	}
	// There are no mutable sample events. Read until the browser disconnects;
	// an additional data frame is not an editing command and ends this stream.
	_, _, _ = conn.ReadMessage()
}
