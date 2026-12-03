// Package cluster decides which hosts a benchmark spans and runs commands on
// them over SSH.
//
// torus never scans the network for peers. A multi-node run happens only when
// the user names the hosts or a scheduler has already allocated them.
package cluster

import (
	"bufio"
	"context"
	"fmt"
	"os"
	"strings"
)

// Source says how the host list was determined.
type Source string

// Discovery sources, in no particular order.
const (
	SourceSingle   Source = "single"
	SourceFlag     Source = "flag"
	SourceHostfile Source = "hostfile"
	SourceMPI      Source = "mpi-hostfile"
)

// Plan is the set of hosts a run spans. Hosts[0] is the local host when the
// run is single-node; for multi-node runs the local host need not be listed.
type Plan struct {
	Hosts  []string
	Source Source
}

// MultiNode reports whether the plan spans more than one host.
func (p Plan) MultiNode() bool { return len(p.Hosts) > 1 }

// Options are the user's explicit choices.
type Options struct {
	Hosts      []string // --hosts
	Hostfile   string   // --hostfile
	SingleNode bool     // --single-node
}

// A Detector recognizes an environment that has already decided which hosts
// a job spans, such as a launcher-written MPI hostfile. Detectors are how
// torus learns where it is running; each new environment (an orchestrator,
// a cloud's instance metadata) is one more Detector.
type Detector interface {
	// Source names the environment, recorded in the submission.
	Source() Source
	// Detect returns the allocated hosts, or ok=false when this
	// environment is not present. An error means it is present but broken.
	Detect(ctx context.Context, getenv func(string) string) (hosts []string, ok bool, err error)
}

// detectors run in order; the first match wins.
var detectors = []Detector{mpiHostfile{paths: []string{"/etc/mpi/hostfile"}}}

// Discover returns the plan, in order of precedence: explicit options, then
// the first environment detector that matches, then the local host alone.
func Discover(ctx context.Context, o Options, getenv func(string) string) (Plan, error) {
	switch {
	case o.SingleNode:
		return Plan{Source: SourceSingle}, nil
	case len(o.Hosts) > 0:
		return Plan{Hosts: dedupe(o.Hosts), Source: SourceFlag}, nil
	case o.Hostfile != "":
		h, err := readHostfile(o.Hostfile)
		return Plan{Hosts: h, Source: SourceHostfile}, err
	}
	for _, d := range detectors {
		hosts, ok, err := d.Detect(ctx, getenv)
		if err != nil {
			return Plan{}, fmt.Errorf("discover %s: %w", d.Source(), err)
		}
		if ok && len(hosts) > 0 {
			return Plan{Hosts: hosts, Source: d.Source()}, nil
		}
	}
	return Plan{Source: SourceSingle}, nil
}

// mpiHostfile detects a hostfile written by an MPI launcher, for example the
// Kubeflow MPI operator, or one named by OMPI_MCA_orte_default_hostfile.
type mpiHostfile struct{ paths []string }

func (mpiHostfile) Source() Source { return SourceMPI }

func (m mpiHostfile) Detect(_ context.Context, getenv func(string) string) ([]string, bool, error) {
	paths := m.paths
	if f := getenv("OMPI_MCA_orte_default_hostfile"); f != "" {
		paths = append([]string{f}, paths...)
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		h, err := readHostfile(p)
		return h, err == nil, err
	}
	return nil, false, nil
}

// readHostfile parses OpenMPI-style hostfiles: one host per line, optional
// "slots=N" and comments.
func readHostfile(path string) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var hosts []string
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line, _, _ := strings.Cut(sc.Text(), "#")
		if fields := strings.Fields(line); len(fields) > 0 {
			hosts = append(hosts, fields[0])
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(hosts) == 0 {
		return nil, fmt.Errorf("hostfile %s lists no hosts", path)
	}
	return dedupe(hosts), nil
}

func dedupe(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, h := range in {
		h = strings.TrimSpace(h)
		if h != "" && !seen[h] {
			seen[h] = true
			out = append(out, h)
		}
	}
	return out
}
