//go:build !windows

package connect

import "os/exec"

func hide(cmd *exec.Cmd) {}
