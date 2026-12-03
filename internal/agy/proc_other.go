//go:build !linux

package agy

func (systemProcessFinder) Find() (agyProcess, bool) {
	return agyProcess{}, false
}
