//go:build !pierops_oauth

package oauth

// All is a no-op in default PierOps builds where OAuth providers are compiled
// out (enable with -tags pierops_oauth).
func All() {}
