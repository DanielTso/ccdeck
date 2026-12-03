package agy

import (
	"github.com/DanielTso/ccdeck/internal/core"
	"github.com/DanielTso/ccdeck/internal/procres"
)

type resourceSampler interface {
	Sample(rootPID int) *core.Resources
}

func newResourceSampler() resourceSampler {
	return procres.New()
}
