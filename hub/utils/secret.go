package utils

import "crypto/subtle"

// SecretEqual rejects empty values; length is public protocol metadata.
func SecretEqual(a, b string) bool {
	return len(a) > 0 && len(a) == len(b) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
