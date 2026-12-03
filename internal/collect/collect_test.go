package collect

import (
	"os"
	"testing"
)

func TestParseSMI(t *testing.T) {
	f, err := os.Open("testdata/nvidia-smi-8xh200.xml")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	l, err := parseSMI(f)
	if err != nil {
		t.Fatal(err)
	}
	if len(l.GPUs) != 8 || l.Driver != "580.178.04" {
		t.Fatalf("gpus=%d driver=%q", len(l.GPUs), l.Driver)
	}
	g := l.GPUs[0]
	if leadingNumber(g.FB.Total) != 143771 || leadingNumber(g.Power.Limit) != 700 {
		t.Errorf("mem=%q power=%q", g.FB.Total, g.Power.Limit)
	}
}

func TestNormalizeSKU(t *testing.T) {
	for _, tc := range []struct {
		product string
		nvlink  bool
		want    string
	}{
		{"NVIDIA H200", true, "H200-SXM"},
		{"NVIDIA H100 80GB HBM3", true, "H100-SXM"},
		{"NVIDIA H100 PCIe", false, "H100-PCIe"},
		{"NVIDIA H200 NVL", true, "H200-NVL"},
		{"NVIDIA B200", true, "B200-SXM"},
		{"NVIDIA GB300", true, "GB300-NVL"},
		{"NVIDIA RTX PRO 6000 Blackwell Server Edition", false, "RTX-PRO-6000"},
	} {
		if got := normalizeSKU(tc.product, tc.nvlink); got != tc.want {
			t.Errorf("normalizeSKU(%q) = %q, want %q", tc.product, got, tc.want)
		}
	}
}

func TestStripANSI(t *testing.T) {
	if got := stripANSI("\x1b[4mGPU0\x1b[0m"); got != "GPU0" {
		t.Errorf("got %q", got)
	}
}

func TestCPUIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, cpuinfo string
		vendor        string
		family, model int
	}{
		{"kvm masked brand", "processor\t: 0\nvendor_id\t: GenuineIntel\ncpu family\t: 6\nmodel\t\t: 143\nmodel name\t: 06/8f\n\nprocessor\t: 1\nmodel\t\t: 1\n", "GenuineIntel", 6, 0x8f},
		{"grace", "processor\t: 0\nBogoMIPS\t: 2000.00\nCPU implementer\t: 0x41\nCPU architecture: 8\nCPU variant\t: 0x0\nCPU part\t: 0xd4f\n", "ARM", 0x41, 0xd4f},
	} {
		v, f, m := cpuIdentity(tc.cpuinfo)
		if v != tc.vendor || f != tc.family || m != tc.model {
			t.Errorf("%s: got %s %#x %#x, want %s %#x %#x", tc.name, v, f, m, tc.vendor, tc.family, tc.model)
		}
	}
}
