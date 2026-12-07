//go:build linux

package launch

func systemProcs() Procs { return procFS{root: "/proc"} }
