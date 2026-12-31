package router

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari/database/accounts"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	agent "github.com/komari-monitor/komari/web/agent"
	"github.com/komari-monitor/komari/web/api/terminal"
	"github.com/pquerna/otp/totp"
)

type terminalMachine struct{}

func (terminalMachine) CanControl(string) bool                                         { return true }
func (terminalMachine) WithControl(_ context.Context, _ string, fn func() error) error { return fn() }

func TestTerminalPreparationLifecycle(t *testing.T) {
	r := operationRouter(t)
	db := dbcore.GetDBInstance()
	public, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	if err = agent.SetSigningKey(priv); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(agent.ConfigureMachineAuthorization(terminalMachine{}))
	_, key, _ := agent.SigningPublicKeyInfo()
	const node = "node-a"
	const path = "/api/admin/client/node-a/terminal"
	const token = "test-session-operator"
	const second = "another-operator-session"
	if err = db.Create(&models.Session{Session: second, UUID: "operator", Expires: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	grant := models.AccessGrant{UserUUID: "operator", ClientUUID: node, Action: access.Terminal}
	agent.MarkV2Client(node)
	agent.KeepAlivePresence(node, 55, time.Minute)
	t.Cleanup(func() {
		terminal.CloseNodeSessions(node)
		agent.SetPresence(node, 55, false)
		agent.DeleteConnectedClients(node)
		agent.DeleteLatestReport(node)
	})
	report := func() {
		agent.RecordReport(v2.Report{UUID: node, ControlPolicy: &v2.ControlPolicy{Node: node, Version: v2.ControlPolicyVersion, KeyID: key, Epoch: strings.Repeat("1", 32), Capabilities: []string{access.Terminal}}})
	}
	report()
	server := httptest.NewServer(r)
	defer server.Close()
	prepare := func(origin, query, code string, want int) string {
		t.Helper()
		req := httptest.NewRequest("POST", server.URL+path+"/prepare"+query, nil)
		req.AddCookie(&http.Cookie{Name: "session_token", Value: token})
		req.Header.Set("Origin", origin)
		if code != "" {
			req.Header.Set("X-2FA-Code", code)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("prepare got %d, expected %d", w.Code, want)
		}
		if want != 200 {
			return ""
		}
		var result struct {
			Data struct {
				ID      string    `json:"prepare_id"`
				Expires time.Time `json:"expires_at"`
			}
		}
		if json.Unmarshal(w.Body.Bytes(), &result) != nil || result.Data.ID == "" || !result.Data.Expires.After(time.Now()) || w.Header().Get("Cache-Control") != "no-store" || strings.Contains(w.Body.String(), token) {
			t.Fatal("invalid preparation response")
		}
		return result.Data.ID
	}
	dial := func(endpoint, q, cookie string, want int) string {
		t.Helper()
		ws, res, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+endpoint+q, http.Header{"Origin": {server.URL}, "Cookie": {"session_token=" + cookie}})
		if res == nil || res.StatusCode != want {
			t.Fatalf("upgrade got %v, expected %d", res, want)
		}
		if want != 101 {
			if err == nil {
				t.Fatal("unexpected socket")
			}
			res.Body.Close()
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { ws.Close() })
		ws.SetReadDeadline(time.Now().Add(3 * time.Second))
		var msg struct {
			ID string `json:"request_id"`
		}
		if err = ws.ReadJSON(&msg); err != nil || msg.ID == "" {
			t.Fatal("no terminal ID", err)
		}
		if _, _, err := ws.ReadMessage(); err != nil {
			t.Fatal("dispatch failed", err)
		}
		return msg.ID
	}
	prepare(server.URL, "", "", 403)
	if err = db.Create(&grant).Error; err != nil {
		t.Fatal(err)
	}
	prepare("https://other.invalid", "", "", 403)
	prepare(server.URL, "?otp=test", "", 400)
	pre := prepare(server.URL, "", "", 200)
	agent.ClearControlPolicy(node)
	dial(path, "?prepare_id="+pre, token, 409)
	report()
	dial(path, "?prepare_id="+pre, token, 403)
	pre = prepare(server.URL, "", "", 200)
	if err = db.Where("user_uuid = ? AND action = ?", "operator", access.Terminal).Delete(&models.AccessGrant{}).Error; err != nil {
		t.Fatal(err)
	}
	dial(path, "?prepare_id="+pre, token, 403)
	if err = db.Create(&models.AccessGrant{UserUUID: "operator", ClientUUID: node, Action: access.Terminal}).Error; err != nil {
		t.Fatal(err)
	}
	dial(path, "?prepare_id="+pre, token, 403)
	stale := prepare(server.URL, "", "", 200)
	user, err := accounts.GetUserByUUID("operator")
	if err != nil {
		t.Fatal(err)
	}
	factor, err := totp.Generate(totp.GenerateOpts{Issuer: "test", AccountName: "operator"})
	if err != nil {
		t.Fatal(err)
	}
	if err = accounts.Enable2Fa(user, factor.Secret()); err != nil {
		t.Fatal(err)
	}
	dial(path, "?prepare_id="+stale, token, 403)
	prepare(server.URL, "", "", 401)
	prepare(server.URL, "", "wrong", 401)
	code, err := totp.GenerateCode(factor.Secret(), time.Now())
	if err != nil {
		t.Fatal(err)
	}
	pre = prepare(server.URL, "", code, 200)
	q := "?prepare_id=" + pre
	for _, bad := range []string{"", "?2fa_code=x", q + "&otp=x", q + "&request_id=x", q + "&prepare_id=x"} {
		dial(path, bad, token, 400)
	}
	dial(path, q, second, 403)
	dial(path, q, "test-session-owner", 403)
	dial("/api/admin/client/node-b/terminal", q, token, 403)
	if len(agent.TakeV2Events(node, nil, 4)) != 0 {
		t.Fatal("premature dispatch")
	}
	id := dial(path, q, token, 101)
	events := agent.TakeV2Events(node, nil, 4)
	if len(events) != 1 || events[0].Method != v2.MethodAgentTerminal {
		t.Fatal("missing signed terminal event")
	}
	ticket, err := v2.VerifyOperation(node, public, events[0].Method, events[0].Params, time.Now(), 0)
	if err != nil || ticket.RequestID != id {
		t.Fatal("ticket mismatch", err)
	}
	agent.AckV2Events(node, []string{events[0].ID})
	dial(path, q, token, 403)
	resume := "?request_id=" + id
	dial(path, resume, second, 404)
	dial(path, resume, "test-session-owner", 404)
	if dial(path, resume, token, 101) != id {
		t.Fatal("reattach created a new session")
	}
	for _, event := range agent.TakeV2Events(node, nil, 4) {
		agent.AckV2Events(node, []string{event.ID})
	}
}
