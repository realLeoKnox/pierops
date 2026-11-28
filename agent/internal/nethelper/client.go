package nethelper

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

// ForwardToHelper sends a Hub-signed FabricOperation verbatim over the local
// Unix domain socket to pierops-net-helper so the helper can independently
// verify the Ed25519 ticket and local allowlist.
func ForwardToHelper(ctx context.Context, socketPath string, op v2.FabricOperation) (v2.FabricResult, error) {
	if strings.TrimSpace(socketPath) == "" {
		socketPath = DefaultSocketPath
	}
	var d net.Dialer
	dialCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	conn, err := d.DialContext(dialCtx, "unix", socketPath)
	if err != nil {
		return v2.FabricResult{}, errors.New("pierops-net-helper is unavailable on local socket")
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(connDeadline))

	payload, err := json.Marshal(op)
	if err != nil {
		return v2.FabricResult{}, err
	}
	if _, err := conn.Write(payload); err != nil {
		return v2.FabricResult{}, err
	}
	if uc, ok := conn.(*net.UnixConn); ok {
		_ = uc.CloseWrite()
	}

	raw, err := io.ReadAll(io.LimitReader(conn, maxHelperRequestBytes))
	if err != nil {
		return v2.FabricResult{}, err
	}
	var res v2.FabricResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return v2.FabricResult{}, errors.New("invalid response from pierops-net-helper")
	}
	return res, nil
}
