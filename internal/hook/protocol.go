// Package hook is the build hook of nix-daemon: a decision proxy in front of `nix __build-remote` (ADR-0010,
// plans/08 §3). The protocol is in plans/spikes/s4-build-hook.md.
package hook

import (
	"encoding/base64"
	"fmt"
	"strings"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/nixwire"
)

// Setting is one setting of nix-daemon, as the daemon sends it to the hook.
type Setting struct {
	Name, Value string
}

// Try is one request of nix-daemon.
type Try struct {
	AmWilling uint64
	System    string
	DrvPath   string
	Features  []string
}

// ReadSettings reads the settings: (1, name, value)* 0.
func ReadSettings(r *nixwire.Reader) ([]Setting, error) {
	var s []Setting
	for {
		more, err := r.Uint64()
		if err != nil {
			return nil, fmt.Errorf("read settings: %w", err)
		}
		if more == 0 {
			return s, nil
		}
		name, err := r.String()
		if err != nil {
			return nil, fmt.Errorf("read settings: %w", err)
		}
		value, err := r.String()
		if err != nil {
			return nil, fmt.Errorf("read settings: %w", err)
		}
		s = append(s, Setting{name, value})
	}
}

// ReadTry reads the fields of a try message (after the word "try").
func ReadTry(r *nixwire.Reader) (Try, error) {
	var t Try
	var err error
	if t.AmWilling, err = r.Uint64(); err != nil {
		return t, err
	}
	if t.System, err = r.String(); err != nil {
		return t, err
	}
	if t.DrvPath, err = r.String(); err != nil {
		return t, err
	}
	t.Features, err = r.Strings()
	return t, err
}

// MachineLine is the entry of the worker for the setting `builders` of build-remote. maxJobs is high: the daemon of
// nixda counts the slots, so build-remote must not postpone (ADR-0010).
func MachineLine(w api.WorkerRef, sshKeyFile string) string {
	features := "-"
	if len(w.Features) > 0 {
		features = strings.Join(w.Features, ",")
	}
	hostKey := "-"
	if w.HostKey != "" {
		hostKey = base64.StdEncoding.EncodeToString([]byte(w.HostKey))
	}
	key := sshKeyFile
	if key == "" {
		key = "-"
	}
	return fmt.Sprintf("%s %s %s 1000 1 %s - %s", w.StoreURI, w.System, key, features, hostKey)
}

// BuildRemoteInput is the complete input of build-remote for one build on one worker: the settings with `builders`
// set to only this worker, the try message, then the inputs and the wanted outputs.
func BuildRemoteInput(settings []Setting, machine string, t Try, inputs, outputs []string) []byte {
	var b nixwire.Buffer
	found := false
	for _, s := range settings {
		v := s.Value
		if s.Name == "builders" {
			v = machine
			found = true
		}
		b.Uint64(1)
		b.String(s.Name)
		b.String(v)
	}
	if !found {
		b.Uint64(1)
		b.String("builders")
		b.String(machine)
	}
	b.Uint64(0)
	b.String("try")
	b.Uint64(t.AmWilling)
	b.String(t.System)
	b.String(t.DrvPath)
	b.Strings(t.Features)
	b.Strings(inputs)
	b.Strings(outputs)
	return b.B
}
