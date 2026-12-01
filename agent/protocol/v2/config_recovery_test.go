package v2

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"
)

func TestRecoveryStrictWrappersAndEvidenceOnly(t *testing.T) {
	p, batch, _, _ := trustFixture(t)
	q := ConfigRecoveryRequest{Version: 1, TrustGeneration: 1}
	h := NewConfigHistoryHash()
	for _, e := range batch.Configs {
		WriteConfigHistory(h, e)
	}
	page := ConfigRecoveryPage{Version: 1, NodeUUID: batch.NodeUUID, TargetRevision: 3, TargetDigest: ConfigEnvelopeDigest(batch.Configs[2]), HistoryDigest: ConfigHistoryHash(h), TrustGeneration: 1, Page: batch}
	raw, _ := json.Marshal(page)
	decoded, e := DecodeConfigRecoveryPage(bytes.NewReader(raw))
	if e != nil || decoded.Match(q, batch.NodeUUID) != nil {
		t.Fatal(e)
	}
	for _, raw := range [][]byte{append(append([]byte{}, raw...), '\n'), []byte(`{"version":1,"version":1}`), bytes.Repeat([]byte{'x'}, MaxConfigRecoveryPageBytes+1)} {
		if _, e := DecodeConfigRecoveryPage(bytes.NewReader(raw)); e == nil {
			t.Fatal("noncanonical page")
		}
	}
	invalid := q
	invalid.TargetRevision = MaxConfigRecoveryRevisions + 1
	invalid.TargetDigest = page.TargetDigest
	invalid.HistoryDigest = page.HistoryDigest
	if invalid.Validate() == nil {
		t.Fatal("revision budget")
	}
	invalid = q
	invalid.Cursor = 1
	if invalid.Validate() == nil {
		t.Fatal("cursor without anchor")
	}
	// All history may be expired for evidence verification, but the original
	// live Sync validator and the final recovery commit must still reject it.
	now := time.Unix(1300, 0)
	if _, e := VerifyConfigHistory(batch, batch.NodeUUID, 0, now, func(e SignedConfig, base uint64, at time.Time, hist bool) (ConfigProposal, error) {
		return p.Verify(e, batch.NodeUUID, base, at, hist)
	}); e != nil {
		t.Fatal("historical evidence", e)
	}
	if _, e := VerifyConfigSyncTrust(batch, batch.NodeUUID, 0, now, p); e == nil {
		t.Fatal("expired evidence treated as candidate")
	}
}
