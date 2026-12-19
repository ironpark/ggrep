//go:build !unix

package walker

import "os"

func getDeviceID(fi os.FileInfo) (uint64, bool) {
	return 0, false
}
