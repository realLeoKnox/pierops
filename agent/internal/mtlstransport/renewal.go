package mtlstransport

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"github.com/komari-monitor/komari-agent/internal/enrollment"
	"io"
	"net/http"
	"time"
)

func (c *Client) ResumeRotation(ctx context.Context) error {
	rotation, err := enrollment.OpenRotation(c.stateDir, c.endpoint, false, time.Now().UTC())
	if err != nil {
		return err
	}
	if rotation == nil {
		return nil
	}
	defer rotation.Close()
	if !rotation.HasResponse() {
		return nil
	}
	return c.confirmAndActivate(ctx, rotation)
}
func (c *Client) confirmAndActivate(ctx context.Context, rotation *enrollment.Rotation) error {
	if err := rotation.Stage(time.Now().UTC()); err != nil {
		return err
	}
	meta, pair, roots, err := rotation.Candidate(time.Now().UTC())
	if err != nil {
		return err
	}
	candidate := newClient(c.endpoint, c.stateDir, c.roots, meta, pair, roots, c.dial)
	defer candidate.Close()
	if err = candidate.Confirm(ctx); err != nil {
		return err
	}
	if err = rotation.Activate(time.Now().UTC()); err != nil {
		return err
	}
	c.mu.Lock()
	c.metadata = meta
	c.certificate = pair
	c.clientRoots = roots
	c.mu.Unlock()
	// Reconnect all old HTTP/WSS channels so no operational channel lingers on
	// the retiring serial. Callers keep using the same shared Client object.
	c.closeConnections()
	return nil
}
func (c *Client) Renew(ctx context.Context) error {
	c.rotationMu.Lock()
	defer c.rotationMu.Unlock()
	if err := enrollment.CleanupRetiredKey(c.stateDir, time.Now().UTC()); err != nil {
		return err
	}
	rotation, err := enrollment.OpenRotation(c.stateDir, c.endpoint, true, time.Now().UTC())
	if err != nil {
		return err
	}
	defer rotation.Close()
	if !rotation.HasResponse() {
		if rotation.BaseSerial() != c.Metadata().SerialNumber {
			return errors.New("renewal base does not match transport identity")
		}
		body, err := json.Marshal(rotation.Request())
		if err != nil {
			return err
		}
		request, err := http.NewRequestWithContext(ctx, "POST", c.URL("/api/agent/identity/renew"), bytes.NewReader(body))
		if err != nil {
			return err
		}
		request.Header.Set("Content-Type", "application/json")
		response, err := c.HTTPClient(30 * time.Second).Do(request)
		if err != nil {
			return err
		}
		raw, readErr := io.ReadAll(io.LimitReader(response.Body, 256*1024+1))
		response.Body.Close()
		if readErr != nil || len(raw) > 256*1024 || response.StatusCode != 200 {
			return errors.New("certificate renewal response unavailable or rejected")
		}
		var envelope struct {
			Status string                       `json:"status"`
			Data   enrollment.CertificateResult `json:"data"`
		}
		if json.Unmarshal(raw, &envelope) != nil || envelope.Status != "success" {
			return errors.New("invalid renewal response")
		}
		if err = rotation.StoreResponse(&envelope.Data, time.Now().UTC()); err != nil {
			return err
		}
	}
	return c.confirmAndActivate(ctx, rotation)
}

// RenewalTime selects a stable per-certificate point between 45% and 55% of
// its life. The serial is CSPRNG generated; process restarts do not move it.
func RenewalTime(meta enrollment.PersistedIdentity) time.Time {
	sum := sha256.Sum256([]byte(meta.NodeUUID + ":" + meta.SerialNumber))
	fraction := 4500 + binary.BigEndian.Uint64(sum[:8])%1001
	return meta.NotBefore.Add(meta.NotAfter.Sub(meta.NotBefore) * time.Duration(fraction) / 10000)
}
func retryDelay(attempt int) time.Duration {
	if attempt > 7 {
		attempt = 7
	}
	if attempt < 0 {
		attempt = 0
	}
	base := time.Second * 5 * time.Duration(1<<attempt)
	var random [8]byte
	if _, err := rand.Read(random[:]); err != nil {
		return base
	}
	return base/2 + time.Duration(binary.BigEndian.Uint64(random[:])%uint64(base/2+1))
}

// RunRenewal never downgrades credentials. A rejected/expired identity leaves
// transport fail-closed and retries with the exact persisted local request.
func (c *Client) RunRenewal(ctx context.Context, onFailure func(error)) {
	attempt := 0
	for {
		now := time.Now().UTC()
		meta := c.Metadata()
		wait := time.Until(RenewalTime(meta))
		if wait > time.Minute {
			wait = time.Minute
		}
		if wait < 0 {
			wait = 0
		}
		if attempt > 0 {
			wait = retryDelay(attempt - 1)
			remaining := time.Until(meta.NotAfter)
			if remaining > 0 && wait > remaining/4 {
				wait = remaining / 4
				if wait < time.Second {
					wait = time.Second
				}
			}
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		if err := enrollment.CleanupRetiredKey(c.stateDir, time.Now().UTC()); err != nil && onFailure != nil {
			onFailure(errors.New("retired identity cleanup failed"))
		}
		pending, err := enrollment.OpenRotation(c.stateDir, c.endpoint, false, time.Now().UTC())
		hasPending := pending != nil
		if pending != nil {
			pending.Close()
		}
		if err != nil {
			if onFailure != nil {
				onFailure(errors.New("pending rotation state rejected"))
			}
			attempt++
			continue
		}
		if !hasPending && now.Before(RenewalTime(meta)) {
			continue
		}
		bounded, cancel := context.WithTimeout(ctx, 45*time.Second)
		err = c.Renew(bounded)
		cancel()
		if err != nil {
			attempt++
			if onFailure != nil {
				onFailure(errors.New("certificate renewal failed; keeping current identity while valid"))
			}
		} else {
			attempt = 0
		}
	}
}
