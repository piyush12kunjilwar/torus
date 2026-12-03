// Package v1alpha1 defines the wire format a torus client submits.
//
// The schema is versioned like a Kubernetes API: breaking changes get a new
// package, additive changes are allowed within a version.
package v1alpha1

import "time"

// Identifiers for the submission document.
const (
	APIVersion       = "torus.hyperbolic.ai/v1alpha1"
	KindNCCLResult   = "NCCLResult"
	DigestAlgorithm  = "sha256"
	digestDomainBase = "torus/v1alpha1"
)

// DigestDomain returns the domain-separation prefix used when hashing an
// identifier of the given component kind.
func DigestDomain(kind string) string { return digestDomainBase + "|" + kind + "|" }

// Submission is the top-level document posted to the results API.
type Submission struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	// Hosts lists every host the submission covers; single-node runs have one.
	Hosts []Host `json:"hosts"`
	// Fabric is set for multi-node runs.
	Fabric *Fabric `json:"fabric,omitempty"`
	// Env describes the launching host. Per-host differences in driver or
	// NCCL version make a multi-node submission fail validation.
	Env  Env       `json:"environment"`
	Runs []NCCLRun `json:"runs"`
}

// Fabric is a set of hosts benchmarked together. Its digest is derived from
// the sorted host digests, the next layer up from Host.
type Fabric struct {
	Digest string `json:"digest"`
	Nodes  int    `json:"nodes"`
	// Discovery records how the host list was chosen: flag, hostfile or
	// mpi-hostfile.
	Discovery string `json:"discovery"`
}

// Metadata describes the client and the run window.
type Metadata struct {
	ClientVersion string    `json:"clientVersion"`
	StartedAt     time.Time `json:"startedAt"`
	FinishedAt    time.Time `json:"finishedAt"`
	// Labels are free-form, submitter-chosen tags (e.g. provider=foo).
	Labels map[string]string `json:"labels,omitempty"`
}

// Host describes one machine. Raw serial numbers never leave the host: every
// identifier is a domain-separated SHA-256 digest. The server re-keys these
// with a private pepper before anything is published.
type Host struct {
	// Digest is the content address of the host, derived from the sorted
	// digests of its components (see internal/identity).
	Digest     string      `json:"digest"`
	Components []Component `json:"components"`
	GPUs       []GPU       `json:"gpus"`
	CPU        *CPU        `json:"cpu,omitempty"`
	Memory     *Memory     `json:"memory,omitempty"`
	NICs       []NIC       `json:"nics,omitempty"`
	Topology   string      `json:"topology,omitempty"` // `nvidia-smi topo -m`
}

// Component is a hardware part that contributes to the host digest.
type Component struct {
	Kind   string `json:"kind"` // gpu, nic, board, cpu
	Digest string `json:"digest"`
}

// GPU is one NVIDIA GPU as reported by nvidia-smi.
type GPU struct {
	Index        int     `json:"index"`
	Product      string  `json:"product"` // e.g. "NVIDIA H200"
	SKU          string  `json:"sku"`     // normalized, e.g. "H200-SXM"
	Architecture string  `json:"architecture,omitempty"`
	MemoryMiB    int64   `json:"memoryMiB"`
	PCIBusID     string  `json:"pciBusId"`
	PowerLimitW  float64 `json:"powerLimitW,omitempty"`
	Digest       string  `json:"digest"`
}

// CPU is optional host CPU information.
type CPU struct {
	// Model is the brand string. Hypervisors may mask it (e.g. "06/8f"), so
	// the numeric identity below is what names the microarchitecture.
	Model string `json:"model"`
	// Vendor is "GenuineIntel", "AuthenticAMD", "ARM" or "NVIDIA".
	Vendor string `json:"vendor,omitempty"`
	// Family and ModelID are the CPUID family and model on x86, or the
	// implementer and part number on Arm.
	Family    int `json:"family,omitempty"`
	ModelID   int `json:"modelId,omitempty"`
	Sockets   int `json:"sockets"`
	Cores     int `json:"cores"` // physical cores across all sockets
	Threads   int `json:"threads"`
	NUMANodes int `json:"numaNodes,omitempty"`
}

// Memory is optional host memory information.
type Memory struct {
	TotalBytes int64 `json:"totalBytes"`
}

// NIC is an RDMA-capable network device (InfiniBand or RoCE).
type NIC struct {
	Name     string `json:"name"`
	LinkType string `json:"linkType,omitempty"` // InfiniBand, Ethernet
	RateGbps int    `json:"rateGbps,omitempty"`
	Digest   string `json:"digest,omitempty"`
}

// Env is the software environment the benchmark ran in.
type Env struct {
	Kernel      string `json:"kernel"`
	OS          string `json:"os"`
	Driver      string `json:"driver"`
	CUDA        string `json:"cuda"`
	NCCLVersion string `json:"ncclVersion,omitempty"`
	// NCCLTestsVersion is what the nccl-tests binary reports about itself.
	NCCLTestsVersion string `json:"ncclTestsVersion,omitempty"`
	// NCCLTestsSource is "pinned", "path" or "custom". Only pinned builds
	// count toward headline per-SKU numbers.
	NCCLTestsSource string            `json:"ncclTestsSource,omitempty"`
	Virtualized     string            `json:"virtualized,omitempty"` // systemd-detect-virt
	Container       bool              `json:"container"`
	NCCLVariables   map[string]string `json:"ncclVariables,omitempty"`
}

// Scopes of an NCCLRun.
const (
	ScopeHost   = "host"   // intra-node: NVLink/NVSwitch
	ScopeFabric = "fabric" // inter-node: IB/RoCE plus NVLink
)

// NCCLRun is one invocation of an nccl-tests binary.
type NCCLRun struct {
	Op    string `json:"op"` // all_reduce, all_gather, ...
	Scope string `json:"scope"`
	// HostDigest is set on per-host baseline runs inside a multi-node
	// submission, so fabric results can be compared against them.
	HostDigest   string    `json:"hostDigest,omitempty"`
	Args         []string  `json:"args"`
	Ranks        int       `json:"ranks"`
	Nodes        int       `json:"nodes"`
	Rows         []NCCLRow `json:"rows"`
	AvgBusBW     float64   `json:"avgBusBwGBps"`
	PeakBusBW    float64   `json:"peakBusBwGBps"`
	WrongTotal   int64     `json:"wrongTotal"`
	DurationSec  float64   `json:"durationSec"`
	NCCLVersion  string    `json:"ncclVersion,omitempty"`
	TestsVersion string    `json:"ncclTestsVersion,omitempty"`
}

// NCCLRow mirrors one line of the nccl-tests results table.
type NCCLRow struct {
	SizeBytes  int64    `json:"sizeBytes"`
	Count      int64    `json:"count"`
	Type       string   `json:"type"`
	RedOp      string   `json:"redop"`
	Root       int      `json:"root"`
	OutOfPlace NCCLStat `json:"outOfPlace"`
	InPlace    NCCLStat `json:"inPlace"`
}

// NCCLStat is one out-of-place or in-place measurement.
type NCCLStat struct {
	TimeUS float64 `json:"timeUs"`
	AlgBW  float64 `json:"algBwGBps"`
	BusBW  float64 `json:"busBwGBps"`
	Wrong  int64   `json:"wrong"` // -1 when nccl-tests prints N/A
}
