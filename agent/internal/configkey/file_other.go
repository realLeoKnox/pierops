//go:build !unix

package configkey

import "os"

const keyReadFlags = os.O_RDONLY

func trustedOwner(os.FileInfo) bool { return false }
func rootOwned(os.FileInfo) bool    { return false }
func singleLink(os.FileInfo) bool   { return false }
