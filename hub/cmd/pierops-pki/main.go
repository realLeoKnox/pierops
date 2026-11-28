// Command pierops-pki provides the offline Root CA management and online
// Issuing CA slot provisioning/signing/inspection workflow for PierOps P10.2.
//
// Subcommands:
//   - init-root:        Generate offline Ed25519 Root CA (`0600` root.key + root.crt, default 10y).
//   - init-issuing:     Create a new versioned Issuing CA slot (`0600` issuing.key + issuing.csr) without overwriting existing slots.
//   - sign-issuing:     Sign an Issuing CA CSR using the offline Root CA (`MaxPathLen=0`, default 1y).
//   - activate-issuing: Import signed Issuing CA cert into its slot, build overlap `client-ca-bundle.crt`, verify key/chain, and switch `active_slot`.
//   - inspect:          Inspect X.509 certificate metadata (Subject, Issuer, Serial, CA/MaxPathLen, KeyUsage, EKU, SPIFFE URIs, Validity).
//   - verify-chain:     Verify a client certificate PEM against a client CA bundle and expected trust domain.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/komari-monitor/komari/internal/pki"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "init-root":
		err = cmdInitRoot(os.Args[2:])
	case "init-issuing":
		err = cmdInitIssuing(os.Args[2:])
	case "sign-issuing":
		err = cmdSignIssuing(os.Args[2:])
	case "activate-issuing":
		err = cmdActivateIssuing(os.Args[2:])
	case "retire-issuing":
		err = cmdRetireIssuing(os.Args[2:])
	case "revoke-issuing":
		err = cmdRevokeIssuing(os.Args[2:])
	case "inspect":
		err = cmdInspect(os.Args[2:])
	case "verify-chain":
		err = cmdVerifyChain(os.Args[2:])
	default:
		printUsage()
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "pierops-pki error: %v\n", err)
		os.Exit(1)
	}
}

func printUsage() {
	fmt.Fprintln(os.Stderr, `Usage: pierops-pki <command> [flags]

Commands:
  init-root         Initialize an offline Ed25519 Root CA (airgapped environment only)
  init-issuing      Create a versioned Issuing CA slot (0600 key + CSR, non-overwriting)
  sign-issuing      Sign an Issuing CA CSR with the offline Root CA (MaxPathLen=0)
  activate-issuing  Import signed Issuing CA cert, build overlap bundle, and activate slot
  retire-issuing    Mark a non-active overlap Issuing CA slot retired and remove from bundle
  revoke-issuing    Permanently revoke a compromised Issuing CA slot and update ledger
  inspect           Inspect X.509 certificate constraints, serial, EKU, and SPIFFE URIs
  verify-chain      Verify an Agent leaf certificate/chain against an active PKI directory`)
}

func cmdInitRoot(args []string) error {
	fs := flag.NewFlagSet("init-root", flag.ContinueOnError)
	outDir := fs.String("out-dir", "", "Offline directory for root.key (0600) and root.crt (0644)")
	cn := fs.String("cn", "PierOps Offline Root CA", "Root CA Common Name")
	days := fs.Int("days", 3650, "Root CA validity in days (default 3650 = 10 years)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*outDir) == "" {
		return errors.New("--out-dir is required")
	}
	if *days < 1 || *days > 7300 {
		return errors.New("--days must be between 1 and 7300")
	}
	res, err := pki.GenerateRootCA(pki.RootCAOptions{
		CommonName: *cn,
		Validity:   time.Duration(*days) * 24 * time.Hour,
	})
	if err != nil {
		return err
	}
	keyPath := filepath.Join(*outDir, "root.key")
	certPath := filepath.Join(*outDir, "root.crt")
	if err := pki.WritePrivateKeyNew0600(keyPath, res.PrivateKeyPEM); err != nil {
		return err
	}
	if err := pki.WritePublicFileAtomic(certPath, res.CertificatePEM, false); err != nil {
		return err
	}
	return writeJSON(map[string]any{
		"status":        "ok",
		"role":          "offline_root_ca",
		"ca_id":         res.CAID,
		"serial_number": res.SerialNumber,
		"key_path":      keyPath,
		"cert_path":     certPath,
		"not_before":    res.Certificate.NotBefore.UTC().Format(time.RFC3339),
		"not_after":     res.Certificate.NotAfter.UTC().Format(time.RFC3339),
		"warning":       "Keep root.key strictly offline; never copy it to Hub containers or production servers.",
	})
}

func cmdInitIssuing(args []string) error {
	fs := flag.NewFlagSet("init-issuing", flag.ContinueOnError)
	pkiDir := fs.String("pki-dir", "", "Target Hub PKI directory (0700)")
	slot := fs.String("slot", "", "Immutable slot identifier (e.g. 2026-11-v1)")
	cn := fs.String("cn", "PierOps Issuing CA", "Issuing CA Common Name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*pkiDir) == "" || strings.TrimSpace(*slot) == "" {
		return errors.New("--pki-dir and --slot are required")
	}
	info, err := pki.InitIssuingSlot(*pkiDir, *slot, *cn)
	if err != nil {
		return err
	}
	return writeJSON(map[string]any{
		"status":   "ok",
		"slot":     info.Slot,
		"key_path": info.KeyPath,
		"csr_path": info.CSRPath,
	})
}

func cmdSignIssuing(args []string) error {
	fs := flag.NewFlagSet("sign-issuing", flag.ContinueOnError)
	rootCertPath := fs.String("root-cert", "", "Path to offline root.crt")
	rootKeyPath := fs.String("root-key", "", "Path to offline root.key (0600)")
	csrPath := fs.String("csr", "", "Path to Issuing CA issuing.csr")
	outCertPath := fs.String("out-cert", "", "Output path for signed issuing.crt")
	cn := fs.String("cn", "", "Optional override for Issuing CA Common Name")
	days := fs.Int("days", 365, "Issuing CA validity in days (default 365 = 1 year)")
	clamp := fs.Bool("clamp-to-parent", false, "Clamp NotAfter to Root CA NotAfter if requested days exceed remaining Root lifetime")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *rootCertPath == "" || *rootKeyPath == "" || *csrPath == "" || *outCertPath == "" {
		return errors.New("--root-cert, --root-key, --csr, and --out-cert are required")
	}
	if *days < 1 || *days > 3650 {
		return errors.New("--days must be between 1 and 3650")
	}
	keyInfo, err := os.Lstat(*rootKeyPath)
	if err != nil {
		return err
	}
	if keyInfo.Mode()&os.ModeSymlink != 0 || !keyInfo.Mode().IsRegular() {
		return errors.New("root-key must be a regular non-symlink file")
	}
	if keyInfo.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("root-key permissions %04o are too permissive (expected 0600)", keyInfo.Mode().Perm())
	}
	rootKeyRaw, err := os.ReadFile(*rootKeyPath)
	if err != nil {
		return err
	}
	rootKey, err := pki.ParseEd25519PrivateKeyPEM(rootKeyRaw)
	if err != nil {
		return err
	}
	rootCertRaw, err := os.ReadFile(*rootCertPath)
	if err != nil {
		return err
	}
	rootCert, err := pki.ParseSingleCertificatePEM(rootCertRaw)
	if err != nil {
		return err
	}
	csrRaw, err := os.ReadFile(*csrPath)
	if err != nil {
		return err
	}

	issued, err := pki.SignIssuingCA(rootCert, rootKey, csrRaw, pki.IssueCAOptions{
		CommonName:    *cn,
		Validity:      time.Duration(*days) * 24 * time.Hour,
		ClampToParent: *clamp,
	})
	if err != nil {
		return err
	}
	if err := pki.WritePublicFileAtomic(*outCertPath, issued.CertificatePEM, false); err != nil {
		return err
	}
	return writeJSON(map[string]any{
		"status":        "ok",
		"role":          "issuing_ca",
		"ca_id":         issued.CAID,
		"serial_number": issued.SerialNumber,
		"cert_path":     *outCertPath,
		"not_before":    issued.NotBefore.Format(time.RFC3339),
		"not_after":     issued.NotAfter.Format(time.RFC3339),
	})
}

func cmdActivateIssuing(args []string) error {
	fs := flag.NewFlagSet("activate-issuing", flag.ContinueOnError)
	pkiDir := fs.String("pki-dir", "", "Target Hub PKI directory")
	slot := fs.String("slot", "", "Slot identifier initialized by init-issuing")
	certPath := fs.String("cert", "", "Path to signed issuing.crt from offline Root CA")
	rootBundlePath := fs.String("root-cert", "", "Path to Root CA public certificate/bundle")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pkiDir == "" || *slot == "" || *certPath == "" || *rootBundlePath == "" {
		return errors.New("--pki-dir, --slot, --cert, and --root-cert are required")
	}
	signedPEM, err := os.ReadFile(*certPath)
	if err != nil {
		return err
	}
	rootPEM, err := os.ReadFile(*rootBundlePath)
	if err != nil {
		return err
	}
	info, err := pki.ActivateIssuingSlot(*pkiDir, *slot, signedPEM, rootPEM, time.Now().UTC())
	if err != nil {
		return err
	}
	cfg, err := pki.ResolvePKIDirConfig(*pkiDir, "")
	if err != nil {
		return err
	}
	return writeJSON(map[string]any{
		"generation":    cfg.Generation,
		"status":        "ok",
		"active_slot":   info.Slot,
		"ca_id":         info.CAID,
		"serial_number": info.SerialNumber,
		"cert_path":     info.CertPath,
		"bundle_path":   cfg.ClientCABundlePath,
		"not_before":    info.NotBefore.Format(time.RFC3339),
		"not_after":     info.NotAfter.Format(time.RFC3339),
	})
}

func cmdRetireIssuing(args []string) error {
	fs := flag.NewFlagSet("retire-issuing", flag.ContinueOnError)
	pkiDir := fs.String("pki-dir", "", "Target Hub PKI directory")
	slot := fs.String("slot", "", "Non-active overlap slot identifier to retire")
	reason := fs.String("reason", "normal_rotation_complete", "Retirement reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pkiDir == "" || *slot == "" {
		return errors.New("--pki-dir and --slot are required")
	}
	if err := pki.RetireIssuingSlot(*pkiDir, *slot, *reason, time.Now().UTC()); err != nil {
		return err
	}
	return writeJSON(map[string]any{
		"status": "retired",
		"slot":   *slot,
		"reason": *reason,
	})
}

func cmdRevokeIssuing(args []string) error {
	fs := flag.NewFlagSet("revoke-issuing", flag.ContinueOnError)
	pkiDir := fs.String("pki-dir", "", "Target Hub PKI directory")
	slot := fs.String("slot", "", "Compromised slot identifier to revoke")
	reason := fs.String("reason", "ca_compromised", "Revocation reason")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pkiDir == "" || *slot == "" {
		return errors.New("--pki-dir and --slot are required")
	}
	if err := pki.RevokeIssuingSlot(*pkiDir, *slot, *reason, time.Now().UTC()); err != nil {
		return err
	}
	return writeJSON(map[string]any{
		"status": "revoked",
		"slot":   *slot,
		"reason": *reason,
	})
}

func cmdInspect(args []string) error {
	fs := flag.NewFlagSet("inspect", flag.ContinueOnError)
	certPath := fs.String("cert", "", "Path to PEM certificate or bundle")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *certPath == "" {
		return errors.New("--cert is required")
	}
	raw, err := os.ReadFile(*certPath)
	if err != nil {
		return err
	}
	certs, err := pki.ParseCertificateBundlePEM(raw)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(certs))
	for _, c := range certs {
		uris := make([]string, 0, len(c.URIs))
		for _, u := range c.URIs {
			uris = append(uris, u.String())
		}
		items = append(items, map[string]any{
			"subject":             c.Subject.String(),
			"issuer":              c.Issuer.String(),
			"serial_number":       pki.CanonicalSerialHex(c.SerialNumber),
			"ca_id":               pki.AuthorityID(c),
			"is_ca":               c.IsCA,
			"max_path_len":        c.MaxPathLen,
			"max_path_len_zero":   c.MaxPathLenZero,
			"signature_algorithm": c.SignatureAlgorithm.String(),
			"uri_sans":            uris,
			"not_before":          c.NotBefore.UTC().Format(time.RFC3339),
			"not_after":           c.NotAfter.UTC().Format(time.RFC3339),
		})
	}
	return writeJSON(map[string]any{
		"count":        len(items),
		"certificates": items,
	})
}

func cmdVerifyChain(args []string) error {
	fs := flag.NewFlagSet("verify-chain", flag.ContinueOnError)
	pkiDir := fs.String("pki-dir", "", "Active Hub PKI directory")
	certPath := fs.String("cert", "", "Path to Agent leaf/chain PEM")
	trustDomain := fs.String("trust-domain", pki.DefaultTrustDomain, "Expected SPIFFE trust domain")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *pkiDir == "" || *certPath == "" {
		return errors.New("--pki-dir and --cert are required")
	}
	cfg, err := pki.ResolvePKIDirConfig(*pkiDir, *trustDomain)
	if err != nil {
		return err
	}
	auth, err := pki.LoadIssuingAuthority(cfg, time.Now().UTC())
	if err != nil {
		return err
	}
	chainPEM, err := os.ReadFile(*certPath)
	if err != nil {
		return err
	}
	id, err := auth.VerifyClientCertificatePEM(chainPEM, time.Now().UTC())
	if err != nil {
		return err
	}
	return writeJSON(map[string]any{
		"status":                 "verified",
		"node_uuid":              id.NodeUUID,
		"trust_domain":           id.TrustDomain,
		"uri_san":                id.URISAN,
		"serial_number":          id.SerialNumber,
		"public_key_fingerprint": id.PublicKeyFingerprint,
		"issuing_ca_id":          id.IssuingCAID,
		"not_before":             id.NotBefore.Format(time.RFC3339),
		"not_after":              id.NotAfter.Format(time.RFC3339),
	})
}

func writeJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}
