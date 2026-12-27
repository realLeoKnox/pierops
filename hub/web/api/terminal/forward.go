package terminal

import (
	"encoding/json"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari/database/auditlog"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/internal/audit"
	"github.com/komari-monitor/komari/web/connection"
)

func ForwardTerminal(id string, browser, agent *connection.SafeConn) {
	if browser == nil || agent == nil {
		return
	}
	TerminalSessionsMutex.Lock()
	session := TerminalSessions[id]
	if session == nil {
		TerminalSessionsMutex.Unlock()
		return
	}
	authMeta, nodeUUID := session.AuthMeta, session.UUID
	requesterIp, userUUID := "", ""
	if session != nil && session.Browser == browser && session.Agent == agent {
		requesterIp, userUUID = session.RequesterIp, session.UserUUID
	}
	TerminalSessionsMutex.Unlock()
	if requesterIp == "" {
		return
	}

	recorder, err := audit.StartRecording(dbcore.GetDBInstance(), id, access.Actor(authMeta), nodeUUID)
	if err != nil {
		suspendSession(id, browser, agent)
		_ = access.Default().Audit(authMeta, access.Terminal, nodeUUID, "error", "recording_start_failed")
		return
	}
	defer func() {
		if err := recorder.Close("completed"); err != nil {
			_ = access.Default().Audit(authMeta, access.Terminal, nodeUUID, "error", "recording_finalize_failed")
		}
	}()
	auditlog.Log(requesterIp, userUUID, "established, terminal id:"+id, "terminal")
	established_time := time.Now()
	errChan := make(chan error, 3)
	done := make(chan struct{})
	defer close(done)
	checkAccess := func() error {
		if err := access.Default().Check(authMeta, access.Terminal, nodeUUID); err != nil {
			_ = access.Default().Authorize(authMeta, access.Terminal, nodeUUID)
			return err
		}
		return nil
	}
	go func() {
		ticker := time.NewTicker(5 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-done:
				return
			case <-ticker.C:
				if err := checkAccess(); err != nil {
					errChan <- err
					return
				}
			}
		}
	}()

	go func() {
		for {
			messageType, data, err := browser.ReadMessage()
			if err != nil {
				errChan <- err
				return
			}
			if err := checkAccess(); err != nil {
				errChan <- err
				return
			}

			if messageType == websocket.TextMessage {
				var control struct {
					Type string `json:"type"`
					Cols int    `json:"cols"`
					Rows int    `json:"rows"`
				}
				if json.Unmarshal(data, &control) == nil {
					if control.Type == "heartbeat" {
						continue
					}
					if control.Type == "resize" {
						if err := recorder.RecordResize(control.Cols, control.Rows); err != nil {
							errChan <- err
							return
						}
					}
					if control.Type == "close" {
						_ = agent.WriteJSON(gin.H{"type": "close"})
						closeSession(id)
						errChan <- nil
						return
					}
				}
				if len(data) > 0 && data[0] == '{' {
					err = agent.WriteMessage(websocket.TextMessage, data)
				} else {
					err = agent.WriteMessage(websocket.BinaryMessage, data)
				}
			} else {
				err = agent.WriteMessage(websocket.BinaryMessage, data)
			}

			if err != nil {
				errChan <- err
				return
			}
		}
	}()

	go func() {
		for {
			_, data, err := agent.ReadMessage()
			if err != nil {
				errChan <- err
				return
			}
			if err := recorder.RecordOutput(data); err != nil {
				errChan <- err
				return
			}
			err = browser.WriteMessage(websocket.BinaryMessage, data)
			if err != nil {
				errChan <- err
				return
			}
		}
	}()

	// 等待错误或主动关闭
	<-errChan
	suspendSession(id, browser, agent)
	disconnect_time := time.Now()
	auditlog.Log(requesterIp, userUUID, "disconnected, terminal id:"+id+", duration:"+disconnect_time.Sub(established_time).String(), "terminal")
}
