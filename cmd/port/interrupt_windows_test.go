package main

import (
	"os"
	"os/exec"
	"syscall"
)

const ctrlBreakEvent = 1

// ownProcessGroup keeps the interrupt away from the test itself.
func ownProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

// interrupt sends Ctrl+Break, which Go reports as os.Interrupt; Windows cannot send Ctrl+C to one group.
func interrupt(process *os.Process) error {
	send := syscall.NewLazyDLL("kernel32.dll").NewProc("GenerateConsoleCtrlEvent")
	if ok, _, err := send.Call(ctrlBreakEvent, uintptr(process.Pid)); ok == 0 {
		return err
	}
	return nil
}
