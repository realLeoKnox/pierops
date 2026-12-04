//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/provisioning"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestFailureStageDoesNotExposeInput(t *testing.T) {
	var out, errs bytes.Buffer
	privatePath := filepath.Join(t.TempDir(), "private-test-manifest.json")
	if code := run([]string{"check", "--manifest", privatePath}, &out, &errs); code != 1 || !strings.Contains(errs.String(), "stage=manifest") || strings.Contains(errs.String(), privatePath) {
		t.Fatal("unsafe manifest diagnosis", code, errs.String())
	}
	manifest, d := cliFixture(t)
	d.ExpectedKeyID = "config-ed25519-sha256:" + strings.Repeat("0", 64)
	raw, _ := json.Marshal(d)
	if err := os.WriteFile(manifest, raw, 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errs.Reset()
	if code := run([]string{"check", "--manifest", manifest}, &out, &errs); code != 1 || !strings.Contains(errs.String(), "stage=signer_and_key_inventory") || strings.Contains(errs.String(), d.KeyDirectory) || strings.Contains(errs.String(), d.ExpectedKeyID) {
		t.Fatal("unsafe signer diagnosis", code, errs.String())
	}
}

func cliFixture(t *testing.T) (string, provisioning.Deployment) {
	t.Helper()
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	keydir := t.TempDir()
	os.Chmod(keydir, 0700)
	fencedir := t.TempDir()
	os.Chmod(fencedir, 0700)
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{101}, 32))
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	write := func(name string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(keydir, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("config.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	for name, seed := range map[string]byte{"ticket.pem": 102, "ca.pem": 103} {
		pub := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{seed}, 32)).Public()
		der, err := x509.MarshalPKIXPublicKey(pub)
		if err != nil {
			t.Fatal(err)
		}
		write(name, pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}))
	}
	dbpath := filepath.Join(dir, "hub ? # data.db")
	// Use a proper URI in the fixture as well; special path characters must not
	// become query options or select another database in the production tool.
	d := provisioning.Deployment{Version: 1, DatabasePath: dbpath, KeyDirectory: keydir, SigningKeyFile: "config.pem", ExpectedKeyID: v2.ConfigSigningKeyID(key.Public().(ed25519.PublicKey)), InstanceID: "test-config-tool-instance", FenceDirectory: fencedir, TicketKey: provisioning.PublicKeyFile{Directory: keydir, Name: "ticket.pem"}, CAKeys: []provisioning.PublicKeyFile{{Directory: keydir, Name: "ca.pem"}}, ReleaseKeys: []provisioning.PublicKeyFile{}, InventoryComplete: true}
	// Bootstrap an existing Hub database in a separate ordinary filename, then
	// rename it before configuring the tool; no protected service is running.
	initial := filepath.Join(dir, "initial.db")
	db, err := gorm.Open(sqlite.Open(initial), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	if err := db.AutoMigrate(&models.Client{}); err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	sql.Close()
	if err := os.Rename(initial, dbpath); err != nil {
		t.Fatal(err)
	}
	os.Chmod(dbpath, 0600)
	db, err = d.OpenDatabase(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("PRAGMA journal_mode=WAL").Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.Client{UUID: "11111111-1111-4111-8111-111111111111"}).Error; err != nil {
		t.Fatal(err)
	}
	sql, _ = db.DB()
	sql.Close()
	raw, err := json.MarshalIndent(d, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(keydir, "deployment.json")
	write("deployment.json", raw)
	return file, d
}
func invoke(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	var out, errout bytes.Buffer
	code := run(args, &out, &errout)
	return code, out.String(), errout.String()
}

func TestOfflineToolInitCheckAndIdempotentRecover(t *testing.T) {
	file, d := cliFixture(t)
	if code, _, _ := invoke(t, "init", "--manifest", file); code != 2 {
		t.Fatal("missing confirmation accepted", code)
	}
	if _, err := os.Stat(filepath.Join(d.FenceDirectory, "fence.json")); !os.IsNotExist(err) {
		t.Fatal("unconfirmed init wrote state")
	}
	if code, _, _ := invoke(t, "init", "--manifest", file, "--confirm-instance", "wrong-instance"); code != 2 {
		t.Fatal("wrong confirmation accepted")
	}
	if code, out, errout := invoke(t, "init", "--manifest", file, "--confirm-instance", d.InstanceID); code != 0 || !strings.Contains(out, `"state":"ready"`) {
		t.Fatal(code, out, errout)
	}
	before, err := os.ReadFile(filepath.Join(d.FenceDirectory, "fence.json"))
	if err != nil {
		t.Fatal(err)
	}
	if code, out, errout := invoke(t, "check", "--manifest", file); code != 0 || !strings.Contains(out, `"read_only":true`) {
		t.Fatal(code, out, errout)
	}
	after, _ := os.ReadFile(filepath.Join(d.FenceDirectory, "fence.json"))
	if !bytes.Equal(before, after) {
		t.Fatal("check changed fence")
	}
	if code, _, _ := invoke(t, "init", "--manifest", file, "--confirm-instance", d.InstanceID); code == 0 {
		t.Fatal("existing trust reset")
	}
	if code, out, errout := invoke(t, "recover", "--manifest", file, "--confirm-instance", d.InstanceID); code != 0 || !strings.Contains(out, `"state":"ready"`) {
		t.Fatal(code, out, errout)
	}
	db, err := d.OpenDatabase(true)
	if err != nil {
		t.Fatal(err)
	}
	sql, _ := db.DB()
	defer sql.Close()
	if err := db.Exec("CREATE TABLE forbidden_write (id INTEGER)").Error; err == nil {
		t.Fatal("check connection allowed SQL mutation")
	}
}

func TestOfflineToolLoadedDeploymentPublishesThroughProtectedStore(t *testing.T) {
	file, d := cliFixture(t)
	if code, _, errout := invoke(t, "init", "--manifest", file, "--confirm-instance", d.InstanceID); code != 0 {
		t.Fatal(code, errout)
	}
	loaded, err := provisioning.LoadDeployment(file)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := loaded.LoadSigner()
	if err != nil {
		t.Fatal(err)
	}
	db, err := loaded.OpenDatabase(false)
	if err != nil {
		t.Fatal(err)
	}
	sql, _ := db.DB()
	defer sql.Close()
	store, err := provisioning.OpenFencedStore(db, signer, nil, loaded.FenceOptions())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	node := "11111111-1111-4111-8111-111111111111"
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: node, Revision: 1, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}}
	publication, err := store.Publish(context.Background(), node, "test-owner", "tool-test-publish", p)
	if err != nil {
		t.Fatal(err)
	}
	ack := v2.ConfigAck{Version: 1, Mode: v2.ConfigCandidateAccepted, Revision: 1, Digest: publication.Digest}
	if _, err := store.Acknowledge(context.Background(), node, strings.Repeat("1", 32), "sha256:"+strings.Repeat("a", 64), ack); err != nil {
		t.Fatal(err)
	}
	store.CloseFence()
	if code, out, errout := invoke(t, "check", "--manifest", file); code != 0 || !strings.Contains(out, `"database_sequence":2`) {
		t.Fatal(code, out, errout)
	}
}

func TestOfflineToolRejectsManifestAliasesAndMissingFiles(t *testing.T) {
	file, d := cliFixture(t)
	original, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{`null`, string(original) + ` {}`, strings.Replace(string(original), `"version": 1`, `"version":1,"version":1`, 1), strings.Replace(string(original), `"version": 1`, `"Version":1`, 1), strings.Replace(string(original), `"version": 1`, `"version":1,"unknown":true`, 1), strings.Replace(string(original), `"inventory_complete": true`, `"inventory_complete":false`, 1)} {
		if err := os.WriteFile(file, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		if code, out, errout := invoke(t, "check", "--manifest", file); code == 0 || strings.Contains(out+errout, d.KeyDirectory) {
			t.Fatal("invalid manifest accepted/leaked", code, out, errout)
		}
	}
	if err := os.WriteFile(file, original, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(file, 0644); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := invoke(t, "check", "--manifest", file); code == 0 {
		t.Fatal("public manifest accepted")
	}
	if err := os.Chmod(file, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(d.DatabasePath); err != nil {
		t.Fatal(err)
	}
	if code, _, _ := invoke(t, "init", "--manifest", file, "--confirm-instance", d.InstanceID); code == 0 {
		t.Fatal("missing database created")
	}
	if _, err := os.Stat(d.DatabasePath); !os.IsNotExist(err) {
		t.Fatal("tool created missing DB")
	}
}

func TestOfflineCheckDoesNotRecoverPendingAndRecoverOnlyMovesForward(t *testing.T) {
	file, d := cliFixture(t)
	if code, _, errout := invoke(t, "init", "--manifest", file, "--confirm-instance", d.InstanceID); code != 0 {
		t.Fatal(code, errout)
	}
	path := filepath.Join(d.FenceDirectory, "fence.json")
	type point struct {
		Sequence uint64 `json:"sequence"`
		Digest   string `json:"digest"`
	}
	type ledger struct {
		Version    int    `json:"version"`
		InstanceID string `json:"instance_id"`
		KeyID      string `json:"key_id"`
		Committed  point  `json:"committed"`
		Pending    *point `json:"pending"`
	}
	initial, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var before ledger
	if err := json.Unmarshal(initial, &before); err != nil {
		t.Fatal(err)
	}
	signer, err := d.LoadSigner()
	if err != nil {
		t.Fatal(err)
	}
	db, err := d.OpenDatabase(false)
	if err != nil {
		t.Fatal(err)
	}
	sql, _ := db.DB()
	defer sql.Close()
	store, err := provisioning.OpenFencedStore(db, signer, nil, d.FenceOptions())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	p := v2.ConfigProposal{SchemaVersion: 1, NodeUUID: "11111111-1111-4111-8111-111111111111", Revision: 1, IssuedAt: now.Unix(), ExpiresAt: now.Add(time.Hour).Unix(), Monitoring: v2.MonitoringConfig{ReportIntervalSeconds: 3, BasicInfoMinutes: 5}}
	if _, err := store.Publish(context.Background(), p.NodeUUID, "test-owner", "tool-forward-recovery", p); err != nil {
		t.Fatal(err)
	}
	store.CloseFence()
	final, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var after ledger
	if err := json.Unmarshal(final, &after); err != nil {
		t.Fatal(err)
	}
	// Recreate the actual crash boundary: durable SQL is new while the external
	// file still holds the old committed point and the known new pending point.
	before.Pending = &after.Committed
	pending, err := json.Marshal(before)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pending, 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, errout := invoke(t, "check", "--manifest", file); code != 3 || !strings.Contains(out, "forward_recovery_available") {
		t.Fatal(code, out, errout)
	}
	untouched, _ := os.ReadFile(path)
	if !bytes.Equal(untouched, pending) {
		t.Fatal("diagnostic finalized pending")
	}
	if code, out, errout := invoke(t, "recover", "--manifest", file, "--confirm-instance", d.InstanceID); code != 0 || !strings.Contains(out, `"state":"ready"`) {
		t.Fatal(code, out, errout)
	}
}

func TestOfflineRecoverCannotClearPendingOnOldDatabase(t *testing.T) {
	file, d := cliFixture(t)
	if code, _, _ := invoke(t, "init", "--manifest", file, "--confirm-instance", d.InstanceID); code != 0 {
		t.Fatal(code)
	}
	path := filepath.Join(d.FenceDirectory, "fence.json")
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	// Add a validly encoded but uncommitted forward intent; the tool must refuse
	// to interpret the old SQL state as permission to erase it.
	pending := bytes.Replace(raw, []byte(`"pending":null`), []byte(`"pending":{"sequence":1,"digest":"`+strings.Repeat("a", 64)+`"}`), 1)
	if err := os.WriteFile(path, pending, 0600); err != nil {
		t.Fatal(err)
	}
	if code, out, _ := invoke(t, "check", "--manifest", file); code != 3 || !strings.Contains(out, "blocked_pending_old_database") {
		t.Fatal(code, out)
	}
	if code, _, _ := invoke(t, "recover", "--manifest", file, "--confirm-instance", d.InstanceID); code == 0 {
		t.Fatal("ambiguous old database recovered")
	}
	after, _ := os.ReadFile(path)
	if !bytes.Equal(after, pending) {
		t.Fatal("recovery erased ambiguous intent")
	}
}
