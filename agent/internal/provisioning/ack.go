package provisioning

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/komari-monitor/komari-agent/internal/mtlstransport"
	v2 "github.com/komari-monitor/komari-agent/protocol/v2"
)

// ReportCandidate reports a durable local snapshot. Success means the Hub
// recorded this node's claim, not that a configuration was activated. A lost
// response is retried from durable Status without changing local state.
func (r *Receiver) ReportCandidate(ctx context.Context, transport *mtlstransport.Client) (v2.ConfigReceipt, error) {
	if transport == nil || transport.Metadata().NodeUUID != r.node {
		return v2.ConfigReceipt{}, errors.New("configuration transport identity mismatch")
	}
	status, err := r.Status()
	if err != nil {
		return v2.ConfigReceipt{}, err
	}
	ack := v2.ConfigAck{Version: v2.ConfigAckVersion, Mode: status.Mode, Revision: status.Revision, Digest: status.Digest}
	if err = ack.Validate(); err != nil {
		return v2.ConfigReceipt{}, errors.New("no accepted configuration to report")
	}
	raw, err := json.Marshal(ack)
	if err != nil {
		return v2.ConfigReceipt{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, transport.URL("/api/agent/config/ack"), bytes.NewReader(raw))
	if err != nil {
		return v2.ConfigReceipt{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	res, err := transport.HTTPClient(15 * time.Second).Do(req)
	if err != nil {
		return v2.ConfigReceipt{}, errors.New("configuration report failed")
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return v2.ConfigReceipt{}, errors.New("configuration report unavailable")
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, v2.MaxConfigAckBytes+1))
	if err != nil {
		return v2.ConfigReceipt{}, errors.New("configuration receipt incomplete")
	}
	if err = ctx.Err(); err != nil {
		return v2.ConfigReceipt{}, err
	}
	receipt, err := v2.DecodeConfigReceipt(bytes.NewReader(b))
	if err != nil {
		return v2.ConfigReceipt{}, err
	}
	if err = receipt.ValidateFor(r.node, ack); err != nil {
		return v2.ConfigReceipt{}, err
	}
	return receipt, nil
}
