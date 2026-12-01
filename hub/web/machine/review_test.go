package machine

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/models"
	identity "github.com/komari-monitor/komari/internal/machine"
	store "github.com/komari-monitor/komari/internal/provisioning"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"github.com/komari-monitor/komari/web/api"
	provisionweb "github.com/komari-monitor/komari/web/provisioning"
	management "github.com/komari-monitor/komari/web/router"
	"github.com/pquerna/otp/totp"
)

func (f *tlsFixture) configurationReviewedHTTPBoundary(t *testing.T) {
	node := f.node(t, true)
	gin.SetMode(gin.TestMode)
	_, key, _ := ed25519.GenerateKey(nil)
	signer, _ := store.NewSigner(key)
	s, _ := store.NewStore(f.db, signer, nil)
	if e := s.Migrate(context.Background()); e != nil {
		t.Fatal(e)
	}
	h := provisionweb.NewHandler(s, f.s)
	r := gin.New()
	r.Use(api.IdentityMiddleware())
	management.RegisterWithProvisioning(r, h)
	for _, role := range []string{"owner", "viewer"} {
		id := "review-" + role
		if e := f.db.Create(&models.User{UUID: id, Username: id, Passwd: "test-unused", AccessRole: role, TwoFactor: "JBSWY3DPEHPK3PXP"}).Error; e != nil {
			t.Fatal(e)
		}
		f.db.Create(&models.Session{UUID: id, Session: "session-" + id, Expires: time.Now().Add(time.Hour)})
	}
	request := func(role, action string, body any, headers map[string]string) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "/api/admin/config/nodes/"+node.result.NodeUUID+"/"+action, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", "review-http-request")
		req.AddCookie(&http.Cookie{Name: "session_token", Value: "session-review-" + role})
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	now := time.Now()
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: node.result.NodeUUID, Revision: 1, IssuedAt: now.Unix() - 1, ExpiresAt: now.Unix() + 3600, Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}, RequestedCapabilities: []string{}}
	body := map[string]any{"confirm_uuid": p.NodeUUID, "proposal": p}
	for _, role := range []string{"", "viewer"} {
		if w := request(role, "preview", body, nil); w.Code == 200 {
			t.Fatal("nonowner preview")
		}
	}
	if w := request("owner", "preview", body, map[string]string{"Origin": "https://attacker.invalid"}); w.Code == 200 {
		t.Fatal("cross-site preview")
	}
	preview := request("owner", "preview", body, nil)
	if preview.Code != 200 {
		t.Fatal("unsigned preview incorrectly requires step-up", preview.Code, preview.Body)
	}
	current, _ := s.ReviewContext(context.Background(), p.NodeUUID)
	if current.Revision != 0 {
		t.Fatal("preview wrote publication")
	}
	var result struct {
		Data struct {
			ReviewID string `json:"review_id"`
		} `json:"data"`
	}
	json.Unmarshal(preview.Body.Bytes(), &result)
	publish := map[string]any{"confirm_uuid": p.NodeUUID, "review_id": result.Data.ReviewID}
	if w := request("owner", "review-publish", publish, nil); w.Code != 401 {
		t.Fatal("no OTP publish", w.Code)
	}
	code, _ := totp.GenerateCode("JBSWY3DPEHPK3PXP", time.Now())
	stepup := map[string]string{"X-2FA-Code": code}
	for _, headers := range []map[string]string{{"X-2FA-Code": code, "Origin": "https://attacker.invalid"}, {"X-2FA-Code": code, "Sec-Fetch-Site": "cross-site"}} {
		if w := request("owner", "review-publish", publish, headers); w.Code == 200 {
			t.Fatal("cross-site publish")
		}
	}
	for i := 0; i < 2; i++ {
		if w := request("owner", "review-publish", publish, stepup); w.Code != 200 {
			t.Fatal("review publish/retry", w.Code, w.Body)
		}
	}
	var count int64
	f.db.Model(&models.OperationAudit{}).Where("action = ? AND client_uuid = ?", "config.publish", p.NodeUUID).Count(&count)
	if count != 1 {
		t.Fatal("duplicate audit", count)
	}
	// A separately previewed next draft becomes stale after a competing publish.
	p.BaseRevision = 1
	p.Revision = 2
	body["proposal"] = p
	stale := request("owner", "preview", body, nil)
	if stale.Code != 200 {
		t.Fatal(stale.Code, stale.Body)
	}
	json.Unmarshal(stale.Body.Bytes(), &result)
	if _, e := s.Publish(context.Background(), p.NodeUUID, "review-owner", "competing-publish", p); e != nil {
		t.Fatal(e)
	}
	publish["review_id"] = result.Data.ReviewID
	if w := request("owner", "review-publish", publish, map[string]string{"X-2FA-Code": code, "Idempotency-Key": "new-stale-review"}); w.Code != 409 {
		t.Fatal("stale CAS", w.Code, w.Body)
	}
	if e := f.s.SetMode(context.Background(), p.NodeUUID, identity.ModeSuspended, "review-owner", "test reviewed freeze", time.Now()); e != nil {
		t.Fatal(e)
	}
	if w := request("owner", "review-publish", publish, stepup); w.Code == 200 {
		t.Fatal("frozen reviewed publish")
	}
}
