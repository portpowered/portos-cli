//go:build !windows

package main

import (
	"os"
	"os/exec"
)

func ownProcessGroup(*exec.Cmd) {}

func interrupt(process *os.Process) error { return process.Signal(os.Interrupt) }
