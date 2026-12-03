package cluster

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// SSH holds connection settings for reaching other hosts. Anything left
// empty falls back to the user's own ssh configuration (~/.ssh/config,
// ssh-agent), so most users never set these. Host key checking is never
// weakened: an unknown host fails with a hint instead.
//
// Settings are expressed as -o options so ssh, scp and mpirun's own ssh
// launcher all see exactly the same configuration.
type SSH struct {
	User     string // --ssh-user
	Port     int    // --ssh-port
	Identity string // --ssh-identity, a private key file; like ssh -i it adds to, not replaces, configured identities
}

// Validate rejects settings that cannot be passed through mpirun, which
// splits its ssh arguments on whitespace.
func (s SSH) Validate() error {
	if strings.ContainsAny(s.Identity, " \t\n") || strings.ContainsAny(s.User, " \t\n") {
		return fmt.Errorf("ssh identity and user must not contain whitespace")
	}
	if s.Port < 0 || s.Port > 65535 {
		return fmt.Errorf("invalid ssh port %d", s.Port)
	}
	return nil
}

// Options returns the -o arguments for ssh and scp.
func (s SSH) Options() []string {
	opts := []string{"-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "-o", "LogLevel=ERROR"}
	if s.User != "" {
		opts = append(opts, "-o", "User="+s.User)
	}
	if s.Port != 0 {
		opts = append(opts, "-o", "Port="+strconv.Itoa(s.Port))
	}
	if s.Identity != "" {
		opts = append(opts, "-o", "IdentityFile="+s.Identity, "-o", "IdentitiesOnly=yes")
	}
	return opts
}

// MPIRshArgs returns the value for OpenMPI's plm_rsh_args, so mpirun reaches
// the hosts the same way torus does.
func (s SSH) MPIRshArgs() string { return strings.Join(s.Options(), " ") }

// Run executes cmd on host and returns its stdout.
func (s SSH) Run(ctx context.Context, host, cmd string) ([]byte, error) {
	args := append(s.Options(), host, cmd)
	c := exec.CommandContext(ctx, "ssh", args...)
	var stderr bytes.Buffer
	c.Stderr = &stderr
	out, err := c.Output()
	if err != nil {
		return nil, sshError(host, err, stderr.Bytes())
	}
	return out, nil
}

// Copy copies a local file to path on host.
func (s SSH) Copy(ctx context.Context, local, host, path string) error {
	args := append(append([]string{"-q"}, s.Options()...), local, host+":"+path)
	if out, err := exec.CommandContext(ctx, "scp", args...).CombinedOutput(); err != nil {
		return sshError(host, err, out)
	}
	return nil
}

func sshError(host string, err error, stderr []byte) error {
	msg := string(bytes.TrimSpace(stderr))
	switch {
	case strings.Contains(msg, "Host key verification failed"):
		return fmt.Errorf("%s: unknown or changed host key; connect once with ssh to verify it, or add it with ssh-keyscan", host)
	case strings.Contains(msg, "Permission denied"):
		return fmt.Errorf("%s: ssh authentication failed; set --ssh-identity/--ssh-user or configure ~/.ssh/config: %s", host, msg)
	}
	return fmt.Errorf("%s: %w: %s", host, err, msg)
}
