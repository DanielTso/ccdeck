//go:build !linux && !darwin

package procres

import "github.com/DanielTso/ccdeck/internal/core"

// New returns a no-op sampler on platforms without /proc or ps support.
func New() Sampler {
	return noopSampler{}
}

type noopSampler struct{}

func (noopSampler) Sample(int) *core.Resources { return nil }
