//go:build !windows

package index

import "context"

type batchRefreshResult struct {
	dirsChecked   int
	filesChecked  int
	changedDirs   []string
	deletedDirs   []string
	modifiedIDs   []uint32
	modifiedPaths []string
	removedIDs    []uint32
}

func refreshDirsAndFilesBatch(
	_ context.Context,
	_ *parsedIdx,
	_ *deltaSegment,
	_ string,
	_ string,
	_ map[uint32]struct{},
	_ int,
) (batchRefreshResult, bool, error) {
	return batchRefreshResult{}, false, nil
}
