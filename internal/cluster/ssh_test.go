package cluster

import (
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSSHOptions(t *testing.T) {
	s := SSH{User: "ubuntu", Port: 2222, Identity: "/home/me/.ssh/id_cluster"}
	opts := s.Options()
	for _, want := range []string{"BatchMode=yes", "User=ubuntu", "Port=2222", "IdentityFile=/home/me/.ssh/id_cluster", "IdentitiesOnly=yes"} {
		if !slices.Contains(opts, want) {
			t.Errorf("options %v missing %q", opts, want)
		}
	}
	if slices.ContainsFunc(opts, func(o string) bool { return strings.Contains(o, "StrictHostKeyChecking") }) {
		t.Error("host key checking must not be weakened")
	}
	if got := (SSH{}).Options(); slices.Contains(got, "IdentitiesOnly=yes") {
		t.Errorf("empty settings must defer to ssh config, got %v", got)
	}
}

func TestSSHValidate(t *testing.T) {
	if err := (SSH{Identity: "/path with space/key"}).Validate(); err == nil {
		t.Error("whitespace in identity must be rejected (mpirun splits plm_rsh_args)")
	}
	if err := (SSH{Port: 70000}).Validate(); err == nil {
		t.Error("bad port must be rejected")
	}
}

func TestSSHErrorHints(t *testing.T) {
	err := sshError("h", errors.New("exit 255"), []byte("Host key verification failed."))
	if !strings.Contains(err.Error(), "ssh-keyscan") {
		t.Errorf("missing host key hint: %v", err)
	}
}
