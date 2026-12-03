package cpuid

import "testing"

func TestMicroarchitecture(t *testing.T) {
	for _, tc := range []struct {
		vendor        string
		family, model int
		want          string
	}{
		{Intel, 6, 0x8f, "Sapphire Rapids"}, // Forge staging H200 host
		{Intel, 6, 0xcf, "Emerald Rapids"},
		{AMD, 0x19, 0x11, "Genoa"},
		{AMD, 0x1a, 0x02, "Turin"},
		{Arm, 0x41, 0xd4f, "Neoverse V2 (Grace)"},
		{Intel, 6, 0x01, ""},
	} {
		if got := Microarchitecture(tc.vendor, tc.family, tc.model); got != tc.want {
			t.Errorf("Microarchitecture(%s, %#x, %#x) = %q, want %q", tc.vendor, tc.family, tc.model, got, tc.want)
		}
	}
}

func TestMasked(t *testing.T) {
	for brand, want := range map[string]bool{
		"06/8f": true, "": true,
		"Intel(R) Xeon(R) Platinum 8480+": false,
		"AMD EPYC 9654 96-Core Processor": false,
	} {
		if got := Masked(brand); got != want {
			t.Errorf("Masked(%q) = %v, want %v", brand, got, want)
		}
	}
}
