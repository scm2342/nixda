package sshkey

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEd25519(t *testing.T) {
	k, err := Ed25519("w-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(k.Private), "-----BEGIN OPENSSH PRIVATE KEY-----\n") {
		t.Fatalf("private key: %q", k.Private)
	}
	if !strings.HasPrefix(k.Public, "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5") || !strings.HasSuffix(k.Public, " w-1") {
		t.Fatalf("public key: %q", k.Public)
	}
	pub, err := PublicOf(k.Private)
	if err != nil {
		t.Fatal(err)
	}
	if want := strings.TrimSuffix(k.Public, " w-1"); pub != want {
		t.Fatalf("PublicOf = %q, want %q", pub, want)
	}
	// OpenSSH itself must accept the key (when ssh-keygen is present).
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("no ssh-keygen")
	}
	f := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(f, k.Private, 0o600); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(keygen, "-y", "-f", f).CombinedOutput()
	if err != nil {
		t.Fatalf("ssh-keygen -y: %v: %s", err, out)
	}
	if got := strings.TrimSpace(string(out)); got != pub && got != k.Public {
		t.Fatalf("ssh-keygen -y = %q, want %q", got, k.Public)
	}
}

func TestPublicOfRejectsGarbage(t *testing.T) {
	for _, in := range []string{"", "nonsense", "-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----\n"} {
		if _, err := PublicOf([]byte(in)); err == nil {
			t.Errorf("PublicOf(%q): no error", in)
		}
	}
}
