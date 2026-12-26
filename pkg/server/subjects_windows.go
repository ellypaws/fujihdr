package server

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func hideSubjectConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = new(syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW})
}
