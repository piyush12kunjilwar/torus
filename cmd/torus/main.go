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
	"github.com/HyperbolicLabs/torus/internal/share"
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
  torus bench [suite] [flags]   run a benchmark suite; results stay local
                                unless you pass --submit
                                --ui      print a link that shows the result
                                          on the torus site, never uploaded
                                --submit  publish the result
                                suites: nccl (default)
                                multi-node: --hosts a,b | --hostfile f, or
                                discovered from an MPI hostfile
  torus submit RESULT.json      publish a result saved by an earlier run
  torus link RESULT.json        print a view link for a saved result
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
	case "submit":
		return submitCmd(ctx, args[1:])
	case "link":
		return linkCmd(args[1:])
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
		doSubmit   = fs.Bool("submit", false, "publish the result to the public results site")
		ui         = fs.Bool("ui", false, "print a link that shows the result on the torus site without uploading it")
		jsonOut    = fs.Bool("json", false, "print the result document to stdout")
		output     = fs.String("output", "", "write the result document to this file (default: a file under the user cache dir)")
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

	if *jsonOut {
		if err := writeJSON(os.Stdout, sub); err != nil {
			return err
		}
	}
	path := *output
	if path == "" && !*jsonOut {
		path = filepath.Join(cache, "torus", "results", started.Format("20060102T150405Z")+".json")
	}
	if path != "" {
		if err := saveJSON(path, sub); err != nil {
			return err
		}
		fmt.Fprintf(logw, "\nresult saved to %s\n", path)
	}
	if *ui {
		v, err := share.FromSubmission(sub)
		if err != nil {
			return err
		}
		link, err := share.URL(*endpoint, v)
		if err != nil {
			return err
		}
		fmt.Fprintf(logw, "\nview it (the result is inside the link and is never uploaded):\n%s\n", link)
	}
	if !*doSubmit {
		if !*jsonOut {
			fmt.Fprintf(logw, "\nnot published. To publish this result:\n  torus submit %s\n", path)
		}
		return nil
	}
	return publish(ctx, *endpoint, sub, logw)
}

// submitCmd publishes a result saved by an earlier run.
func submitCmd(ctx context.Context, args []string) error {
	endpoint, sub, err := savedResult("submit", args)
	if err != nil {
		return err
	}
	return publish(ctx, endpoint, sub, os.Stderr)
}

// linkCmd prints a view link for a result saved by an earlier run.
func linkCmd(args []string) error {
	endpoint, sub, err := savedResult("link", args)
	if err != nil {
		return err
	}
	v, err := share.FromSubmission(sub)
	if err != nil {
		return err
	}
	link, err := share.URL(endpoint, v)
	if err != nil {
		return err
	}
	fmt.Println(link)
	return nil
}

// savedResult parses "[--endpoint URL] RESULT.json" and reads the result.
func savedResult(name string, args []string) (string, *v1alpha1.Submission, error) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	endpoint := fs.String("endpoint", envOr("TORUS_ENDPOINT", defaultEndpoint), "results API endpoint")
	if err := fs.Parse(args); err != nil {
		return "", nil, err
	}
	if fs.NArg() != 1 {
		return "", nil, fmt.Errorf("usage: torus %s [--endpoint URL] RESULT.json", name)
	}
	b, err := os.ReadFile(fs.Arg(0))
	if err != nil {
		return "", nil, err
	}
	var sub v1alpha1.Submission
	if err := json.Unmarshal(b, &sub); err != nil {
		return "", nil, fmt.Errorf("%s: %w", fs.Arg(0), err)
	}
	return *endpoint, &sub, nil
}

func saveJSON(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if err := writeJSON(f, v); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func publish(ctx context.Context, endpoint string, sub *v1alpha1.Submission, logw io.Writer) error {
	resp, err := submit.Post(ctx, endpoint, os.Getenv("TORUS_TOKEN"), "torus/"+version, sub)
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
