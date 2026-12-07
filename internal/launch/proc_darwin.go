//go:build darwin

package launch

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"time"
)

type psProcs struct{}

func systemProcs() Procs { return psProcs{} }

func (psProcs) Parent(pid int) (int, error) {
	if pid <= 0 {
		return 0, fmt.Errorf("invalid pid %d", pid)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "ps", "-o", "ppid=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return 0, err
	}
	return parsePPID(string(out))
}
