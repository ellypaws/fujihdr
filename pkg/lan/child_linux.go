package lan

import (
	"os/exec"
	"syscall"
)

func prepare(cmd *exec.Cmd) {
	cmd.SysProcAttr = new(syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL})
}

func tie(*exec.Cmd) (func(), error) {
	return func() {}, nil
}
