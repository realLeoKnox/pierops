//go:build !unix

package machine

import (
	"errors"
	"os"
)

const noFollow = 0

func owned(info os.FileInfo) bool { return false }
func lockFile(root *os.Root) (func(), error) {
	return nil, errors.New("machine identity state requires Unix")
}

func runtimeLease(root *os.Root) (func(), error) {
	return nil, errors.New("machine runtime requires Unix")
}
