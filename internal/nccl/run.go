package nccl

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/HyperbolicLabs/torus/pkg/schema/v1alpha1"
)

// TestsRef is the nccl-tests release torus builds and reports by default.
// Pinning one version keeps results comparable across submissions.
const TestsRef = "v2.22.0"

const testsRepo = "https://github.com/NVIDIA/nccl-tests.git"

// Ops are the collectives torus runs by default.
var Ops = []string{"all_reduce", "all_gather", "reduce_scatter", "alltoall", "sendrecv"}

// Config describes a run. With more than one host, ranks are launched with
// mpirun, one process per GPU, which is how nccl-tests bootstraps across
// nodes.
type Config struct {
	BinDir   string // directory holding *_perf binaries, same path on every host
	GPUs     int    // GPUs per host
	Hosts    []string
	RshArgs  string // OpenMPI plm_rsh_args; same ssh settings torus uses
	MinBytes string
	MaxBytes string
	Iters    int
	Stdout   io.Writer // optional tee of raw output
}

// Source records where the nccl-tests binaries came from. Results from the
// pinned build are directly comparable; others are labelled as such.
type Source string

const (
	SourcePinned Source = "pinned" // TestsRef, built by torus
	SourcePath   Source = "path"   // found on $PATH
	SourceCustom Source = "custom" // --nccl-tests-dir
)

// Resolve returns a directory containing nccl-tests binaries. It prefers the
// pinned release (building it into cacheDir when a CUDA toolkit is present)
// and falls back to binaries on $PATH.
func Resolve(ctx context.Context, explicit, cacheDir string, logw io.Writer) (string, Source, error) {
	if explicit != "" {
		return explicit, SourceCustom, checkBin(explicit)
	}
	bin, err := buildPinned(ctx, cacheDir, logw)
	if err == nil {
		return bin, SourcePinned, nil
	}
	if p, perr := exec.LookPath("all_reduce_perf"); perr == nil {
		fmt.Fprintf(logw, "using nccl-tests from %s (pinned build unavailable: %v)\n", filepath.Dir(p), firstLine(err))
		return filepath.Dir(p), SourcePath, nil
	}
	return "", "", err
}

func firstLine(err error) string {
	s, _, _ := strings.Cut(err.Error(), "\n")
	return s
}

func buildPinned(ctx context.Context, cacheDir string, logw io.Writer) (string, error) {
	src := filepath.Join(cacheDir, "nccl-tests-"+TestsRef)
	bin := filepath.Join(src, "build")
	if checkBin(bin) == nil {
		return bin, nil
	}
	cuda := cudaHome()
	if cuda == "" {
		return "", errors.New("no CUDA toolkit (nvcc) found; pass --nccl-tests-dir")
	}
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		return "", err
	}
	if _, err := os.Stat(src); errors.Is(err, os.ErrNotExist) {
		fmt.Fprintf(logw, "fetching nccl-tests %s\n", TestsRef)
		if err := runCmd(ctx, logw, "", "git", "clone", "--quiet", "--depth=1", "--branch", TestsRef, testsRepo, src); err != nil {
			return "", err
		}
	}
	fmt.Fprintf(logw, "building nccl-tests %s (one time, cached in %s)\n", TestsRef, src)
	if err := runCmd(ctx, logw, src, "make", "-j", "MPI=0", "CUDA_HOME="+cuda); err != nil {
		return "", err
	}
	return bin, checkBin(bin)
}

func cudaHome() string {
	if h := os.Getenv("CUDA_HOME"); h != "" {
		return h
	}
	if p, err := exec.LookPath("nvcc"); err == nil {
		return filepath.Dir(filepath.Dir(p))
	}
	if _, err := os.Stat("/usr/local/cuda/bin/nvcc"); err == nil {
		return "/usr/local/cuda"
	}
	return ""
}

func checkBin(dir string) error {
	_, err := os.Stat(filepath.Join(dir, "all_reduce_perf"))
	return err
}

func runCmd(ctx context.Context, logw io.Writer, dir, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s %v: %w\n%s", name, args, err, tail(buf.Bytes(), 2000))
	}
	return nil
}

func tail(b []byte, n int) []byte {
	if len(b) > n {
		return b[len(b)-n:]
	}
	return b
}

// Run executes one collective and returns the parsed run.
func Run(ctx context.Context, c Config, op string) (*v1alpha1.NCCLRun, error) {
	bin := filepath.Join(c.BinDir, op+"_perf")
	nodes := max(len(c.Hosts), 1)
	gpusPerProc := c.GPUs
	if nodes > 1 {
		gpusPerProc = 1
	}
	args := []string{"-b", c.MinBytes, "-e", c.MaxBytes, "-f", "2", "-g", fmt.Sprint(gpusPerProc), "-n", fmt.Sprint(c.Iters), "-c", "1"}
	scope := v1alpha1.ScopeHost
	var cmd *exec.Cmd
	if nodes > 1 {
		scope = v1alpha1.ScopeFabric
		cmd = exec.CommandContext(ctx, "mpirun", append(MPIArgs(c.Hosts, c.GPUs, c.RshArgs, os.Environ(), os.Geteuid() == 0), append([]string{bin}, args...)...)...)
	} else {
		cmd = exec.CommandContext(ctx, bin, args...)
	}
	cmd.Env = append(os.Environ(), "NCCL_DEBUG=VERSION")
	var out bytes.Buffer
	w := io.Writer(&out)
	if c.Stdout != nil {
		w = io.MultiWriter(&out, c.Stdout)
	}
	cmd.Stdout, cmd.Stderr = w, w
	start := time.Now()
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%s_perf: %w\n%s", op, err, tail(out.Bytes(), 2000))
	}
	res, err := Parse(&out)
	if err != nil {
		return nil, fmt.Errorf("%s_perf: %w", op, err)
	}
	return &v1alpha1.NCCLRun{
		Op:           op,
		Scope:        scope,
		Args:         args,
		Ranks:        c.GPUs * nodes,
		Nodes:        nodes,
		Rows:         res.Rows,
		AvgBusBW:     res.AvgBusBW,
		PeakBusBW:    res.PeakBusBW(),
		WrongTotal:   res.WrongSum,
		DurationSec:  time.Since(start).Seconds(),
		NCCLVersion:  res.NCCLVersion,
		TestsVersion: res.TestsVersion,
	}, nil
}

// MPIArgs builds OpenMPI arguments that place one rank per GPU on each host
// and forward the NCCL and CUDA environment to remote ranks.
func MPIArgs(hosts []string, gpusPerHost int, rshArgs string, environ []string, root bool) []string {
	hostSlots := make([]string, len(hosts))
	for i, h := range hosts {
		hostSlots[i] = fmt.Sprintf("%s:%d", h, gpusPerHost)
	}
	args := []string{
		"-np", fmt.Sprint(len(hosts) * gpusPerHost),
		"-H", strings.Join(hostSlots, ","),
		"--map-by", fmt.Sprintf("ppr:%d:node", gpusPerHost),
		"--bind-to", "none",
	}
	if rshArgs != "" {
		args = append(args, "--mca", "plm_rsh_args", rshArgs)
	}
	if root {
		args = append(args, "--allow-run-as-root")
	}
	args = append(args, "-x", "NCCL_DEBUG=VERSION", "-x", "PATH", "-x", "LD_LIBRARY_PATH")
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "NCCL_") && k != "NCCL_DEBUG" || strings.HasPrefix(k, "UCX_") || k == "CUDA_HOME" {
			args = append(args, "-x", k)
		}
	}
	return args
}
