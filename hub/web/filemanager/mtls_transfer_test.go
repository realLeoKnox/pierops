package filemanager

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"github.com/gin-gonic/gin"
	"github.com/komari-monitor/komari/database/models"
	enroll "github.com/komari-monitor/komari/internal/enrollment"
	"github.com/komari-monitor/komari/internal/machine"
	"github.com/komari-monitor/komari/internal/pki"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRealMTLSTransferRejectsCrossNodeEvenWithValidTransferCredential(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	dir := t.TempDir()
	db, err := gorm.Open(sqlite.Open(filepath.Join(dir, "transfer.db")), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	sql, _ := db.DB()
	sql.SetMaxOpenConns(1)
	defer sql.Close()
	root, err := pki.GenerateRootCA(pki.RootCAOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	caDir := filepath.Join(dir, "pki")
	slot, err := pki.InitIssuingSlot(caDir, "test", "test only")
	if err != nil {
		t.Fatal(err)
	}
	csr, err := os.ReadFile(slot.CSRPath)
	if err != nil {
		t.Fatal(err)
	}
	issuer, err := pki.SignIssuingCA(root.Certificate, root.PrivateKey, csr, pki.IssueCAOptions{Now: now})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = pki.ActivateIssuingSlot(caDir, "test", issuer.CertificatePEM, root.CertificatePEM, now); err != nil {
		t.Fatal(err)
	}
	cfg, err := pki.ResolvePKIDirConfig(caDir, pki.DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	authority, err := pki.LoadIssuingAuthority(cfg, now)
	if err != nil {
		t.Fatal(err)
	}
	pk, err := pki.NewService(db, authority)
	if err != nil {
		t.Fatal(err)
	}
	service, err := machine.New(db, pk, filepath.Join(dir, "auth"))
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	// Confirmation creates a monitoring node through the existing model.
	if err = db.AutoMigrate(&models.Client{}); err != nil {
		t.Fatal(err)
	}
	pub, _, _ := ed25519.GenerateKey(nil)
	encoded, _ := v2.FormatPublicKey(pub)
	if err = service.ConfigureEnrollment(func() (string, string, bool) { return encoded, v2.PublicKeyID(pub), true }); err != nil {
		t.Fatal(err)
	}
	type node struct {
		uuid string
		pair tls.Certificate
	}
	makeNode := func() node {
		grant, e := service.Enrollment().CreateGrant(ctx, enroll.CreateGrantRequest{NodeName: "transfer", Now: now})
		if e != nil {
			t.Fatal(e)
		}
		key, csr, e := pki.GenerateNodeCSR(grant.Grant.NodeUUID, pki.DefaultTrustDomain)
		if e != nil {
			t.Fatal(e)
		}
		issued, e := service.Enrollment().Redeem(ctx, enroll.RedeemRequest{Token: grant.RawToken, RequestID: "transfer-request", CSRPEM: string(csr), Now: now})
		if e != nil {
			t.Fatal(e)
		}
		if _, e = service.Confirm(ctx, []byte(issued.ChainPEM), now); e != nil {
			t.Fatal(e)
		}
		pair, e := tls.X509KeyPair([]byte(issued.ChainPEM), key)
		if e != nil {
			t.Fatal(e)
		}
		return node{grant.Grant.NodeUUID, pair}
	}
	a, b := makeNode(), makeNode()
	router := gin.New()
	router.POST("/api/clients/transfer/:id", func(c *gin.Context) {
		verified, err := service.AuthenticateRequest(c.Request, false)
		if err != nil {
			c.AbortWithStatus(403)
			return
		}
		c.Request = c.Request.WithContext(verified)
		c.Set("client_uuid", machine.FromContext(verified).NodeUUID())
		AgentTransfer(c)
	})
	server := httptest.NewUnstartedServer(router)
	pool := x509.NewCertPool()
	pool.AddCert(root.Certificate)
	server.Config.ConnContext = service.ConnContext
	server.Listener = service.TrackListener(server.Listener)
	server.TLS = &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, ClientAuth: tls.RequireAndVerifyClientCert, ClientCAs: pool, SessionTicketsDisabled: true}
	server.StartTLS()
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	data := []byte("actual registered transfer owner only")
	transfer, err := newStreamTransfer(ctx, a.uuid, streamDownloadDirection, int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	defer transfer.close(nil)
	request := func(n node) *http.Response {
		client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS13, MaxVersion: tls.VersionTLS13, RootCAs: roots, Certificates: []tls.Certificate{n.pair}}}}
		defer client.CloseIdleConnections()
		req, e := http.NewRequest("POST", server.URL+"/api/clients/transfer/"+transfer.id, bytes.NewReader(data))
		if e != nil {
			t.Fatal(e)
		}
		req.Header.Set(streamTokenHeader, transfer.token)
		req.Header.Set("X-Node-UUID", a.uuid)
		response, e := client.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		return response
	}
	wrong := request(b)
	io.Copy(io.Discard, wrong.Body)
	wrong.Body.Close()
	if wrong.StatusCode != 401 {
		t.Fatal("cross-node transfer accepted", wrong.StatusCode)
	}
	received := make(chan []byte, 1)
	go func() { raw, _ := io.ReadAll(transfer.reader); received <- raw }()
	correct := request(a)
	io.Copy(io.Discard, correct.Body)
	correct.Body.Close()
	if correct.StatusCode != 200 {
		t.Fatal("valid owner transfer failed", correct.StatusCode)
	}
	if got := <-received; !bytes.Equal(got, data) {
		t.Fatal("transfer content mismatch")
	}
}
