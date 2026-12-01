package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"path/filepath"
	"time"

	"github.com/komari-monitor/komari-agent/internal/configkey"
	"github.com/komari-monitor/komari-agent/internal/mtlstransport"
)

type RuntimeManifest struct {
	Version         int    `json:"version"`
	KeyDirectory    string `json:"key_directory"`
	PublicKeyFile   string `json:"public_key_file"`
	ExpectedKeyID   string `json:"expected_key_id"`
	StateDirectory  string `json:"state_directory"`
	PollSeconds     int    `json:"poll_seconds"`
	ApplyMonitoring bool   `json:"apply_monitoring,omitempty"`
	FenceDirectory  string `json:"fence_directory,omitempty"`
}

func LoadRuntimeManifest(path string) (RuntimeManifest, error) {
	var m RuntimeManifest
	if !filepath.IsAbs(path) {
		return m, errors.New("invalid provisioning manifest")
	}
	dir, name := filepath.Split(path)
	raw, err := configkey.Document(dir, name)
	if err != nil {
		return m, err
	}
	if json.Unmarshal(raw, &m) != nil {
		return m, errors.New("invalid provisioning manifest")
	}
	canonical, _ := json.Marshal(m)
	var compact bytes.Buffer
	if json.Compact(&compact, raw) != nil || !bytes.Equal(compact.Bytes(), canonical) || m.Version != 1 || !filepath.IsAbs(m.KeyDirectory) || !filepath.IsAbs(m.StateDirectory) || m.PollSeconds < 2 || m.PollSeconds > 300 || m.ApplyMonitoring && m.FenceDirectory == "" || m.FenceDirectory != "" && !filepath.IsAbs(m.FenceDirectory) {
		return m, errors.New("invalid provisioning manifest")
	}
	return m, nil
}
func (m RuntimeManifest) Open(node string) (*Receiver, error) {
	v, err := LoadVerifier(m.KeyDirectory, m.PublicKeyFile, m.ExpectedKeyID)
	if err != nil {
		return nil, err
	}
	if m.FenceDirectory != "" {
		return OpenProtectedReceiver(m.StateDirectory, m.FenceDirectory, node, v, time.Now().UTC(), false)
	}
	return OpenReceiver(m.StateDirectory, node, v, time.Now().UTC())
}
func (m RuntimeManifest) OpenForAdministration(node string) (*Receiver, error) {
	if m.FenceDirectory == "" {
		return nil, errors.New("administration requires independent fence")
	}
	v, e := LoadVerifier(m.KeyDirectory, m.PublicKeyFile, m.ExpectedKeyID)
	if e != nil {
		return nil, e
	}
	return OpenProtectedReceiverForAdministration(m.StateDirectory, m.FenceDirectory, node, v, time.Now().UTC())
}
func (m RuntimeManifest) Initialize(node string) (*Receiver, error) {
	v, err := LoadVerifier(m.KeyDirectory, m.PublicKeyFile, m.ExpectedKeyID)
	if err != nil {
		return nil, err
	}
	if m.FenceDirectory != "" {
		return OpenProtectedReceiver(m.StateDirectory, m.FenceDirectory, node, v, time.Now().UTC(), true)
	}
	return InitializeReceiver(m.StateDirectory, node, v, time.Now().UTC())
}

// RunSync is a single serial task. No accepted config is deleted on ACK failure.
// All authentication uses the same live rotating mTLS client as monitoring.
func (r *Receiver) RunSync(ctx context.Context, client *mtlstransport.Client, period time.Duration, policy func() ([]string, []string), after func(), failure func(string)) {
	r.RunSyncReporting(ctx, client, period, policy, after, failure, nil)
}
func (r *Receiver) RunSyncReporting(ctx context.Context, client *mtlstransport.Client, period time.Duration, policy func() ([]string, []string), after func(), failure func(string), report func(context.Context) error) {
	delay := time.Duration(0)
	backoff := period
	var acknowledged uint64
	for {
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if ctx.Err() != nil {
			return
		}
		call, cancel := context.WithTimeout(ctx, 90*time.Second)
		stage := "identity_confirm"
		err := client.Confirm(call)
		confirmed := err == nil
		if err == nil {
			stage = "configuration_sync"
			local, supported := policy()
			_, err = r.PullSync(call, client, local, supported)
			if errors.Is(err, ErrHistoryRecoveryRequired) {
				stage = "configuration_recovery_required"
				_, err = r.PullRecovery(call, client, local, supported)
			}
		}
		if err == nil && after != nil {
			after()
		}
		// Report a previously durable candidate even when no newer version exists.
		status, statusErr := r.Status()
		if statusErr == nil && status.Revision > 0 && confirmed && status.Revision != acknowledged {
			_, ackErr := r.ReportCandidate(call, client)
			if ackErr != nil {
				stage = "candidate_report"
				err = ackErr
			} else {
				acknowledged = status.Revision
			}
		}
		if confirmed && report != nil {
			if reportErr := report(call); reportErr != nil && err == nil {
				err = reportErr
				stage = "activity_report"
			}
		}
		cancel()
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			if failure != nil {
				failure(stage)
			}
			delay = backoff
			backoff *= 2
			if backoff > 5*time.Minute {
				backoff = 5 * time.Minute
			}
		} else {
			delay = period
			backoff = period
		}
		delay = time.Duration(float64(delay) * (0.8 + rand.Float64()*0.4))
		if delay > 5*time.Minute {
			delay = 5 * time.Minute
		}
	}
}
