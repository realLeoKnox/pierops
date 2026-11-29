package v2

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"regexp"
	"sort"
	"time"
)

// Experimental contracts for P10.5 planning only. No route accepts these
// objects and shape validation does not authenticate a configuration.
const ConfigSchemaVersion = 1
const MaxConfigProposalBytes = 64 * 1024

var ErrConfigRevision = errors.New("configuration revision conflict")

var configNodePattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type MonitoringConfig struct {
	ReportIntervalSeconds int `json:"report_interval_seconds"`
	BasicInfoMinutes      int `json:"basic_info_minutes"`
}

// ConfigProposal deliberately excludes credentials, local security paths,
// execution users, trust roots, endpoints and WireGuard mutations.
type ConfigProposal struct {
	SchemaVersion         int              `json:"schema_version"`
	NodeUUID              string           `json:"node_uuid"`
	BaseRevision          uint64           `json:"base_revision"`
	Revision              uint64           `json:"revision"`
	IssuedAt              int64            `json:"issued_at"`
	ExpiresAt             int64            `json:"expires_at"`
	Monitoring            MonitoringConfig `json:"monitoring"`
	RequestedCapabilities []string         `json:"requested_capabilities"`
}

// DecodeConfigProposal is a bounded draft decoder, not a signature verifier.
func DecodeConfigProposal(r io.Reader) (ConfigProposal, error) {
	var p ConfigProposal
	b, err := io.ReadAll(io.LimitReader(r, MaxConfigProposalBytes+1))
	if err != nil || len(b) > MaxConfigProposalBytes {
		return p, errors.New("cannot read bounded configuration proposal")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return ConfigProposal{}, errors.New("invalid configuration proposal JSON")
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return ConfigProposal{}, errors.New("unexpected trailing configuration data")
	}
	return p, nil
}

// ValidateFor checks proposal structure and the supplied preview context only.
// The caller must never interpret success as signature verification or a CAS
// commit; persistent anti-replay state is a separate future implementation.
func (p ConfigProposal) ValidateFor(nodeUUID string, revision uint64, now time.Time) error {
	if p.SchemaVersion != ConfigSchemaVersion || !configNodePattern.MatchString(p.NodeUUID) || p.NodeUUID != nodeUUID {
		return errors.New("configuration schema or target mismatch")
	}
	if p.BaseRevision != revision || p.BaseRevision == math.MaxUint64 || p.Revision != p.BaseRevision+1 {
		return ErrConfigRevision
	}
	if now.IsZero() || p.IssuedAt <= 0 || p.IssuedAt > now.Unix() || p.ExpiresAt <= now.Unix() || p.ExpiresAt <= p.IssuedAt {
		return errors.New("configuration proposal is outside its validity window")
	}
	if p.Monitoring.ReportIntervalSeconds < 1 || p.Monitoring.ReportIntervalSeconds > 3600 ||
		p.Monitoring.BasicInfoMinutes < 1 || p.Monitoring.BasicInfoMinutes > 1440 {
		return errors.New("monitoring interval outside preview bounds")
	}
	_, err := configCapabilitySet(p.RequestedCapabilities)
	return err
}

func configCapabilitySet(values []string) (map[string]bool, error) {
	set := make(map[string]bool, len(values))
	for _, value := range values {
		switch value {
		case "command.exec", "terminal.open", "file.read", "file.write", "docker.read", "docker.write", "network.read", "network.interface.write", "network.key.rotate":
		default:
			return nil, errors.New("unknown configuration capability")
		}
		if set[value] {
			return nil, errors.New("duplicate configuration capability")
		}
		set[value] = true
	}
	return set, nil
}

// PreviewConfigCapabilities calculates an upper bound, never an authorization.
// Runtime RBAC, operation tickets and helper checks remain independently required.
func PreviewConfigCapabilities(requested, local, supported []string) (effective, blocked []string, err error) {
	sets := make([]map[string]bool, 3)
	for i, values := range [][]string{requested, local, supported} {
		sets[i], err = configCapabilitySet(values)
		if err != nil {
			return nil, nil, err
		}
	}
	effective, blocked = []string{}, []string{}
	for capability := range sets[0] {
		if sets[1][capability] && sets[2][capability] {
			effective = append(effective, capability)
		} else {
			blocked = append(blocked, capability)
		}
	}
	sort.Strings(effective)
	sort.Strings(blocked)
	return effective, blocked, nil
}
