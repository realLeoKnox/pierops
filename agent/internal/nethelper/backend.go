package nethelper

import "context"

// Backend abstracts kernel WireGuard, routing, and minimal nftables operations
// so the state machine and rollback paths can be exhaustively unit tested on
// any platform while Linux deployments execute real `nft`, `ip`, and `wg`.
type Backend interface {
	// CheckPreexistingResources verifies before initial PierOps adoption that no
	// pre-existing interface, route table entries, policy routing rules, or
	// nftables table would be silently taken over or overwritten.
	CheckPreexistingResources(ctx context.Context, spec InterfaceSpec) error
	ApplyFirewall(ctx context.Context, spec InterfaceSpec) error
	ApplyInterface(ctx context.Context, spec InterfaceSpec, privateKeyPath string) error
	RemoveInterface(ctx context.Context, iface string, routeTable int) error
	RemoveFirewall(ctx context.Context, iface string) error
}
