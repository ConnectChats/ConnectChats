package main

import (
	"os/exec"
	"syscall"
)

// A bridge stops with this process, even when this process is killed without the chance to stop it.
func childOfThisProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
}
