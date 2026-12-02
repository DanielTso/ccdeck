//go:build !unix

package cmd

import "os/exec"

// ownGroup leaves c as it is: cancelling it kills the command alone. Without
// process groups there is no group left behind to clean up after Wait.
func ownGroup(*exec.Cmd) func() { return func() {} }
