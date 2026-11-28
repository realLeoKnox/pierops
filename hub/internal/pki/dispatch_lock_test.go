package pki

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"
)

func TestRevocationLinearizesAfterAuthorizedDispatch(t *testing.T) {
	now := time.Now().UTC()
	_, _, _, svc := setupTestPKI(t, now)
	_, csr, err := GenerateNodeCSR("dispatch-node", DefaultTrustDomain)
	if err != nil {
		t.Fatal(err)
	}
	issued, err := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{NodeUUID: "dispatch-node", CSRPEM: csr, Now: now})
	if err != nil {
		t.Fatal(err)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	dispatch := make(chan error, 1)
	revoke := make(chan error, 1)
	go func() {
		dispatch <- svc.WithVerifiedClient(context.Background(), issued.ChainPEM, now, func(*VerifiedIdentity) error { close(entered); <-release; return nil })
	}()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("dispatch never authorized")
	}
	go func() {
		revoke <- svc.RevokeCertificate(context.Background(), issued.SerialNumber, "owner", "revoke", "", now)
	}()
	select {
	case err := <-revoke:
		t.Fatalf("revocation committed during held authorization: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	if err := <-dispatch; err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-revoke:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("revocation did not finish")
	}
	called := false
	err = svc.WithVerifiedClient(context.Background(), issued.ChainPEM, now, func(*VerifiedIdentity) error { called = true; return nil })
	if !errors.Is(err, ErrCertificateRevoked) || called {
		t.Fatalf("dispatch authorized after revocation commit: %v", err)
	}
}
func TestIndependentServicesDoNotLoseConcurrentRevocations(t *testing.T) {
	now := time.Now().UTC()
	_, _, authority, svc := setupTestPKI(t, now)
	other, err := NewService(svc.db, authority)
	if err != nil {
		t.Fatal(err)
	}
	var certs []*IssuedCertificate
	for _, node := range []string{"node-one", "node-two", "node-unrevoked"} {
		_, csr, e := GenerateNodeCSR(node, DefaultTrustDomain)
		if e != nil {
			t.Fatal(e)
		}
		issued, e := svc.IssueAndRegister(context.Background(), IssueAndRegisterRequest{NodeUUID: node, CSRPEM: csr, Now: now})
		if e != nil {
			t.Fatal(e)
		}
		certs = append(certs, issued)
	}
	var wg sync.WaitGroup
	for i, service := range []*Service{svc, other} {
		wg.Add(1)
		go func(i int, service *Service) {
			defer wg.Done()
			if err := service.RevokeCertificate(context.Background(), certs[i].SerialNumber, "owner", "concurrent", "", now); err != nil {
				t.Error(err)
			}
		}(i, service)
	}
	wg.Wait()
	ledger, err := loadRevocationLedger(authority.revocationLedgerPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, cert := range certs[:2] {
		if _, ok := ledger.RevokedSerials[cert.SerialNumber]; !ok {
			t.Fatal("concurrent revocation entry lost")
		}
	}
	if _, err = svc.VerifyRegisteredClientCertificate(context.Background(), certs[2].ChainPEM, now); err != nil {
		t.Fatalf("concurrent revocation corrupted watermark: %v", err)
	}
}
