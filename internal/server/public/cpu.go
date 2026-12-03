package public

import (
	"github.com/HyperbolicLabs/torus/internal/cpuid"
	"github.com/HyperbolicLabs/torus/pkg/schema/v1alpha1"
)

// cpuName is the name shown for a host CPU; see cpuid.Name.
func cpuName(c *v1alpha1.CPU) string { return cpuid.Name(c.Model, c.Vendor, c.Family, c.ModelID) }
