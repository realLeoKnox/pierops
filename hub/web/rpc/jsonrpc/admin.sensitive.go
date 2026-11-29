package jsonrpc

import "github.com/komari-monitor/komari/pkg/rpc"

// One audited list shared by REST bridges, direct HTTP RPC and WS frames.
// Scope/RBAC remains authoritative; step-up is an additional user boundary.
func init() {
	for _, name := range []string{
		"dbQuery", "dbExec", "getClientToken", "getAgentStartupConfig", "getSessions", "getSettings", "getOidcProvider",
		"addClient", "editClient", "removeClient", "orderClients", "editSettings", "setOidcProvider", "switchAgentVersion",
		"fileMkdir", "fileDelete", "fileMove", "fileCopy", "fileChmod", "fileChown",
		"deleteSession", "deleteAllSessions", "clearRecords", "clearAllRecords",
		"setPluginEnabled", "setPluginConfiguration", "getPluginConfiguration", "deletePlugin",
	} {
		rpc.MarkSensitive("admin:" + name)
	}
}
