//go:build !windows

package app

import "github.com/egoist/mygo"

func startPipSystemDrag(*mygo.Window) bool { return false }
