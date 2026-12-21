//go:build !unix && !windows

package cli

import "os/exec"

func setDetachedSysProcAttr(_ *exec.Cmd) {}
