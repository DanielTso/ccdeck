//go:build !linux && !darwin

package launch

import "errors"

type unsupportedProcs struct{}

func systemProcs() Procs { return unsupportedProcs{} }

func (unsupportedProcs) Parent(int) (int, error) {
	return 0, errors.New("process tree lookup unsupported on this OS")
}
