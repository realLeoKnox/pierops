package enrollment

import (
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"
)

// CertificateResult is the public certificate-only enrollment/renewal result.
// The private key remains solely in the locally locked identity store.
type CertificateResult = enrollResponse
type RenewalRequest struct {
	RequestID string `json:"request_id"`
	CSRPEM    string `json:"csr_pem"`
}
type rotationState struct {
	Version             int               `json:"version"`
	Base                PersistedIdentity `json:"base"`
	CandidateGeneration string            `json:"candidate_generation,omitempty"`
	PreviousGeneration  string            `json:"previous_generation"`
	Pending             pendingState      `json:"pending"`
	PrivateKeyPEM       string            `json:"private_key_pem"`
}
type Rotation struct {
	store *identityStore
	state rotationState
	key   ed25519.PrivateKey
}

// OpenRotation serializes recovery and activation with enrollment and other
// processes. A persisted request is never replaced on a network failure.
func OpenRotation(dir, endpoint string, create bool, now time.Time) (*Rotation, error) {
	endpoint, err := NormalizeEndpoint(endpoint)
	if err != nil {
		return nil, err
	}
	s, err := openIdentityStore(dir)
	if err != nil {
		return nil, err
	}
	fail := func(err error) (*Rotation, error) { s.close(); return nil, err }
	raw, err := s.read("pending_rotation.json")
	if errors.Is(err, os.ErrNotExist) && !create {
		s.close()
		return nil, nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}
	pointer, err2 := s.read("active_generation")
	if err2 != nil {
		return fail(err2)
	}
	generation := strings.TrimSuffix(string(pointer), "\n")
	active, pair, roots, err2 := s.loadGeneration(generation)
	if err2 != nil {
		return fail(err2)
	}
	r := &Rotation{store: s}
	if err == nil {
		if json.Unmarshal(raw, &r.state) != nil || r.state.Version != 1 || r.state.Pending.Endpoint != endpoint || r.state.Pending.GrantID != "renewal:"+r.state.Pending.RequestID || r.state.Pending.NodeUUID != r.state.Base.NodeUUID || r.state.Pending.TrustDomain != r.state.Base.TrustDomain || r.state.Pending.ClientCARootsPEM != string(roots) || r.state.Base.NodeUUID != active.NodeUUID || r.state.Base.TrustDomain != active.TrustDomain || r.state.Base.HubPublicKey != active.HubPublicKey || r.state.Base.HubKeyID != active.HubKeyID {
			return fail(errors.New("invalid pending certificate rotation"))
		}
		block, rest := pem.Decode([]byte(r.state.PrivateKeyPEM))
		if block == nil || block.Type != "PRIVATE KEY" || strings.TrimSpace(string(rest)) != "" {
			return fail(errors.New("invalid rotation private key"))
		}
		parsed, e := x509.ParsePKCS8PrivateKey(block.Bytes)
		if e != nil {
			return fail(e)
		}
		var ok bool
		r.key, ok = parsed.(ed25519.PrivateKey)
		if !ok {
			return fail(errors.New("rotation key is not Ed25519"))
		}
		if validatePendingCSR(&r.state.Pending, r.key.Public().(ed25519.PublicKey)) != nil {
			return fail(errors.New("rotation CSR binding mismatch"))
		}
		if active.SerialNumber != r.state.Base.SerialNumber {
			if r.state.Pending.Response == nil || active.SerialNumber != r.state.Pending.Response.SerialNumber {
				return fail(errors.New("active identity changed during rotation"))
			}
			if _, _, _, e := r.Candidate(now); e != nil {
				return fail(e)
			}
		} else if generation != r.state.PreviousGeneration {
			return fail(errors.New("rotation base generation changed"))
		}
		return r, nil
	}
	if _, e := s.read("retired_generation.json"); e == nil {
		return fail(errors.New("previous private key cleanup must finish before next rotation"))
	} else if !errors.Is(e, os.ErrNotExist) {
		return fail(e)
	}
	if err = ValidateIdentity(active, pair, roots, now); err != nil {
		return fail(err)
	}
	_, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		return fail(err)
	}
	csr, err := createNodeCSRPEM(key, active.NodeUUID, active.TrustDomain)
	if err != nil {
		return fail(err)
	}
	requestID, err := randomHex(24)
	if err != nil {
		return fail(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return fail(err)
	}
	r.key = key
	r.state = rotationState{Version: 1, Base: *active, PreviousGeneration: generation, PrivateKeyPEM: string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})), Pending: pendingState{Version: 1, Phase: "prepared", Endpoint: endpoint, RequestID: requestID, GrantID: "renewal:" + requestID, NodeUUID: active.NodeUUID, TrustDomain: active.TrustDomain, CSRPEM: string(csr), ClientCARootsPEM: string(roots)}}
	if err = r.save(); err != nil {
		return fail(err)
	}
	return r, nil
}
func (r *Rotation) Close() { r.store.close() }
func (r *Rotation) Request() RenewalRequest {
	return RenewalRequest{r.state.Pending.RequestID, r.state.Pending.CSRPEM}
}
func (r *Rotation) HasResponse() bool  { return r.state.Pending.Response != nil }
func (r *Rotation) BaseSerial() string { return r.state.Base.SerialNumber }
func (r *Rotation) save() error {
	raw, err := json.Marshal(&r.state)
	if err != nil {
		return err
	}
	return r.store.write("pending_rotation.json", raw)
}
func (r *Rotation) StoreResponse(result *CertificateResult, now time.Time) error {
	if result == nil {
		return errors.New("missing renewal result")
	}
	previous := r.state.Pending.Response
	r.state.Pending.Response = result
	if _, _, _, err := r.Candidate(now); err != nil {
		r.state.Pending.Response = previous
		return err
	}
	r.state.Pending.Phase = "response_received"
	return r.save()
}
func (r *Rotation) Candidate(now time.Time) (*PersistedIdentity, tls.Certificate, []byte, error) {
	var empty tls.Certificate
	p := &r.state.Pending
	res := p.Response
	if err := verifyIssuedCertificate(res, p, r.key.Public().(ed25519.PublicKey), now); err != nil {
		return nil, empty, nil, err
	}
	if res.SerialNumber == r.state.Base.SerialNumber || res.HubPublicKey != r.state.Base.HubPublicKey || res.HubKeyID != r.state.Base.HubKeyID {
		return nil, empty, nil, errors.New("renewal changed pinned ticket key or reused serial")
	}
	der, err := x509.MarshalPKCS8PrivateKey(r.key)
	if err != nil {
		return nil, empty, nil, err
	}
	pair, err := tls.X509KeyPair([]byte(res.ChainPEM), pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}))
	if err != nil {
		return nil, empty, nil, err
	}
	pair.Leaf, err = x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return nil, empty, nil, err
	}
	meta := r.state.Base
	meta.SerialNumber = res.SerialNumber
	meta.NotBefore = res.NotBefore
	meta.NotAfter = res.NotAfter
	meta.IssuingCAID = res.IssuingCAID
	return &meta, pair, []byte(p.ClientCARootsPEM), nil
}

// Stage durably writes and verifies the complete candidate generation before
// any connection authenticates with it. The active pointer remains unchanged.
func (r *Rotation) Stage(now time.Time) error {
	meta, pair, roots, err := r.Candidate(now)
	if err != nil {
		return err
	}
	if r.state.CandidateGeneration != "" {
		stored, storedPair, storedRoots, e := r.store.loadGeneration(r.state.CandidateGeneration)
		if e != nil {
			return e
		}
		if stored.SerialNumber != meta.SerialNumber || !storedPair.PrivateKey.(ed25519.PrivateKey).Equal(pair.PrivateKey) || string(storedRoots) != string(roots) {
			return errors.New("candidate generation binding mismatch")
		}
		return ValidateIdentity(stored, storedPair, storedRoots, now)
	}
	id, err := r.store.stage(r.state.Pending.Response, &r.state.Pending, r.key, meta)
	if err != nil {
		return err
	}
	r.state.CandidateGeneration = id
	return r.save()
}

// Activate follows a successful new-certificate confirmation. Until this single
// pointer commit, all normal traffic continues using the original identity.
func (r *Rotation) Activate(now time.Time) error {
	meta, _, _, err := r.Candidate(now)
	if err != nil {
		return err
	}
	pointer, err := r.store.read("active_generation")
	if err != nil {
		return err
	}
	current, currentPair, _, err := r.store.loadGeneration(strings.TrimSuffix(string(pointer), "\n"))
	if err != nil {
		return err
	}
	if current.SerialNumber != meta.SerialNumber {
		if current.SerialNumber != r.state.Base.SerialNumber || strings.TrimSuffix(string(pointer), "\n") != r.state.PreviousGeneration {
			return errors.New("rotation activation conflict")
		}
		// The cleanup schedule is durable before pointer activation, and only ever
		// targets the exact prior generation. Keep it through the bounded overlap.
		cleanup, err := json.Marshal(retiredGeneration{Generation: r.state.PreviousGeneration, PublicKeyFingerprint: rotationKeyFingerprint(currentPair.PrivateKey.(ed25519.PrivateKey)), After: now.Add(6 * time.Minute)})
		if err != nil {
			return err
		}
		if err = r.store.write("retired_generation.json", cleanup); err != nil {
			return err
		}
		if err = r.Stage(now); err != nil {
			return err
		}
		if err = r.store.commitGeneration(r.state.CandidateGeneration); err != nil {
			return err
		}
	}
	if err = r.store.root.Remove("pending_rotation.json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return r.store.syncDir(".")
}

type retiredGeneration struct {
	PublicKeyFingerprint string    `json:"public_key_fingerprint"`
	Generation           string    `json:"generation"`
	After                time.Time `json:"after"`
}

// CleanupRetiredKey deletes only the known prior generation's secret key after
// its maximum overlap. Public metadata is retained for local diagnostics.
func CleanupRetiredKey(dir string, now time.Time) error {
	s, err := openIdentityStore(dir)
	if err != nil {
		return err
	}
	defer s.close()
	raw, err := s.read("retired_generation.json")
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var rec retiredGeneration
	if json.Unmarshal(raw, &rec) != nil || !identityGenerationRE.MatchString(rec.Generation) || rec.After.IsZero() || len(rec.PublicKeyFingerprint) != 64 {
		return errors.New("invalid retired generation record")
	}
	if now.Before(rec.After) {
		return nil
	}
	pointer, err := s.read("active_generation")
	if err != nil {
		return err
	}
	if strings.TrimSuffix(string(pointer), "\n") == rec.Generation {
		return errors.New("cannot delete active private key")
	}
	entries, err := fs.ReadDir(s.root.FS(), "generations")
	if err != nil {
		return err
	}
	active := strings.TrimSuffix(string(pointer), "\n")
	paths := []string{"node.key"} // interrupted first enrollment cleanup
	for _, entry := range entries {
		if identityGenerationRE.MatchString(entry.Name()) && entry.Name() != active {
			paths = append(paths, "generations/"+entry.Name()+"/node.key")
		}
	}
	for _, keyPath := range paths {
		raw, e := s.read(keyPath)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return e
		}
		block, rest := pem.Decode(raw)
		if block == nil || block.Type != "PRIVATE KEY" || strings.TrimSpace(string(rest)) != "" {
			return errors.New("invalid retired private key")
		}
		parsed, e := x509.ParsePKCS8PrivateKey(block.Bytes)
		if e != nil {
			return e
		}
		key, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return errors.New("invalid retired key algorithm")
		}
		if rotationKeyFingerprint(key) != rec.PublicKeyFingerprint {
			continue
		}
		if e = s.root.Remove(keyPath); e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		if e = s.syncDir(path.Dir(keyPath)); e != nil {
			return e
		}
	}
	if err = s.root.Remove("retired_generation.json"); err != nil {
		return err
	}
	return s.syncDir(".")
}

func rotationKeyFingerprint(key ed25519.PrivateKey) string {
	der, err := x509.MarshalPKIXPublicKey(key.Public())
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(der)
	return hex.EncodeToString(sum[:])
}
