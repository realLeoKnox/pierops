package router

import (
	"bytes"
	"encoding/json"
	"github.com/gorilla/websocket"
	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/config"
	"github.com/komari-monitor/komari/pkg/rpc"
	"github.com/pquerna/otp/totp"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestHighRiskOperationsRequireStepUpAcrossRESTAndRPC(t *testing.T) {
	router := operationRouter(t)
	db := dbcore.GetDBInstance()
	secret := "JBSWY3DPEHPK3PXP"
	if err := db.Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", secret).Error; err != nil {
		t.Fatal(err)
	}
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"/api/admin/client/node-a/docker/containers/123456789abc/stop", "/api/admin/client/node-a/file/upload"} {
		for _, valid := range []bool{false, true} {
			req := httptest.NewRequest("POST", path, strings.NewReader(`{}`))
			req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Content-Type", "application/json")
			if valid {
				req.Header.Set("X-2FA-Code", code)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			if !valid && response.Code != 401 {
				t.Fatalf("%s bypassed step-up: %d", path, response.Code)
			}
			if valid && response.Code == 401 {
				t.Fatalf("%s rejected a valid step-up", path)
			}
		}
	}
	for _, method := range []string{"dbQuery", "dbExec", "getClientToken", "addClient", "editClient", "removeClient", "editSettings", "setOidcProvider", "switchAgentVersion", "fileDelete", "fileChmod", "getSessions", "getSettings"} {
		for _, valid := range []bool{false, true} {
			payload := map[string]any{"jsonrpc": "2.0", "id": method, "method": "admin:" + method, "params": map[string]any{}}
			raw, _ := json.Marshal(payload)
			req := httptest.NewRequest("POST", "/api/rpc2", bytes.NewReader(raw))
			req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
			req.Header.Set("Content-Type", "application/json")
			if valid {
				req.Header.Set("X-2FA-Code", code)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			text := response.Body.String()
			if !valid && !strings.Contains(text, "2FA code is required") {
				t.Fatalf("%s bypassed RPC step-up: %d %s", method, response.Code, text)
			}
			if valid && strings.Contains(text, "2FA code is required") {
				t.Fatalf("%s refused valid step-up", method)
			}
		}
	}
	// API keys retain their established explicit owner-level, non-browser policy.
	key := "test-only-api-key-for-stepup-matrix"
	if err = config.Set(config.ApiKeyKey, key); err != nil {
		t.Fatal(err)
	}
	defer config.Set(config.ApiKeyKey, "")
	req := httptest.NewRequest("POST", "/api/rpc2", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"admin:dbExec","params":{}}`))
	req.Header.Set("Authorization", "Bearer "+key)
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if strings.Contains(response.Body.String(), "2FA code is required") {
		t.Fatal("API-key policy changed")
	}
}

func TestDatabaseStepUpIsPerWebSocketMessage(t *testing.T) {
	router := operationRouter(t)
	secret := "JBSWY3DPEHPK3PXP"
	if err := dbcore.GetDBInstance().Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", secret).Error; err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(router)
	defer server.Close()
	headers := http.Header{"Cookie": []string{"session_token=test-session-owner"}, "Origin": []string{server.URL}}
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http")+"/api/rpc2", headers)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	for _, withCode := range []bool{false, true, false} {
		params := map[string]any{}
		if withCode {
			code, err := totp.GenerateCode(secret, time.Now())
			if err != nil {
				t.Fatal(err)
			}
			params["2fa_code"] = code
		}
		if err = conn.WriteJSON(rpc.NewRequest(1, "admin:dbExec", params)); err != nil {
			t.Fatal(err)
		}
		var response rpc.JsonRpcResponse
		if err = conn.ReadJSON(&response); err != nil {
			t.Fatal(err)
		}
		if response.Error == nil {
			t.Fatal("invalid SQL payload unexpectedly executed")
		}
		missing := strings.Contains(response.Error.Message, "2FA code is required")
		if missing == withCode {
			t.Fatal("WS step-up was cached across messages or valid code rejected", response.Error)
		}
	}
}

type unreadUploadBody struct{ reads int }

func (b *unreadUploadBody) Read(p []byte) (int, error) { b.reads++; return 0, io.EOF }
func (*unreadUploadBody) Close() error                 { return nil }
func TestUploadStepUpDoesNotBufferBinaryBodies(t *testing.T) {
	router := operationRouter(t)
	if err := dbcore.GetDBInstance().Model(&models.User{}).Where("uuid = ?", "owner").Update("two_factor", "JBSWY3DPEHPK3PXP").Error; err != nil {
		t.Fatal(err)
	}
	body := &unreadUploadBody{}
	req := httptest.NewRequest("POST", "/api/admin/client/node-a/file/upload?operation=chunk", nil)
	req.Body = body
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("X-Requested-With", "PierOps")
	req.AddCookie(&http.Cookie{Name: "session_token", Value: "test-session-owner"})
	req.Header.Set("Content-Type", "application/octet-stream")
	response := httptest.NewRecorder()
	router.ServeHTTP(response, req)
	if response.Code != 401 || body.reads != 0 {
		t.Fatal("step-up consumed a file body before rejecting", response.Code, body.reads)
	}
}
