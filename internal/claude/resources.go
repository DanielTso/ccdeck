package claude

import (
	"github.com/DanielTso/ccdeck/internal/core"
	"github.com/DanielTso/ccdeck/internal/procres"
)

// ResourceSampler samples live OS process-tree resource usage for a root PID.
type ResourceSampler interface {
	Sample(rootPID int) *core.Resources
}

// SystemResourceSampler returns the OS process-tree resource sampler.
func SystemResourceSampler() ResourceSampler {
	return procres.New()
}
