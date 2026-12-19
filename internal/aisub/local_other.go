//go:build !windows

package aisub

import "os/exec"

func hideLocalCommand(*exec.Cmd) {}
