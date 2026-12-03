// Package bench orchestrates benchmark suites across one or more hosts.
package bench

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/HyperbolicLabs/torus/internal/cluster"
	"github.com/HyperbolicLabs/torus/internal/collect"
	"github.com/HyperbolicLabs/torus/internal/identity"
	"github.com/HyperbolicLabs/torus/internal/nccl"
	"github.com/HyperbolicLabs/torus/pkg/schema/v1alpha1"
)

// NCCLOptions configures an NCCL benchmark.
type NCCLOptions struct {
	Plan      cluster.Plan
	Ops       []string
	MinBytes  string
	MaxBytes  string
	Iters     int
	TestsDir  string
	CacheDir  string
	Collect   collect.Options
	Baseline  bool // multi-node only: also run intra-node all_reduce per host
	Verbose   bool
	Log       io.Writer
	RemoteBin string      // where to install torus on remote hosts
	SSH       cluster.SSH // how to reach other hosts
}

// NCCL runs the suite and returns an unsigned submission (without metadata).
func NCCL(ctx context.Context, o NCCLOptions) (*v1alpha1.Submission, error) {
	if o.Plan.MultiNode() {
		return ncclMulti(ctx, o)
	}
	return ncclSingle(ctx, o)
}

func ncclSingle(ctx context.Context, o NCCLOptions) (*v1alpha1.Submission, error) {
	host, env, err := collect.Host(ctx, o.Collect)
	if err != nil {
		return nil, fmt.Errorf("collect inventory: %w", err)
	}
	if len(host.GPUs) == 0 {
		return nil, errors.New("no NVIDIA GPUs found")
	}
	fmt.Fprintf(o.Log, "host %s: %d× %s, driver %s, CUDA %s\n",
		Short(host.Digest), len(host.GPUs), host.GPUs[0].SKU, env.Driver, env.CUDA)

	bin, source, err := nccl.Resolve(ctx, o.TestsDir, o.CacheDir, o.Log)
	if err != nil {
		return nil, err
	}
	env.NCCLTestsSource = string(source)
	sub := &v1alpha1.Submission{Hosts: []v1alpha1.Host{*host}}
	cfg := o.config(bin, len(host.GPUs), nil)
	if err := runOps(ctx, o, cfg, env, sub); err != nil {
		return nil, err
	}
	sub.Env = *env
	return sub, nil
}

func ncclMulti(ctx context.Context, o NCCLOptions) (*v1alpha1.Submission, error) {
	hosts := o.Plan.Hosts
	fmt.Fprintf(o.Log, "multi-node: %d hosts from %s: %s\n", len(hosts), o.Plan.Source, strings.Join(hosts, ", "))

	// The nccl-tests binaries must be MPI-enabled and at the same path on
	// every host; resolve them locally and verify remotely.
	bin, source, err := nccl.Resolve(ctx, o.TestsDir, o.CacheDir, o.Log)
	if err != nil {
		return nil, err
	}
	self, err := os.Executable()
	if err != nil {
		return nil, err
	}

	type remote struct {
		host v1alpha1.Host
		env  v1alpha1.Env
	}
	inv := make([]remote, len(hosts))
	err = parallel(hosts, func(i int, h string) error {
		// Check connectivity with ssh first: it reports host key and
		// authentication problems clearly, where scp does not.
		if _, err := o.SSH.Run(ctx, h, "true"); err != nil {
			return err
		}
		if _, err := o.SSH.Run(ctx, h, "test -x "+shellQuote(filepath.Join(bin, "all_reduce_perf"))); err != nil {
			return fmt.Errorf("%s: nccl-tests not found at %s", h, bin)
		}
		if err := o.SSH.Copy(ctx, self, h, o.RemoteBin); err != nil {
			return err
		}
		out, err := o.SSH.Run(ctx, h, o.RemoteBin+" inventory"+collectFlags(o.Collect))
		if err != nil {
			return err
		}
		var r struct {
			Host v1alpha1.Host `json:"host"`
			Env  v1alpha1.Env  `json:"environment"`
		}
		if err := json.Unmarshal(out, &r); err != nil {
			return fmt.Errorf("%s: inventory: %w", h, err)
		}
		inv[i] = remote{r.Host, r.Env}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sub := &v1alpha1.Submission{}
	digests := make([]string, len(inv))
	for i, r := range inv {
		if err := compatible(inv[0].host, inv[0].env, r.host, r.env); err != nil {
			return nil, fmt.Errorf("%s: %w", hosts[i], err)
		}
		sub.Hosts = append(sub.Hosts, r.host)
		digests[i] = r.host.Digest
		fmt.Fprintf(o.Log, "  %-28s %s  %d× %s\n", hosts[i], Short(r.host.Digest), len(r.host.GPUs), r.host.GPUs[0].SKU)
	}
	sub.Fabric = &v1alpha1.Fabric{
		Digest:    identity.Compose("fabric", digests),
		Nodes:     len(hosts),
		Discovery: string(o.Plan.Source),
	}
	env := inv[0].env
	env.NCCLTestsSource = string(source)
	gpus := len(inv[0].host.GPUs)
	fmt.Fprintf(o.Log, "fabric %s: %d ranks\n", Short(sub.Fabric.Digest), gpus*len(hosts))

	if o.Baseline {
		// Intra-node baselines separate a slow fabric from a slow host.
		fmt.Fprintf(o.Log, "baseline all_reduce on each host\n")
		base := make([]*v1alpha1.NCCLRun, len(hosts))
		err := parallel(hosts, func(i int, h string) error {
			cmd := fmt.Sprintf("%s bench nccl --single-node --dry-run --ops all_reduce --nccl-tests-dir %s --min-bytes %s --max-bytes %s --iters %d%s 2>/dev/null",
				o.RemoteBin, shellQuote(bin), shellQuote(o.MinBytes), shellQuote(o.MaxBytes), o.Iters, collectFlags(o.Collect))
			out, err := o.SSH.Run(ctx, h, cmd)
			if err != nil {
				return err
			}
			var s v1alpha1.Submission
			if err := json.Unmarshal(out, &s); err != nil || len(s.Runs) == 0 {
				return fmt.Errorf("%s: baseline: unexpected output", h)
			}
			r := s.Runs[0]
			r.HostDigest = inv[i].host.Digest
			base[i] = &r
			return nil
		})
		if err != nil {
			return nil, err
		}
		for i, r := range base {
			fmt.Fprintf(o.Log, "  %-28s all_reduce peak busbw %7.1f GB/s\n", hosts[i], r.PeakBusBW)
			sub.Runs = append(sub.Runs, *r)
		}
	}

	cfg := o.config(bin, gpus, hosts)
	if err := runOps(ctx, o, cfg, &env, sub); err != nil {
		return nil, err
	}
	sub.Env = env
	return sub, nil
}

func (o NCCLOptions) config(bin string, gpus int, hosts []string) nccl.Config {
	c := nccl.Config{BinDir: bin, GPUs: gpus, Hosts: hosts, MinBytes: o.MinBytes, MaxBytes: o.MaxBytes, Iters: o.Iters}
	if len(hosts) > 1 {
		c.RshArgs = o.SSH.MPIRshArgs()
	}
	if o.Verbose {
		c.Stdout = o.Log
	}
	return c
}

func runOps(ctx context.Context, o NCCLOptions, cfg nccl.Config, env *v1alpha1.Env, sub *v1alpha1.Submission) error {
	for _, op := range o.Ops {
		fmt.Fprintf(o.Log, "running %-15s ", op)
		r, err := nccl.Run(ctx, cfg, op)
		if err != nil {
			fmt.Fprintln(o.Log, "failed")
			return err
		}
		fmt.Fprintf(o.Log, "peak busbw %7.1f GB/s  avg %7.1f GB/s  (%.0fs)\n", r.PeakBusBW, r.AvgBusBW, r.DurationSec)
		if env.NCCLVersion == "" {
			env.NCCLVersion = r.NCCLVersion
		}
		if env.NCCLTestsVersion == "" {
			env.NCCLTestsVersion = r.TestsVersion
		}
		sub.Runs = append(sub.Runs, *r)
	}
	return nil
}

// compatible rejects mixed fleets, whose results would not be comparable.
func compatible(h0 v1alpha1.Host, e0 v1alpha1.Env, h v1alpha1.Host, e v1alpha1.Env) error {
	switch {
	case len(h.GPUs) == 0:
		return errors.New("no GPUs")
	case len(h.GPUs) != len(h0.GPUs):
		return fmt.Errorf("has %d GPUs, first host has %d", len(h.GPUs), len(h0.GPUs))
	case h.GPUs[0].SKU != h0.GPUs[0].SKU:
		return fmt.Errorf("SKU %s differs from %s", h.GPUs[0].SKU, h0.GPUs[0].SKU)
	case e.Driver != e0.Driver:
		return fmt.Errorf("driver %s differs from %s", e.Driver, e0.Driver)
	}
	return nil
}

func collectFlags(c collect.Options) string {
	var s string
	if !c.IncludeCPU {
		s += " --no-cpu"
	}
	if !c.IncludeMemory {
		s += " --no-memory"
	}
	return s
}

func parallel(hosts []string, f func(int, string) error) error {
	var wg sync.WaitGroup
	errs := make([]error, len(hosts))
	for i, h := range hosts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = f(i, h)
		}()
	}
	wg.Wait()
	return errors.Join(errs...)
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// Short abbreviates a digest for display.
func Short(d string) string {
	if i := strings.IndexByte(d, ':'); i >= 0 && len(d) > i+13 {
		return d[:i+13]
	}
	return d
}
