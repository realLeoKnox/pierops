//go:build !unix

package mtlstransport

import "os"

const noFollow = 0

func trustedOwner(info os.FileInfo) bool { return false }
