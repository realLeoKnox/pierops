//go:build !unix

package pki

import "errors"

func lockPKIDirectory(dir string) (func(), error) {
	return nil, errors.New("PKI generation mutations require an OS-supported exclusive directory lock")
}

func lockPKIDirectoryShared(dir string) (func(), error) { return lockPKIDirectory(dir) }
