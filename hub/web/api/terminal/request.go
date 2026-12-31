package terminal

import (
	"context"
	"crypto/rand"
	"net/http"
	"net/url"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/internal/access"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	logger "github.com/komari-monitor/komari/utils/log"
	agent_runtime "github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/api"
)

func dispatchTerminalRequest(ctx context.Context, uuid, id string) bool {
	operation, err := agent_runtime.PrepareOperation(ctx, uuid, v2.MethodAgentTerminal, v2.TerminalRequestParams{RequestID: id})
	return err == nil && operation.Dispatch()
}

func RequestTerminal(c *gin.Context) {
	b, ok := browserIdentity(c)
	if !ok {
		return
	}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	id, prep := query.Get("request_id"), query.Get("prepare_id")
	if err != nil || len(query) != 1 || len(query["request_id"])+len(query["prepare_id"]) != 1 || (id == "" && prep == "") || !api.IsWebSocketUpgrade(c) {
		api.RespondError(c, 400, "Expected a single terminal reference and WebSocket upgrade")
		return
	}
	if prep != "" && !preparations.consume(prep, b) {
		api.RespondError(c, 403, "Invalid or expired terminal preparation")
		return
	}
	uuid, userID := b.node, b.user
	if !api.AuthorizeOperation(c, access.Terminal, uuid) {
		return
	}
	if id != "" {
		TerminalSessionsMutex.Lock()
		allowed := ownsBrowser(TerminalSessions[id], b)
		TerminalSessionsMutex.Unlock()
		if !allowed {
			api.RespondError(c, http.StatusNotFound, "Terminal session not found")
			return
		}
	}
	if !ready(c, uuid) {
		return
	}
	conn, err := api.UpgradeSafeConn(c)
	if err != nil {
		return
	}

	if id != "" {
		waiting, ok := attachBrowser(id, b, conn)
		if !ok {
			conn.WriteMessage(1, []byte("Terminal session expired\n终端会话已过期\n"))
			conn.Close()
			return
		}
		conn.SetCloseHandler(func(code int, text string) error {
			logger.InfoArgs("terminal", "Terminal browser connection closed:", code, text)
			suspendSession(id, conn, nil)
			return nil
		})
		conn.WriteJSON(gin.H{"request_id": id})
		if !dispatchTerminalRequest(c.Request.Context(), uuid, id) {
			conn.WriteMessage(1, []byte("Client offline!\n被控端离线!\n"))
			closeSession(id)
			return
		}
		if waiting {
			conn.WriteMessage(1, []byte("等待被控端连接 waiting for agent...\n"))
		}
		maybeStartForwarding(id)
		return
	}

	// 新建一个终端连接
	id = rand.Text()
	session := &TerminalSession{
		browser:     b,
		AuthMeta:    api.OperationMeta(c),
		UserUUID:    userID,
		UUID:        uuid,
		Browser:     conn,
		Agent:       nil,
		RequesterIp: c.ClientIP(),
	}

	TerminalSessionsMutex.Lock()
	TerminalSessions[id] = session
	scheduleCleanup(id, session)
	TerminalSessionsMutex.Unlock()
	conn.SetCloseHandler(func(code int, text string) error {
		logger.InfoArgs("terminal", "Terminal browser connection closed:", code, text)
		suspendSession(id, conn, nil)
		return nil
	})
	conn.WriteJSON(gin.H{"request_id": id})
	if !dispatchTerminalRequest(c.Request.Context(), uuid, id) {
		conn.Close()
		closeSession(id)
		return
	}
	conn.WriteMessage(1, []byte("等待被控端连接 waiting for agent...\n"))
	//auditlog.Log(c.ClientIP(), userID, "request, terminal id:"+id+",client:"+session.UUID, "terminal")
}
