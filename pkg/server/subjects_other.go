//go:build !windows

package server

import "os/exec"

func hideSubjectConsole(*exec.Cmd) {}
