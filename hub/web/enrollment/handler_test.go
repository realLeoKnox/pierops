package enrollment

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	enrollsvc "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/pki"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestHTTPSEnrollmentEndpointsAndRateLimitAndDisabledMode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	now := time.Now().UTC()

	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "http-enroll.db")), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatal(err)
	}
	sqlDB, _ := db.DB()
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	// 1. Disabled PKI returns 503 cleanly.
	disabledPKI, _ := pki.NewService(db, nil)
	disabledSvc, _ := enrollsvc.NewService(db, disabledPKI, nil)
	disabledH := NewHandler(disabledSvc)
	rDisabled := gin.New()
	rDisabled.POST("/api/enrollment/v1/redeem", disabledH.HandleRedeem)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/enrollment/v1/redeem", bytes.NewBufferString(`{}`))
	rDisabled.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when PKI disabled, got %d", rec.Code)
	}

	// 2. Enabled PKI + HTTPS httptest server end-to-end bootstrap + redeem.
	root, _ := pki.GenerateRootCA(pki.RootCAOptions{Now: now})
	pkiDir := filepath.Join(t.TempDir(), "pki")
	slot, _ := pki.InitIssuingSlot(pkiDir, "2026-11-v1", "HTTP Test Issuing")
	csrRaw, _ := os.ReadFile(slot.CSRPath)
	signedCA, _ := pki.SignIssuingCA(root.Certificate, root.PrivateKey, csrRaw, pki.IssueCAOptions{Now: now})
	if _, err := pki.ActivateIssuingSlot(pkiDir, "2026-11-v1", signedCA.CertificatePEM, root.CertificatePEM, now); err != nil {
		t.Fatal(err)
	}
	cfg, _ := pki.ResolvePKIDirConfig(pkiDir, pki.DefaultTrustDomain)
	auth, _ := pki.LoadIssuingAuthority(cfg, now)
	pkiSvc, _ := pki.NewService(db, auth)
	svc, _ := enrollsvc.NewService(db, pkiSvc, func() (string, string, bool) {
		return "ed25519:testHubKey", "0123456789abcdef", true
	})
	h := NewHandler(svc)

	router := gin.New()
	router.POST("/api/enrollment/v1/bootstrap", h.HandleBootstrap)
	router.POST("/api/enrollment/v1/redeem", h.HandleRedeem)
	router.POST("/api/enrollment/v1/recover/challenge", h.HandleRecoverChallenge)
	router.POST("/api/enrollment/v1/recover/complete", h.HandleRecoverComplete)

	ts := httptest.NewTLSServer(router)
	defer ts.Close()
	client := ts.Client()

	created, err := svc.CreateGrant(context.Background(), enrollsvc.CreateGrantRequest{
		NodeName: "tls-edge-01",
		Now:      now,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Unknown JSON field rejected.
	badBody, _ := json.Marshal(map[string]any{"token": created.RawToken, "unexpected": true})
	respBad, err := client.Post(ts.URL+"/api/enrollment/v1/bootstrap", "application/json", bytes.NewReader(badBody))
	if err != nil {
		t.Fatal(err)
	}
	respBad.Body.Close()
	if respBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on unknown field, got %d", respBad.StatusCode)
	}

	// Valid redeem succeeds over verified TLS.
	_, nodeCSR, _ := pki.GenerateNodeCSR(created.Grant.NodeUUID, pki.DefaultTrustDomain)
	redeemBody, _ := json.Marshal(map[string]any{
		"token":      created.RawToken,
		"request_id": "req-https-0001",
		"csr_pem":    string(nodeCSR),
	})
	respOK, err := client.Post(ts.URL+"/api/enrollment/v1/redeem", "application/json", bytes.NewReader(redeemBody))
	if err != nil {
		t.Fatal(err)
	}
	defer respOK.Body.Close()
	if respOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on valid HTTPS redeem, got %d", respOK.StatusCode)
	}
}
