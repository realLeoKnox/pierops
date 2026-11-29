package utils

import "testing"

func TestSecretComparisonRejectsMissingAndWrongValues(t *testing.T) {
	for _, sample := range []struct {
		a, b string
		want bool
	}{{"", "", false}, {"test-key", "", false}, {"test-key", "test-key", true}, {"test-key", "test-kex", false}, {"test-key", "test-key-extra", false}} {
		if SecretEqual(sample.a, sample.b) != sample.want {
			t.Fatal("secret comparison mismatch")
		}
	}
}
