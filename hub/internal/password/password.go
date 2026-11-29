// Package password owns the versioned password format. New writes use Argon2id;
// legacy formats are verification-only and upgraded after successful login.
package password

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/bcrypt"
)

const parameters = "m=65536,t=3,p=1"
const legacySalt = "06Wm4Jv1Hkxx" // historical digest compatibility only
const MaxBytes = 1024

// Bound aggregate memory even when callers outside HTTP verify concurrently.
var slots = make(chan struct{}, 4)

func derive(pass string, salt []byte) []byte {
	slots <- struct{}{}
	defer func() { <-slots }()
	return argon2.IDKey([]byte(pass), salt, 3, 64*1024, 1, 32)
}
func Hash(pass string) (string, error) {
	if len(pass) == 0 || len(pass) > MaxBytes {
		return "", errors.New("password must be 1-1024 bytes")
	}
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := derive(pass, salt)
	return "$argon2id$v=19$" + parameters + "$" + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(key), nil
}

// Dummy performs the same memory-hard work as a current-format comparison for
// unknown/disabled users and failed historical digests. Timing is not promised
// to be identical across historical bcrypt costs or database queries.
func Dummy(pass string) {
	if len(pass) > MaxBytes {
		pass = "invalid-length"
	}
	_ = derive(pass, make([]byte, 16))
}
func Verify(encoded, pass string) (valid, upgrade bool) {
	if len(pass) == 0 || len(pass) > MaxBytes {
		return false, false
	}
	if strings.HasPrefix(encoded, "$argon2id$") {
		parts := strings.Split(encoded, "$")
		if len(encoded) > 200 || len(parts) != 6 || parts[2] != "v=19" || parts[3] != parameters {
			Dummy(pass)
			return false, false
		}
		salt, e := base64.RawStdEncoding.Strict().DecodeString(parts[4])
		key, e2 := base64.RawStdEncoding.Strict().DecodeString(parts[5])
		if e != nil || e2 != nil || len(salt) != 16 || len(key) != 32 {
			Dummy(pass)
			return false, false
		}
		return subtle.ConstantTimeCompare(derive(pass, salt), key) == 1, false
	}
	if strings.HasPrefix(encoded, "$2") {
		cost, err := bcrypt.Cost([]byte(encoded))
		if err == nil && cost <= 14 && bcrypt.CompareHashAndPassword([]byte(encoded), []byte(pass)) == nil {
			return true, true
		}
		Dummy(pass)
		return false, false
	}
	old, err := base64.StdEncoding.Strict().DecodeString(encoded)
	sum := sha256.Sum256([]byte(pass + legacySalt))
	if err == nil && len(old) == 32 && subtle.ConstantTimeCompare(old, sum[:]) == 1 {
		return true, true
	}
	Dummy(pass)
	return false, false
}
