package agent

import (
	"context"
	"errors"
	"slices"
	"sync"
	"time"

	"github.com/komari-monitor/komari/database/dbcore"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/internal/access"
	"github.com/komari-monitor/komari/pkg/rpc"
	v2 "github.com/komari-monitor/komari/protocol/v2"
)

var ErrLocalPolicy = errors.New("Agent must report PierOps Ed25519 ticket support (policy v3) matching this Hub key and enable the requested local capability")

type PreparedOperation struct {
	node, method, action string
	params               any
	meta                 *rpc.ContextMeta
}

// CanControl deliberately refuses older Agents even when they accept v2 RPC.
// Agent reporting is an authenticated compatibility declaration, not a remote
// substitute for the independent policy checks performed on the node.
type MachineAuthorization interface {
	CanControl(string) bool
	WithControl(context.Context, string, func() error) error
}

var machineAuthorizationMu sync.RWMutex
var machineAuthorization MachineAuthorization

// ConfigureMachineAuthorization is wired once during bootstrap. The returned
// restoration function permits isolated RBAC/ticket unit fixtures to inject a
// transport identity without changing any policy or signature assertions.
func ConfigureMachineAuthorization(authorizer MachineAuthorization) func() {
	machineAuthorizationMu.Lock()
	old := machineAuthorization
	machineAuthorization = authorizer
	machineAuthorizationMu.Unlock()
	return func() { machineAuthorizationMu.Lock(); machineAuthorization = old; machineAuthorizationMu.Unlock() }
}
func currentMachineAuthorization() MachineAuthorization {
	machineAuthorizationMu.RLock()
	defer machineAuthorizationMu.RUnlock()
	return machineAuthorization
}
func CanControl(node, action string) bool {
	authorizer := currentMachineAuthorization()
	return authorizer != nil && authorizer.CanControl(node) && canControlPolicy(node, action)
}
func canControlPolicy(node, action string) bool {
	caps, reason := policySnapshot(node)
	return reason == "" && slices.Contains(caps, action)
}

// ControlReadiness is a read-only hint for one selected node. The real operation
// still revalidates the session, machine identity and policy at dispatch.
func ControlReadiness(node string, actions []string) map[string]string {
	states := make(map[string]string, len(actions))
	caps, reason := policySnapshot(node)
	if reason == "" {
		authorizer := currentMachineAuthorization()
		if authorizer == nil || !authorizer.CanControl(node) {
			reason = "identity_unavailable"
		}
	}
	for _, action := range actions {
		switch {
		case action == access.NodeRead || action == access.CommandRead:
			states[action] = "hub_read"
		case action == access.NetworkACLWrite || action == access.NetworkPeerWrite:
			states[action] = "network_workflow"
		case reason != "":
			states[action] = reason
		case !slices.Contains(caps, action):
			states[action] = "not_advertised"
		default:
			states[action] = "ready"
		}
	}
	return states
}

func policySnapshot(node string) ([]string, string) {
	_, _, keyID, ok := currentSigningKey()
	mu.RLock()
	defer mu.RUnlock()
	if connectedClients[node] == nil && !presenceOnly[node].expire.After(time.Now()) {
		return nil, "offline"
	}
	if !ok {
		return nil, "signing_unavailable"
	}
	report := latestReport[node]
	if report == nil || report.ControlPolicy == nil {
		return nil, "policy_unknown"
	}
	p := report.ControlPolicy
	if p.Version != v2.ControlPolicyVersion || len(p.Epoch) != 32 || p.Node != node {
		return nil, "policy_incompatible"
	}
	if p.KeyID != keyID {
		return nil, "key_mismatch"
	}
	return slices.Clone(p.Capabilities), ""
}
func ClearControlPolicy(node string) {
	mu.Lock()
	defer mu.Unlock()
	if report := latestReport[node]; report != nil {
		copy := *report
		copy.ControlPolicy = nil
		latestReport[node] = &copy
	}
}
func PrepareOperation(ctx context.Context, node, method string, params any) (*PreparedOperation, error) {
	meta := rpc.MetaFromContext(ctx)
	if meta != nil && meta.Principal != nil && meta.Principal.Type == rpc.PrincipalPatrol {
		op, ok := params.(v2.FabricOperation)
		if !ok || method != v2.MethodAgentFabric || op.Op != "inspect_managed" || op.UUID != node || len(op.Args) != 1 || op.Args["interface"] != meta.Principal.PatrolInterface {
			return nil, access.ErrDenied
		}
	}
	var action string
	switch method {
	case v2.MethodAgentExec:
		action = access.CommandExec
	case v2.MethodAgentTerminal:
		action = access.Terminal
	case v2.MethodAgentFile:
		var p v2.FileOperation
		if err := bindV2EventParams(params, &p); err != nil {
			return nil, err
		}
		action = v2.FileAction(p.Op)
	case v2.MethodAgentDocker:
		var p v2.DockerOperation
		if err := bindV2EventParams(params, &p); err != nil {
			return nil, err
		}
		action = v2.DockerAction(p.Op)
	case v2.MethodAgentFabric:
		var p v2.FabricOperation
		if err := bindV2EventParams(params, &p); err != nil {
			return nil, err
		}
		action = v2.FabricAction(p.Op)
	}
	if action == "" || access.Default().Authorize(meta, action, node) != nil {
		return nil, access.ErrDenied
	}
	if !CanControl(node, action) {
		return nil, ErrLocalPolicy
	}
	priv, _, _, ok := currentSigningKey()
	if !ok {
		return nil, errors.New("operation ticket signing key unavailable")
	}
	var client models.Client
	err := dbcore.GetDBInstance().Select("uuid").Where("uuid = ?", node).First(&client).Error
	if err != nil {
		return nil, errors.New("node unavailable")
	}
	mu.RLock()
	report := latestReport[node]
	epoch := ""
	if report != nil && report.ControlPolicy != nil {
		epoch = report.ControlPolicy.Epoch
	}
	mu.RUnlock()
	if len(epoch) != 32 {
		return nil, ErrLocalPolicy
	}
	signed, err := v2.SignOperation(node, epoch, access.Actor(meta), priv, method, params, time.Now())
	if err != nil {
		return nil, err
	}
	return &PreparedOperation{node: node, method: method, action: action, params: signed, meta: meta}, nil
}
func (p *PreparedOperation) Dispatch() bool {
	return p.dispatchContext(context.Background())
}

func (p *PreparedOperation) dispatchContext(ctx context.Context) bool {
	if p == nil || ctx.Err() != nil {
		return false
	}
	authorizer := currentMachineAuthorization()
	if authorizer == nil {
		return false
	}
	dispatched := false
	err := authorizer.WithControl(ctx, p.node, func() error {
		if access.Default().Check(p.meta, p.action, p.node) != nil || !canControlPolicy(p.node, p.action) || !validCurrentTicket(p.node, p.method, p.params) {
			return ErrLocalPolicy
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		dispatched = dispatchV2Event(p.node, p.method, p.params, p.meta)
		return nil
	})
	return err == nil && dispatched
}

func (p *PreparedOperation) CancelQueued() {
	if p == nil {
		return
	}
	ticket, err := v2.TicketFromOperation(p.method, p.params)
	if err != nil {
		return
	}
	v2EventMu.Lock()
	defer v2EventMu.Unlock()
	q := v2EventQueues[p.node]
	if q == nil {
		return
	}
	events := q.events[:0]
	for _, event := range q.events {
		t, e := v2.TicketFromOperation(event.Method, event.Params)
		if e == nil && t.Nonce == ticket.Nonce {
			delete(q.authorization, event.ID)
			continue
		}
		events = append(events, event)
	}
	q.events = events
}
func validCurrentTicket(node, method string, params any) bool {
	_, pub, keyID, ok := currentSigningKey()
	if !ok {
		return false
	}
	var client models.Client
	if dbcore.GetDBInstance().Select("uuid").Where("uuid = ?", node).First(&client).Error != nil {
		return false
	}
	ticket, err := v2.VerifyOperation(node, pub, method, params, time.Now(), 0)
	if err != nil {
		return false
	}
	mu.RLock()
	report := latestReport[node]
	compatible := report == nil || report.ControlPolicy == nil || (report.ControlPolicy.Epoch == ticket.AgentEpoch && report.ControlPolicy.Version == v2.ControlPolicyVersion && report.ControlPolicy.KeyID == keyID)
	mu.RUnlock()
	return compatible
}
func queuedOperationState(q *v2EventQueue, event v2.Event) (allowed, discard bool) {
	if !v2.IsControlledMethod(event.Method) {
		return true, false
	}
	ticket, err := v2.TicketFromOperation(event.Method, event.Params)
	if err != nil || ticket.Node != q.node || !validCurrentTicket(q.node, event.Method, event.Params) {
		return false, true
	}
	meta := q.authorization[event.ID]
	if meta == nil {
		return false, true
	}
	if access.Default().Check(meta, ticket.Action, q.node) != nil {
		_ = access.Default().Audit(meta, ticket.Action, q.node, "denied", "queued_permission_revoked")
		return false, true
	}
	if CanControl(q.node, ticket.Action) {
		return true, false
	}
	// Reconnect requires a fresh report; retain tickets briefly while waiting.
	// An actual report disabling this capability cancels them permanently.
	mu.RLock()
	report := latestReport[q.node]
	incompatible := report != nil && report.ControlPolicy != nil
	mu.RUnlock()
	return false, incompatible
}

// ClearMachineState removes capability and queued-operation state after
// identity revocation/migration. Already delivered tickets remain node-local.
func ClearMachineState(node string) {
	ClearControlPolicy(node)
	v2EventMu.Lock()
	if q := v2EventQueues[node]; q != nil {
		q.events = nil
		q.authorization = make(map[string]*rpc.ContextMeta)
		close(q.signal)
		q.signal = make(chan struct{})
	}
	v2EventMu.Unlock()
}
