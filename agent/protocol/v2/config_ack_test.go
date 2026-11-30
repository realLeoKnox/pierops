package v2

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestCandidateAcknowledgementCannotClaimApplication(t *testing.T) {
	a := ConfigAck{Version: 1, Mode: ConfigCandidateAccepted, Revision: 3, Digest: strings.Repeat("ab", 32)}
	b, _ := json.Marshal(a)
	if decoded, err := DecodeConfigAck(bytes.NewReader(b)); err != nil || decoded != a {
		t.Fatal(decoded, err)
	}
	for _, bad := range [][]byte{
		append(append([]byte{}, b...), '\n'), []byte(`null`), []byte(`{}`),
		[]byte(strings.Replace(string(b), `"revision":3`, `"revision":3,"revision":3`, 1)),
		[]byte(strings.Replace(string(b), `"revision":3`, `"node_uuid":"forged","revision":3`, 1)),
		[]byte(strings.Replace(string(b), ConfigCandidateAccepted, "applied", 1)),
		[]byte(strings.Replace(string(b), strings.Repeat("ab", 32), strings.Repeat("AB", 32), 1)),
		bytes.Repeat([]byte{'x'}, MaxConfigAckBytes+1),
	} {
		if _, err := DecodeConfigAck(bytes.NewReader(bad)); err == nil {
			t.Fatal("ambiguous/elevated ack accepted")
		}
	}
	r := ConfigReceipt{Version: 1, NodeUUID: "node", Mode: a.Mode, Revision: a.Revision, Digest: a.Digest, ReceivedAt: 1000, PublicationAuditID: 1, AuditID: 2}
	raw, _ := json.Marshal(r)
	got, err := DecodeConfigReceipt(bytes.NewReader(raw))
	if err != nil || got.ValidateFor("node", a) != nil {
		t.Fatal(got, err)
	}
	for _, mutate := range []func(*ConfigReceipt){func(r *ConfigReceipt) { r.NodeUUID = "other" }, func(r *ConfigReceipt) { r.Revision++ }, func(r *ConfigReceipt) { r.Mode = "applied" }, func(r *ConfigReceipt) { r.Digest = strings.Repeat("cd", 32) }, func(r *ConfigReceipt) { r.AuditID = 0 }} {
		bad := r
		mutate(&bad)
		if bad.ValidateFor("node", a) == nil {
			t.Fatal("unbound receipt accepted")
		}
	}
}
