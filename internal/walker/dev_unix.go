//go:build unix

package walker

import (
	"os"
	"syscall"
)

func getDeviceID(_ string, fi os.FileInfo) (uint64, bool) {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Dev), true
	}
	return 0, false
}
