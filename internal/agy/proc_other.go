//go:build !linux && !darwin

package agy

func (systemProcessFinder) Find() (agyProcess, bool) {
	return agyProcess{}, false
}
