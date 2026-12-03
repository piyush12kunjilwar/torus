// Package cpuid names CPU microarchitectures from the vendor, family and
// model numbers the kernel reports. Hypervisors often mask the brand string
// (it reads "06/8f" on some KVM guests) but pass these numbers through, so
// they are the reliable way to say what a host runs.
package cpuid

import (
	"fmt"
	"regexp"
	"strings"
)

// Vendors as reported in /proc/cpuinfo (vendor_id) or, on Arm, derived from
// the "CPU implementer" field.
const (
	Intel = "GenuineIntel"
	AMD   = "AuthenticAMD"
	Arm   = "ARM"
	// NVIDIA is the implementer of NVIDIA-designed Arm cores.
	NVIDIA = "NVIDIA"
)

type span struct {
	family, lo, hi int
	name           string
}

// Server and workstation parts likely to sit next to datacenter GPUs. Model
// ranges follow the kernel's arch/x86/include/asm/intel-family.h and AMD's
// family/model documentation.
var x86 = map[string][]span{
	Intel: {
		{6, 0x3f, 0x3f, "Haswell"},
		{6, 0x4f, 0x4f, "Broadwell"},
		{6, 0x55, 0x55, "Skylake / Cascade Lake"},
		{6, 0x6a, 0x6c, "Ice Lake"},
		{6, 0x8f, 0x8f, "Sapphire Rapids"},
		{6, 0xad, 0xae, "Granite Rapids"},
		{6, 0xaf, 0xaf, "Sierra Forest"},
		{6, 0xcf, 0xcf, "Emerald Rapids"},
	},
	AMD: {
		{0x17, 0x00, 0x0f, "Naples"},
		{0x17, 0x30, 0x3f, "Rome"},
		{0x19, 0x00, 0x0f, "Milan"},
		{0x19, 0x10, 0x1f, "Genoa"},
		{0x19, 0xa0, 0xaf, "Bergamo"},
		{0x1a, 0x00, 0x1f, "Turin"},
	},
}

// Arm cores keyed by implementer and part number ("CPU part").
var arm = map[[2]int]string{
	{0x41, 0xd0c}: "Neoverse N1",
	{0x41, 0xd40}: "Neoverse V1",
	{0x41, 0xd4f}: "Neoverse V2 (Grace)",
	{0x41, 0xd8e}: "Neoverse N3",
	{0x41, 0xd84}: "Neoverse V3",
}

// Microarchitecture returns a name such as "Sapphire Rapids", or "" when the
// combination is not known.
func Microarchitecture(vendor string, family, model int) string {
	if vendor == Arm || vendor == NVIDIA {
		return arm[[2]int{family, model}]
	}
	for _, s := range x86[vendor] {
		if s.family == family && model >= s.lo && model <= s.hi {
			return s.name
		}
	}
	return ""
}

// ArmVendor names an Arm implementer code.
func ArmVendor(implementer int) string {
	if implementer == 0x4e {
		return NVIDIA
	}
	return Arm
}

// Masked reports whether a brand string carries no model information: empty,
// or the "family/model" hex digits some hypervisors put in its place.
func Masked(brand string) bool {
	b := strings.TrimSpace(brand)
	return b == "" || maskedBrand.MatchString(b)
}

var maskedBrand = regexp.MustCompile(`^[0-9a-fA-F]{1,2}/[0-9a-fA-F]{1,2}$`)

var (
	brandNoise = regexp.MustCompile(`\((R|TM|tm)\)|\bCPU\b|@.*$|\d+-Core|\bProcessor\b`)
	spaces     = regexp.MustCompile(`\s+`)
)

// Name is the name to show for a CPU: the tidied brand string or, when a
// hypervisor masked it, the product line and microarchitecture derived from
// the CPUID numbers, e.g. "Intel Xeon (Sapphire Rapids)". It returns "" when
// nothing identifies the CPU.
func Name(brand, vendor string, family, model int) string {
	if !Masked(brand) {
		return truncate(strings.TrimSpace(spaces.ReplaceAllString(brandNoise.ReplaceAllString(brand, " "), " ")), 64)
	}
	arch := Microarchitecture(vendor, family, model)
	line := map[string]string{Intel: "Intel Xeon", AMD: "AMD EPYC"}[vendor]
	switch {
	case arch != "" && line != "":
		return line + " (" + arch + ")"
	case arch != "":
		return arch
	case line != "":
		return fmt.Sprintf("%s (family %d, model %#x)", line, family, model)
	}
	return ""
}

func truncate(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
}
