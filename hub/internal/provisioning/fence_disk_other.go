//go:build !unix

package provisioning

import (
	"errors"
	"os"
)

const noFollow = 0

func checkOwner(info os.FileInfo) error {
	return errors.New("secure configuration fence storage requires Unix")
}
func lockStore(root *os.Root, create bool) (func(), error) {
	return nil, errors.New("secure configuration fence storage requires Unix")
}
