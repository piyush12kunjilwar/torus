// Command torus benchmarks GPU hosts and fabrics and publishes the results.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/HyperbolicLabs/torus/internal/bench"
	"github.com/HyperbolicLabs/torus/internal/cluster"
	"github.com/HyperbolicLabs/torus/internal/collect"
	"github.com/HyperbolicLabs/torus/internal/nccl"
	"github.com/HyperbolicLabs/torus/internal/submit"
	"github.com/HyperbolicLabs/torus/pkg/schema/v1alpha1"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

// defaultEndpoint is the Hyperbolic-hosted results API. Self-hosters override
// it with --endpoint or TORUS_ENDPOINT.
const defaultEndpoint = "https://torus.hyperbolic.ai/v1/submissions"

const usage = `torus benchmarks GPU hosts and fabrics and shares the results.

Usage:
  torus bench [suite] [flags]   run a benchmark suite and submit results
                                suites: nccl (default)
                                multi-node: --hosts a,b | --hostfile f, or
                                discovered from an MPI hostfile
  torus inventory               print the host inventory as JSON
  torus version                 print the version

Run "torus bench nccl -h" for flags.
`

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := dispatch(ctx, os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "torus:", err)
		os.Exit(1)
	}
}

func dispatch(ctx context.Context, args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return errors.New("missing command")
	}
	switch args[0] {
	case "bench":
		return benchCmd(ctx, args[1:])
	case "inventory":
		fs := flag.NewFlagSet("inventory", flag.ContinueOnError)
		noCPU := fs.Bool("no-cpu", false, "omit CPU model")
		noMem := fs.Bool("no-memory", false, "omit memory size")
		if err := fs.Parse(args[1:]); err != nil {
			return err
		}
		h, env, err := collect.Host(ctx, collect.Options{IncludeCPU: !*noCPU, IncludeMemory: !*noMem})
		if err != nil {
			return err
		}
		return writeJSON(os.Stdout, map[string]any{"host": h, "environment": env})
	case "version":
		fmt.Printf("torus %s (nccl-tests %s, %s/%s)\n", version, nccl.TestsRef, runtime.GOOS, runtime.GOARCH)
		return nil
	case "-h", "--help", "help":
		fmt.Print(usage)
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

// benchCmd dispatches to a benchmark suite. With no suite named, it runs the
// default suite so that "torus bench" alone does something useful.
func benchCmd(ctx context.Context, args []string) error {
	suite := "nccl"
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		suite, args = args[0], args[1:]
	}
	switch suite {
	case "nccl":
		return benchNCCL(ctx, args)
	default:
		return fmt.Errorf("unknown suite %q (available: nccl)", suite)
	}
}

func benchNCCL(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("bench nccl", flag.ContinueOnError)
	var (
		dryRun     = fs.Bool("dry-run", false, "run benchmarks but do not submit; print the payload")
		output     = fs.String("output", "", "also write the payload to this file")
		endpoint   = fs.String("endpoint", envOr("TORUS_ENDPOINT", defaultEndpoint), "results API endpoint")
		ops        = fs.String("ops", strings.Join(nccl.Ops, ","), "comma-separated collectives to run")
		minBytes   = fs.String("min-bytes", "8", "smallest message size")
		maxBytes   = fs.String("max-bytes", "8G", "largest message size")
		iters      = fs.Int("iters", 20, "iterations per message size")
		testsDir   = fs.String("nccl-tests-dir", "", "use prebuilt nccl-tests binaries from this directory")
		noCPU      = fs.Bool("no-cpu", false, "omit CPU model from the submission")
		noMem      = fs.Bool("no-memory", false, "omit memory size from the submission")
		labels     = fs.String("label", "", "comma-separated key=value labels, e.g. provider=acme")
		hosts      = fs.String("hosts", "", "comma-separated hosts for a multi-node run (reached over ssh)")
		hostfile   = fs.String("hostfile", "", "OpenMPI-style hostfile for a multi-node run")
		singleNode = fs.Bool("single-node", false, "ignore any scheduler allocation and benchmark this host only")
		baseline   = fs.Bool("baseline", true, "multi-node: also run intra-node all_reduce on each host")
		sshUser    = fs.String("ssh-user", "", "multi-node: ssh user (default: from ~/.ssh/config)")
		sshPort    = fs.Int("ssh-port", 0, "multi-node: ssh port (default: from ~/.ssh/config)")
		sshKey     = fs.String("ssh-identity", "", "multi-node: ssh private key file, used like ssh -i (in addition to ~/.ssh/config and the agent)")
		verbose    = fs.Bool("v", false, "stream raw nccl-tests output")
	)
	if err := fs.Parse(args); err != nil {
		return err
	}
	logw := os.Stderr
	started := time.Now().UTC()

	sshCfg := cluster.SSH{User: *sshUser, Port: *sshPort, Identity: *sshKey}
	if err := sshCfg.Validate(); err != nil {
		return err
	}
	plan, err := cluster.Discover(ctx, cluster.Options{
		Hosts:      splitList(*hosts),
		Hostfile:   *hostfile,
		SingleNode: *singleNode,
	}, os.Getenv)
	if err != nil {
		return err
	}
	cache, err := os.UserCacheDir()
	if err != nil {
		cache = os.TempDir()
	}
	sub, err := bench.NCCL(ctx, bench.NCCLOptions{
		Plan:      plan,
		Ops:       splitList(*ops),
		MinBytes:  *minBytes,
		MaxBytes:  *maxBytes,
		Iters:     *iters,
		TestsDir:  *testsDir,
		CacheDir:  filepath.Join(cache, "torus"),
		Collect:   collect.Options{IncludeCPU: !*noCPU, IncludeMemory: !*noMem},
		Baseline:  *baseline,
		Verbose:   *verbose,
		Log:       logw,
		RemoteBin: "/tmp/torus-" + version,
		SSH:       sshCfg,
	})
	if err != nil {
		return err
	}
	sub.APIVersion = v1alpha1.APIVersion
	sub.Kind = v1alpha1.KindNCCLResult
	sub.Metadata = v1alpha1.Metadata{
		ClientVersion: version,
		StartedAt:     started,
		FinishedAt:    time.Now().UTC(),
		Labels:        parseLabels(*labels),
	}

	if *output != "" {
		f, err := os.Create(*output)
		if err != nil {
			return err
		}
		defer f.Close()
		if err := writeJSON(f, sub); err != nil {
			return err
		}
	}
	if *dryRun {
		fmt.Fprintln(logw, "dry run: not submitting; payload follows")
		return writeJSON(os.Stdout, sub)
	}
	resp, err := submit.Post(ctx, *endpoint, os.Getenv("TORUS_TOKEN"), "torus/"+version, sub)
	if err != nil {
		return err
	}
	fmt.Fprintf(logw, "submitted (%s): %s\n", resp.Status, resp.URL)
	if resp.ManageToken != "" {
		if dir, err := os.UserConfigDir(); err == nil {
			path, err := submit.SaveReceipt(filepath.Join(dir, "torus"), submit.Receipt{
				ID: resp.ID, URL: resp.URL, ManageToken: resp.ManageToken, SubmittedAt: time.Now().UTC(),
			})
			if err == nil {
				fmt.Fprintf(logw, "manage token saved to %s (needed to delete this result)\n", path)
			}
		}
	}
	return nil
}

func splitList(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}

func writeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func parseLabels(s string) map[string]string {
	if s == "" {
		return nil
	}
	m := map[string]string{}
	for _, kv := range strings.Split(s, ",") {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	return m
}
