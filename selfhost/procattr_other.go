//go:build !linux

package main

import "os/exec"

func childOfThisProcess(cmd *exec.Cmd) {}
