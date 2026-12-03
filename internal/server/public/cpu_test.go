package public

import (
	"testing"

	"github.com/HyperbolicLabs/torus/pkg/schema/v1alpha1"
)

func TestCPUName(t *testing.T) {
	for _, tc := range []struct {
		cpu  v1alpha1.CPU
		want string
	}{
		{v1alpha1.CPU{Model: "06/8f", Vendor: "GenuineIntel", Family: 6, ModelID: 0x8f}, "Intel Xeon (Sapphire Rapids)"},
		{v1alpha1.CPU{Model: "Intel(R) Xeon(R) Platinum 8480+"}, "Intel Xeon Platinum 8480+"},
		{v1alpha1.CPU{Model: "AMD EPYC 9654 96-Core Processor"}, "AMD EPYC 9654"},
		{v1alpha1.CPU{Model: "Intel(R) Xeon(R) Gold 6338 CPU @ 2.00GHz"}, "Intel Xeon Gold 6338"},
		{v1alpha1.CPU{Vendor: "ARM", Family: 0x41, ModelID: 0xd4f}, "Neoverse V2 (Grace)"},
		{v1alpha1.CPU{Model: "06/ff", Vendor: "GenuineIntel", Family: 6, ModelID: 0xff}, "Intel Xeon (family 6, model 0xff)"},
		{v1alpha1.CPU{Model: "06/8f"}, ""},
	} {
		if got := cpuName(&tc.cpu); got != tc.want {
			t.Errorf("cpuName(%+v) = %q, want %q", tc.cpu, got, tc.want)
		}
	}
}
