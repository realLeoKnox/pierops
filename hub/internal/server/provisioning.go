package server

import (
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/internal/pki"
	"github.com/komari-monitor/komari/internal/provisioning"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	web "github.com/komari-monitor/komari/web/provisioning"
)

func (a *App) configureProvisioning(pk *pki.Service, ticket ed25519.PublicKey) error {
	path := os.Getenv("PIEROPS_PROVISIONING_MANIFEST")
	if path == "" {
		return nil
	}
	fail := errors.New("secure provisioning deployment rejected")
	if a.mtlsConfig == nil || pk == nil || !pk.Enabled() {
		return fail
	}
	d, err := provisioning.LoadDeployment(path)
	if err != nil {
		return fail
	}
	// Never permit a different configuration DB from the real Hub identity DB.
	var entries []struct{ Name, File string }
	if dbcore.GetDBInstance().Raw("PRAGMA database_list").Scan(&entries).Error != nil {
		return fail
	}
	actual := ""
	for _, entry := range entries {
		if entry.Name == "main" {
			actual = entry.File
		}
	}
	actual, err = filepath.EvalSymlinks(actual)
	if err != nil {
		return fail
	}
	expected, err := filepath.EvalSymlinks(d.DatabasePath)
	if err != nil || actual != expected {
		return fail
	}
	signer, err := d.LoadSigner()
	if err != nil {
		return fail
	}
	known, err := pk.Authority().ProvisioningKeys(time.Now().UTC())
	if err != nil {
		return fail
	}
	known = append(known, ticket)
	// Explicit ServerAuth roots are required: a system CertPool cannot reliably
	// expose its complete key inventory. Include leaf/intermediate and root keys.
	certPath, rootPath := os.Getenv("PIEROPS_MTLS_SERVER_CERT"), os.Getenv("PIEROPS_MTLS_SERVER_CA")
	if rootPath == "" {
		return fail
	}
	for _, file := range []string{certPath, rootPath} {
		raw, e := pki.ReadTransportBundle(file)
		if e != nil {
			return fail
		}
		for len(raw) > 0 {
			block, rest := pem.Decode(raw)
			if block == nil {
				return fail
			}
			raw = rest
			cert, e := x509.ParseCertificate(block.Bytes)
			if e != nil {
				return fail
			}
			if pub, ok := cert.PublicKey.(ed25519.PublicKey); ok {
				known = append(known, pub)
			}
		}
	}
	// Release signing is not implemented in this baseline; explicit release
	// references, if configured, are checked by LoadSigner as well.
	pubID := d.ExpectedKeyID
	for _, pub := range known {
		if v2.ConfigSigningKeyID(pub) == pubID {
			return fail
		}
	}
	db, err := d.OpenDatabase(false)
	if err != nil {
		return fail
	}
	sql, err := db.DB()
	if err != nil {
		return fail
	}
	store, err := provisioning.OpenFencedStore(db, signer, nil, d.FenceOptions())
	if err != nil {
		sql.Close()
		return fail
	}
	a.provisioning = web.NewHandler(store, a.machine)
	a.addCleanup("secure-provisioning", func(context.Context) error { store.CloseFence(); return sql.Close() })
	return nil
}
