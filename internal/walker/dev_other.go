//go:build !unix && !windows

package walker

import "os"

func getDeviceID(_ string, _ os.FileInfo) (uint64, bool) {
	return 0, false
}
