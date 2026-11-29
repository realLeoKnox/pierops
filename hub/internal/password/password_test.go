package password

import (
	"crypto/sha256"
	"encoding/base64"
	"golang.org/x/crypto/bcrypt"
	"strings"
	"testing"
)

func TestCurrentPasswordsUseIndependentSaltsAndRejectChangedInputs(t *testing.T) {
	pass := strings.Repeat("long password", 8) // no bcrypt 72-byte truncation
	a, err := Hash(pass)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Hash(pass)
	if err != nil {
		t.Fatal(err)
	}
	if a == b {
		t.Fatal("password salts were reused")
	}
	if ok, old := Verify(a, pass); !ok || old {
		t.Fatal("current hash did not verify")
	}
	for _, bad := range []string{"", pass + "x", strings.Replace(a, "m=65536", "m=999999999", 1), strings.Replace(a, "v=19", "v=16", 1), a + "corrupt"} {
		encoded, input := a, bad
		if strings.HasPrefix(bad, "$") {
			encoded, input = bad, pass
		}
		if ok, _ := Verify(encoded, input); ok {
			t.Fatal("changed input or unsafe PHC parameters accepted")
		}
	}
	if _, err = Hash(strings.Repeat("x", MaxBytes+1)); err == nil {
		t.Fatal("oversized password accepted")
	}
}
func TestHistoricalPasswordsVerifyButRequireUpgrade(t *testing.T) {
	pass := "test-only historical password"
	sum := sha256.Sum256([]byte(pass + legacySalt))
	old := base64.StdEncoding.EncodeToString(sum[:])
	b, err := bcrypt.GenerateFromPassword([]byte(pass), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	for _, encoded := range []string{old, string(b)} {
		if ok, upgrade := Verify(encoded, pass); !ok || !upgrade {
			t.Fatal("historical format cannot migrate")
		}
		if ok, _ := Verify(encoded, "incorrect"); ok {
			t.Fatal("wrong password accepted")
		}
	}
}
