//go:build unix

package mtlstransport

import (
	"os"
	"syscall"
)

const noFollow = syscall.O_NOFOLLOW

func trustedOwner(info os.FileInfo) bool {
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && (st.Uid == 0 || int(st.Uid) == os.Geteuid())
}
