//go:build (!darwin || ios) && !windows

package netproxy

func readSystemProxies() systemProxies { return systemProxies{} }
