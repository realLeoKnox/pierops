package nethelper

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	StateIdle           = "idle"
	StatePendingConfirm = "pending_confirm"
	StateCommitted      = "committed"
	StateRolledBack     = "rolled_back"
	StateQuarantined    = "quarantined"
)

// PendingTx persists an unconfirmed apply transaction so a helper restart,
// Hub disconnect, or confirmation timeout deterministically triggers rollback.
type PendingTx struct {
	OperationID  string         `json:"operation_id"`
	Spec         InterfaceSpec  `json:"spec"`
	Previous     *InterfaceSpec `json:"previous,omitempty"`
	AppliedAt    time.Time      `json:"applied_at"`
	DeadlineUnix int64          `json:"deadline_unix"`
}

// InterfaceState is persisted at `<state_dir>/state/<iface>.json` (mode 0600).
// Managed records whether PierOps has explicitly created/adopted the kernel
// resources for this interface; unowned pre-existing resources are never
// overwritten or removed.
type InterfaceState struct {
	Interface string         `json:"interface"`
	Managed   bool           `json:"managed,omitempty"`
	Status    string         `json:"status"`
	Committed *InterfaceSpec `json:"committed,omitempty"`
	Pending   *PendingTx     `json:"pending,omitempty"`
	LastError string         `json:"last_error,omitempty"`
	UpdatedAt time.Time      `json:"updated_at"`
}

// Manager coordinates allowlist validation, local keygen, transactional
// apply/commit/rollback, and crash/timeout recovery.
type Manager struct {
	policy  Policy
	backend Backend
	now     func() time.Time
	mu      sync.Mutex
}

func NewManager(policy Policy, backend Backend) (*Manager, error) {
	if err := policy.Normalize(); err != nil {
		return nil, err
	}
	if backend == nil {
		backend = NewPlatformBackend()
	}
	if err := os.MkdirAll(filepath.Join(policy.StateDir, "state"), 0o700); err != nil {
		return nil, fmt.Errorf("failed to initialize state directory: %w", err)
	}
	if err := os.Chmod(policy.StateDir, 0o700); err != nil {
		return nil, fmt.Errorf("failed to enforce 0700 permissions on state directory: %w", err)
	}
	return &Manager{
		policy:  policy,
		backend: backend,
		now:     func() time.Time { return time.Now().UTC() },
	}, nil
}

func (m *Manager) Keygen(iface string) (KeyInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.policy.ValidateInterfaceName(iface); err != nil {
		return KeyInfo{}, err
	}
	return EnsureKeypair(m.policy.StateDir, iface)
}

func (m *Manager) RotateKey(iface string) (RotateKeyResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.policy.ValidateInterfaceName(iface); err != nil {
		return RotateKeyResult{}, err
	}
	st, err := m.loadStateLocked(iface)
	if err != nil {
		return RotateKeyResult{}, err
	}
	if st.Status == StateQuarantined {
		return RotateKeyResult{}, errors.New("interface is quarantined; manual recovery required before key rotation")
	}
	return RotateKeypair(m.policy.StateDir, iface)
}

func (m *Manager) Stage(ctx context.Context, spec InterfaceSpec) (map[string]any, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.policy.ValidateSpec(spec); err != nil {
		return nil, err
	}
	st, err := m.loadStateLocked(spec.Interface)
	if err != nil {
		return nil, err
	}
	if st.Status == StateQuarantined {
		return nil, errors.New("interface is quarantined after a failed rollback; manual recovery required")
	}
	if st.Pending != nil {
		return nil, errors.New("another transaction is pending confirmation on this interface")
	}
	if st.Committed != nil && spec.Revision <= st.Committed.Revision {
		return nil, fmt.Errorf("stale revision %d (committed=%d)", spec.Revision, st.Committed.Revision)
	}
	if !st.Managed && st.Committed == nil {
		if err := m.backend.CheckPreexistingResources(ctx, spec); err != nil {
			return nil, err
		}
	}
	return map[string]any{
		"interface":     spec.Interface,
		"validated":     true,
		"key_present":   hasLocalKeypair(m.policy.StateDir, spec.Interface),
		"revision":      spec.Revision,
		"operation_id":  spec.OperationID,
		"current_state": st.Status,
	}, nil
}

// Apply writes the pending transaction journal before touching kernel state,
// installs minimal fail-closed nftables isolation FIRST, then configures the
// dedicated WireGuard interface and route table. Failures trigger immediate
// local rollback; unconfirmed applies roll back automatically at deadline.
func (m *Manager) Apply(ctx context.Context, spec InterfaceSpec) (InterfaceState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if err := m.policy.ValidateSpec(spec); err != nil {
		return InterfaceState{}, err
	}
	st, err := m.loadStateLocked(spec.Interface)
	if err != nil {
		return InterfaceState{}, err
	}
	if st.Status == StateQuarantined {
		return st, errors.New("interface is quarantined after a failed rollback; manual recovery required")
	}
	if st.Pending != nil {
		return st, errors.New("another transaction is pending confirmation on this interface")
	}
	if st.Committed != nil && spec.Revision <= st.Committed.Revision {
		return st, fmt.Errorf("stale revision %d (committed=%d)", spec.Revision, st.Committed.Revision)
	}
	if !st.Managed && st.Committed == nil {
		if err := m.backend.CheckPreexistingResources(ctx, spec); err != nil {
			return st, err
		}
	}

	if _, err := EnsureKeypair(m.policy.StateDir, spec.Interface); err != nil {
		return st, err
	}
	keyPath, err := keyFilePath(m.policy.StateDir, spec.Interface)
	if err != nil {
		return st, err
	}

	timeoutSec := spec.ConfirmTimeoutSec
	if timeoutSec == 0 {
		timeoutSec = m.policy.ConfirmTimeoutSec
	}
	now := m.now()
	var prevCopy *InterfaceSpec
	if st.Committed != nil {
		c := *st.Committed
		prevCopy = &c
	}
	st.Managed = true
	st.Status = StatePendingConfirm
	st.Pending = &PendingTx{
		OperationID:  spec.OperationID,
		Spec:         spec,
		Previous:     prevCopy,
		AppliedAt:    now,
		DeadlineUnix: now.Add(time.Duration(timeoutSec) * time.Second).Unix(),
	}
	st.LastError = ""
	st.UpdatedAt = now
	if err := m.saveStateLocked(st); err != nil {
		return st, fmt.Errorf("failed to persist recovery journal before apply: %w", err)
	}

	// Step 1: Minimal firewall isolation FIRST.
	if err := m.backend.ApplyFirewall(ctx, spec); err != nil {
		rolled, rbErr := m.rollbackLocked(ctx, st, "apply_firewall_failed")
		if rbErr != nil {
			return rolled, fmt.Errorf("apply firewall failed (%v) and rollback failed (%v); interface quarantined", err, rbErr)
		}
		return rolled, fmt.Errorf("apply firewall failed (rolled back): %w", err)
	}
	// Step 2: Dedicated interface + route table.
	if err := m.backend.ApplyInterface(ctx, spec, keyPath); err != nil {
		rolled, rbErr := m.rollbackLocked(ctx, st, "apply_interface_failed")
		if rbErr != nil {
			return rolled, fmt.Errorf("apply interface failed (%v) and rollback failed (%v); interface quarantined", err, rbErr)
		}
		return rolled, fmt.Errorf("apply interface failed (rolled back): %w", err)
	}

	return st, nil
}

// Commit promotes a matching, unexpired pending_confirm transaction to committed.
func (m *Manager) Commit(iface, operationID string) (InterfaceState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.policy.ValidateInterfaceName(iface); err != nil {
		return InterfaceState{}, err
	}
	st, err := m.loadStateLocked(iface)
	if err != nil {
		return InterfaceState{}, err
	}
	if st.Status != StatePendingConfirm || st.Pending == nil {
		return st, errors.New("no pending transaction to commit")
	}
	if st.Pending.OperationID != strings.TrimSpace(operationID) {
		return st, errors.New("operation_id does not match pending transaction")
	}
	now := m.now()
	if now.Unix() > st.Pending.DeadlineUnix {
		return st, errors.New("pending transaction already expired; rollback required")
	}
	committed := st.Pending.Spec
	st.Committed = &committed
	st.Pending = nil
	st.Status = StateCommitted
	st.LastError = ""
	st.UpdatedAt = now
	if err := m.saveStateLocked(st); err != nil {
		return st, err
	}
	return st, nil
}

// Rollback reverts a pending transaction (or tears down an unconfirmed apply)
// back to the previous committed snapshot. It refuses to touch kernel state
// when PierOps has never claimed ownership of the target interface.
func (m *Manager) Rollback(ctx context.Context, iface, reason string) (InterfaceState, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.policy.ValidateInterfaceName(iface); err != nil {
		return InterfaceState{}, err
	}
	st, err := m.loadStateLocked(iface)
	if err != nil {
		return InterfaceState{}, err
	}
	if st.Status == StateQuarantined {
		return st, errors.New("interface is already quarantined; manual recovery required")
	}
	if !st.Managed && st.Pending == nil && st.Committed == nil {
		return st, errors.New("interface is not managed by PierOps; refusing rollback on unowned resources")
	}
	return m.rollbackLocked(ctx, st, reason)
}

// RecoverExpired scans all persisted interface states and automatically rolls
// back any pending_confirm transaction whose deadline has passed (or all
// pending transactions when forceOnStartup is true and expired).
func (m *Manager) RecoverExpired(ctx context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stateDir := filepath.Join(m.policy.StateDir, "state")
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	nowUnix := m.now().Unix()
	rolledCount := 0
	var firstErr error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		iface := strings.TrimSuffix(entry.Name(), ".json")
		if m.policy.ValidateInterfaceName(iface) != nil {
			continue
		}
		st, loadErr := m.loadStateLocked(iface)
		if loadErr != nil || st.Status != StatePendingConfirm || st.Pending == nil {
			continue
		}
		if nowUnix >= st.Pending.DeadlineUnix {
			if _, rbErr := m.rollbackLocked(ctx, st, "confirm_timeout_or_restart_recovery"); rbErr != nil && firstErr == nil {
				firstErr = rbErr
			} else {
				rolledCount++
			}
		}
	}
	return rolledCount, firstErr
}

// RestoreCommitted re-applies every persisted committed interface after a host
// or helper restart so committed Fabric data-plane state converges cleanly.
func (m *Manager) RestoreCommitted(ctx context.Context) (int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	stateDir := filepath.Join(m.policy.StateDir, "state")
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, err
	}
	restored := 0
	var firstErr error
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		iface := strings.TrimSuffix(entry.Name(), ".json")
		if m.policy.ValidateInterfaceName(iface) != nil {
			continue
		}
		st, loadErr := m.loadStateLocked(iface)
		if loadErr != nil || st.Status != StateCommitted || st.Committed == nil {
			continue
		}
		keyPath, kErr := keyFilePath(m.policy.StateDir, iface)
		if kErr != nil {
			if firstErr == nil {
				firstErr = kErr
			}
			continue
		}
		if err := m.backend.ApplyFirewall(ctx, *st.Committed); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if err := m.backend.ApplyInterface(ctx, *st.Committed, keyPath); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		restored++
	}
	return restored, firstErr
}

func (m *Manager) rollbackLocked(ctx context.Context, st InterfaceState, reason string) (InterfaceState, error) {
	now := m.now()
	var prev *InterfaceSpec
	var pendingTable int
	if st.Pending != nil {
		prev = st.Pending.Previous
		pendingTable = st.Pending.Spec.RouteTable
	} else {
		prev = st.Committed
	}

	var rbErr error
	if prev != nil {
		keyPath, err := keyFilePath(m.policy.StateDir, st.Interface)
		if err != nil {
			rbErr = err
		} else if err := m.backend.ApplyFirewall(ctx, *prev); err != nil {
			rbErr = err
		} else if err := m.backend.ApplyInterface(ctx, *prev, keyPath); err != nil {
			rbErr = err
		}
	} else if st.Managed {
		if err := m.backend.RemoveInterface(ctx, st.Interface, pendingTable); err != nil {
			rbErr = err
		} else if err := m.backend.RemoveFirewall(ctx, st.Interface); err != nil {
			rbErr = err
		}
	}

	if rbErr != nil {
		st.Status = StateQuarantined
		st.LastError = fmt.Sprintf("rollback failed (%s): %v", reason, rbErr)
		st.UpdatedAt = now
		_ = m.saveStateLocked(st)
		return st, rbErr
	}

	st.Pending = nil
	if prev != nil {
		c := *prev
		st.Committed = &c
		st.Managed = true
	} else {
		st.Committed = nil
		st.Managed = false
	}
	st.Status = StateRolledBack
	st.LastError = reason
	st.UpdatedAt = now
	if err := m.saveStateLocked(st); err != nil {
		return st, err
	}
	return st, nil
}

func (m *Manager) stateFilePath(iface string) string {
	return filepath.Join(m.policy.StateDir, "state", iface+".json")
}

func (m *Manager) loadStateLocked(iface string) (InterfaceState, error) {
	path := m.stateFilePath(iface)
	raw, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return InterfaceState{Interface: iface, Status: StateIdle}, nil
		}
		return InterfaceState{}, err
	}
	var st InterfaceState
	if err := json.Unmarshal(raw, &st); err != nil {
		return InterfaceState{}, fmt.Errorf("corrupted state journal for %s: %w", iface, err)
	}
	if st.Interface == "" {
		st.Interface = iface
	}
	if st.Committed != nil || st.Pending != nil {
		st.Managed = true
	}
	return st, nil
}

func (m *Manager) saveStateLocked(st InterfaceState) error {
	path := m.stateFilePath(st.Interface)
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic0600(path, raw)
}
