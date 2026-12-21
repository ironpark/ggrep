//go:build windows

package cli

import (
	"os/exec"
	"syscall"
)

const (
	winDetachedProcess      = 0x00000008
	winCreateNewProcessGrp  = 0x00000200
	winCreateNoWindow       = 0x08000000
)

func setDetachedSysProcAttr(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: winDetachedProcess | winCreateNewProcessGrp | winCreateNoWindow,
	}
}
