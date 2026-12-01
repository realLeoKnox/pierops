package server

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"path/filepath"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/internal/pki"
	"github.com/komari-monitor/komari/internal/provisioning"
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
	inventory := func() ([]ed25519.PublicKey, error) {
		refs := append(append([]provisioning.PublicKeyFile{d.TicketKey}, d.CAKeys...), d.ReleaseKeys...)
		return provisioning.LiveInventory(pk.Authority(), ticket, os.Getenv("PIEROPS_MTLS_SERVER_CERT"), os.Getenv("PIEROPS_MTLS_SERVER_CA"), refs)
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
	if err = store.SetKeyInventory(inventory); err != nil || !signer.CanSign() {
		store.CloseFence()
		sql.Close()
		return fail
	}
	a.provisioning = web.NewHandler(store, a.machine)
	a.addCleanup("secure-provisioning", func(context.Context) error { store.CloseFence(); return sql.Close() })
	return nil
}
