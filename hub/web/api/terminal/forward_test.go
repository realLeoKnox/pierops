package terminal

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari/cmd/flags"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/audit"
	"github.com/komari-monitor/komari/web/connection"
)

func TestRecordingUnavailableClosesBothPeersBeforeForwarding(t *testing.T) {
	flags.DatabaseType = flags.DatabaseTypeSQLite
	flags.DatabaseFile = "file:rc1-terminal?mode=memory&cache=shared"
	db := dbcore.GetDBInstance()
	blocked := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(blocked, nil, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv(audit.RecordingDirEnv, blocked)
	pairs := make(chan *connection.SafeConn, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		up := websocket.Upgrader{}
		ws, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		pairs <- connection.NewSafeConn(ws)
	}))
	defer server.Close()
	dial := func() *websocket.Conn {
		ws, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.Close() })
		return ws
	}
	first, second := dial(), dial()
	b, a := <-pairs, <-pairs
	const id = "recording-unavailable"
	TerminalSessionsMutex.Lock()
	TerminalSessions[id] = &TerminalSession{UUID: "fixture", RequesterIp: "127.0.0.1", Agent: a, Browser: b, Forwarding: true}
	TerminalSessionsMutex.Unlock()
	defer closeSession(id)
	if err := second.WriteMessage(websocket.BinaryMessage, []byte("must not forward")); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { ForwardTerminal(id, b, a); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("forwarding continued without recording")
	}
	for _, ws := range []*websocket.Conn{first, second} {
		ws.SetReadDeadline(time.Now().Add(time.Second))
		if _, _, err := ws.ReadMessage(); err == nil || os.IsTimeout(err) {
			t.Fatalf("socket still open or forwarded data: %v", err)
		}
	}
	var row models.OperationAudit
	if err := db.Where("client_uuid = ? AND action = ? AND outcome = ?", "fixture", access.Terminal, "error").Last(&row).Error; err != nil || row.Reason != "recording_start_failed" {
		t.Fatalf("missing redacted audit: %v", err)
	}
}
