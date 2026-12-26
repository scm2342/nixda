// Package bootdata is the data that the coordinator gives to a new cloud worker (plans/04 §4): on AWS, the user data
// of the instance. The worker reads it at boot (nixda worker boot).
package bootdata

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/scm2342/nixda/internal/config"
)

// Version is the version of the format.
const Version = 1

// MaxSize is the limit of the encoded data: EC2 permits 16 KiB of user data.
const MaxSize = 16 * 1024

// Data is the boot data of one worker.
type Data struct {
	Version  int    `json:"version"`
	WorkerID string `json:"workerId"`
	// HostKey is the private SSH host key of the worker (OpenSSH format). The coordinator knows the public key
	// before the first connection, so it does not need "trust on first use".
	HostKey string `json:"hostKey"`
	// AuthorizedKey is the public key of the coordinator (the only key that sshd of the worker accepts).
	AuthorizedKey   string          `json:"authorizedKey"`
	MaxJobs         int             `json:"maxJobs"`
	Cores           int             `json:"cores"` // 0: all cores
	HeartbeatMaxAge config.Duration `json:"heartbeatMaxAge"`
	// HardDeadline is the maximum lifetime plus one hour: then the worker shuts down, also with a heartbeat.
	HardDeadline time.Time `json:"hardDeadline"`
	// Substituters and TrustedPublicKeys: the binary cache in the region (plans/13 §2.2). The worker adds them to the
	// settings of nix-daemon. A worker image older than these fields refuses boot data with them.
	Substituters      []string `json:"substituters,omitempty"`
	TrustedPublicKeys []string `json:"trustedPublicKeys,omitempty"`
}

// Check returns an error for incomplete data.
func (d *Data) Check() error {
	var errs []error
	if d.Version != Version {
		errs = append(errs, fmt.Errorf("version %d, expected %d", d.Version, Version))
	}
	if d.WorkerID == "" {
		errs = append(errs, errors.New("workerId is empty"))
	}
	if !strings.Contains(d.HostKey, "OPENSSH PRIVATE KEY") {
		errs = append(errs, errors.New("hostKey is not an OpenSSH private key"))
	}
	if !strings.HasPrefix(d.AuthorizedKey, "ssh-") || strings.ContainsAny(strings.TrimSpace(d.AuthorizedKey), "\n\r") {
		errs = append(errs, errors.New("authorizedKey is not one SSH public key"))
	}
	if d.MaxJobs < 1 {
		errs = append(errs, errors.New("maxJobs must be at least 1"))
	}
	if d.Cores < 0 {
		errs = append(errs, errors.New("cores must not be negative"))
	}
	if d.HeartbeatMaxAge <= 0 {
		errs = append(errs, errors.New("heartbeatMaxAge must be positive"))
	}
	if d.HardDeadline.IsZero() {
		errs = append(errs, errors.New("hardDeadline is empty"))
	}
	for _, s := range d.Substituters {
		if !(strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "http://")) || !isWord(s) {
			errs = append(errs, fmt.Errorf("substituter %q is not an HTTP URL", s))
		}
	}
	for _, k := range d.TrustedPublicKeys {
		if name, _, ok := strings.Cut(k, ":"); !ok || name == "" || !isWord(k) {
			errs = append(errs, fmt.Errorf("trusted public key %q is not <name>:<key>", k))
		}
	}
	return errors.Join(errs...)
}

// isWord: the value goes into nix.conf as one word: no space, no control character, no comment.
func isWord(s string) bool {
	return s != "" && !strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f || r == '#' })
}

// Encode checks the data and returns the JSON document.
func (d *Data) Encode() ([]byte, error) {
	if err := d.Check(); err != nil {
		return nil, err
	}
	b, err := json.Marshal(d)
	if err != nil {
		return nil, err
	}
	if len(b) > MaxSize {
		return nil, fmt.Errorf("boot data has %d bytes, the limit is %d", len(b), MaxSize)
	}
	return b, nil
}

// Decode reads and checks the data. Unknown fields are an error: a newer coordinator must not give data that this
// worker ignores without a notice.
func Decode(b []byte) (*Data, error) {
	if len(b) > MaxSize {
		return nil, fmt.Errorf("boot data has %d bytes, the limit is %d", len(b), MaxSize)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	var d Data
	if err := dec.Decode(&d); err != nil {
		return nil, fmt.Errorf("boot data: %w", err)
	}
	if err := d.Check(); err != nil {
		return nil, fmt.Errorf("boot data: %w", err)
	}
	return &d, nil
}
