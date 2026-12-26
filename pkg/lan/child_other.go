//go:build !windows && !linux

package lan

import "os/exec"

func prepare(*exec.Cmd) {}

// tie leaves cmd running on its own when this process ends.
func tie(*exec.Cmd) (release func(), err error) {
	return func() {}, nil
}
