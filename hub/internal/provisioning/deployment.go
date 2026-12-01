package provisioning

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/komari-monitor/komari/internal/configkey"
	v2 "github.com/komari-monitor/komari/protocol/v2"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

var ErrDeployment = errors.New("configuration deployment inputs invalid or unavailable")

type PublicKeyFile struct {
	Directory string `json:"directory"`
	Name      string `json:"name"`
}

// Deployment is an explicit offline manifest, not a network-provided config.
// InventoryComplete is the operator's attestation, not proof of completeness.
type Deployment struct {
	Version           int             `json:"version"`
	DatabasePath      string          `json:"database_path"`
	KeyDirectory      string          `json:"key_directory"`
	SigningKeyFile    string          `json:"signing_key_file"`
	ExpectedKeyID     string          `json:"expected_key_id"`
	InstanceID        string          `json:"instance_id"`
	FenceDirectory    string          `json:"fence_directory"`
	TicketKey         PublicKeyFile   `json:"ticket_key"`
	CAKeys            []PublicKeyFile `json:"ca_keys"`
	ReleaseKeys       []PublicKeyFile `json:"release_keys"`
	TrustID           string          `json:"trust_id,omitempty"`
	InventoryComplete bool            `json:"inventory_complete"`
}

func LoadDeployment(path string) (Deployment, error) {
	var d Deployment
	if !filepath.IsAbs(path) {
		return d, ErrDeployment
	}
	dir, name := filepath.Split(path)
	raw, err := configkey.Document(dir, name)
	if err != nil {
		return d, ErrDeployment
	}
	defer clear(raw)
	decoder := json.NewDecoder(bytes.NewReader(raw))
	if err = manifestUnique(decoder, 0); err != nil {
		return d, ErrDeployment
	}
	if _, err = decoder.Token(); err != io.EOF {
		return d, ErrDeployment
	}
	decoder = json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&d) != nil {
		return Deployment{}, ErrDeployment
	}
	if err := d.validate(); err != nil {
		return Deployment{}, err
	}
	return d, nil
}
func (d Deployment) validate() error {
	if d.TrustID != "" && !v2.ValidConfigKeyID(d.TrustID) {
		return ErrDeployment
	}
	if d.Version != 1 || !d.InventoryComplete || !filepath.IsAbs(d.DatabasePath) || !filepath.IsAbs(d.KeyDirectory) || !filepath.IsAbs(d.FenceDirectory) || d.SigningKeyFile == "" || d.ExpectedKeyID == "" || !publicationID.MatchString(d.InstanceID) || len(d.InstanceID) < 8 || len(d.CAKeys) == 0 || len(d.CAKeys) > 32 || len(d.ReleaseKeys) > 32 {
		return ErrDeployment
	}
	for _, ref := range append(append([]PublicKeyFile{d.TicketKey}, d.CAKeys...), d.ReleaseKeys...) {
		if !filepath.IsAbs(ref.Directory) || ref.Name == "" {
			return ErrDeployment
		}
	}
	return nil
}

func manifestUnique(d *json.Decoder, depth int) error {
	if depth > 12 {
		return ErrDeployment
	}
	token, err := d.Token()
	if err != nil {
		return err
	}
	delim, ok := token.(json.Delim)
	if !ok {
		if depth == 0 {
			return ErrDeployment
		}
		return nil
	}
	switch delim {
	case '{':
		keys := map[string]bool{}
		for d.More() {
			value, e := d.Token()
			if e != nil {
				return e
			}
			key, ok := value.(string)
			if !ok || keys[key] || key != strings.ToLower(key) {
				return ErrDeployment
			}
			keys[key] = true
			if e = manifestUnique(d, depth+1); e != nil {
				return e
			}
		}
	case '[':
		if depth == 0 {
			return ErrDeployment
		}
		for d.More() {
			if err := manifestUnique(d, depth+1); err != nil {
				return err
			}
		}
	default:
		return ErrDeployment
	}
	_, err = d.Token()
	return err
}
func (d Deployment) LoadSigner() (*Signer, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	load := func(ref PublicKeyFile) (ed25519.PublicKey, error) { return configkey.Public(ref.Directory, ref.Name) }
	ticket, err := load(d.TicketKey)
	if err != nil {
		return nil, ErrDeployment
	}
	inventory := KeySeparation{Ticket: ticket}
	for _, ref := range d.CAKeys {
		key, e := load(ref)
		if e != nil {
			return nil, ErrDeployment
		}
		inventory.CertificateAuthorities = append(inventory.CertificateAuthorities, key)
	}
	for _, ref := range d.ReleaseKeys {
		key, e := load(ref)
		if e != nil {
			return nil, ErrDeployment
		}
		inventory.Releases = append(inventory.Releases, key)
	}
	signer, err := LoadSigner(d.KeyDirectory, d.SigningKeyFile, d.ExpectedKeyID, inventory)
	if err != nil {
		return nil, ErrDeployment
	}
	signer.rootID = d.TrustID
	return signer, nil
}
func (d Deployment) FenceOptions() FenceOptions {
	return FenceOptions{Directory: d.FenceDirectory, InstanceID: d.InstanceID}
}

// OpenDatabase requires an existing owner-only directory/file path. mode=ro
// is used by check. SQLite may maintain WAL bookkeeping sidecars; immutable=1
// is deliberately absent because it could ignore a current WAL snapshot.
func (d Deployment) OpenDatabase(readOnly bool) (*gorm.DB, error) {
	if err := d.validate(); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(d.DatabasePath) {
		return nil, ErrDeployment
	}
	// Validate every lexical component before resolving the two system aliases.
	for path := d.DatabasePath; ; path = filepath.Dir(path) {
		info, err := os.Lstat(path)
		if err != nil {
			return nil, ErrDeployment
		}
		if info.Mode()&os.ModeSymlink != 0 && path != "/tmp" && path != "/var" {
			return nil, ErrDeployment
		}
		if path == filepath.Dir(path) {
			break
		}
	}
	path, err := filepath.EvalSymlinks(d.DatabasePath)
	if err != nil {
		return nil, ErrDeployment
	}
	for item := path; ; item = filepath.Dir(item) {
		info, e := os.Lstat(item)
		if e != nil || checkOwner(info) != nil {
			return nil, ErrDeployment
		}
		if item == path {
			if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 {
				return nil, ErrDeployment
			}
		} else if !info.IsDir() || info.Mode().Perm()&0022 != 0 && info.Mode()&os.ModeSticky == 0 {
			return nil, ErrDeployment
		}
		if item == filepath.Dir(item) {
			break
		}
	}
	info, err := os.Stat(filepath.Dir(path))
	if err != nil || info.Mode().Perm()&0077 != 0 {
		return nil, ErrDeployment
	}
	mode := "rw"
	if readOnly {
		mode = "ro"
	}
	query := url.Values{"mode": {mode}, "_foreign_keys": {"on"}, "_busy_timeout": {"5000"}, "_synchronous": {"FULL"}}
	uri := url.URL{Scheme: "file", Path: path, RawQuery: query.Encode()}
	db, err := gorm.Open(sqlite.Open(uri.String()), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		return nil, ErrDeployment
	}
	sql, e := db.DB()
	if e != nil {
		return nil, ErrDeployment
	}
	sql.SetMaxOpenConns(1)
	sql.SetMaxIdleConns(1)
	return db, nil
}
