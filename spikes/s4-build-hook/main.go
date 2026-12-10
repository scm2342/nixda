// Spike S-4 (plans/05): a build hook for nix-daemon that is a decision proxy in front of `nix __build-remote`.
//
// The hook decides (postpone, accept, decline). For an accept, it starts the normal build-remote of Nix with only the
// chosen worker in `builders`, replays the settings and the "try" message, and connects the pipes. Thus, Nix does the
// transfers itself (signatures, CA outputs, the output locks of the daemon).
//
// Usage (nix.conf): build-hook = s4-build-hook <nix binary> <worker store URI> <log file> <signing key file>
// nix-daemon appends the verbosity as the last argument.
package main

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type wire struct{ r io.Reader }

func (w wire) u64() uint64 {
	var b [8]byte
	if _, err := io.ReadFull(w.r, b[:]); err != nil {
		panic(err)
	}
	return binary.LittleEndian.Uint64(b[:])
}

func (w wire) str() string {
	n := w.u64()
	b := make([]byte, (n+7)/8*8)
	if _, err := io.ReadFull(w.r, b); err != nil {
		panic(err)
	}
	return string(b[:n])
}

func (w wire) strs() []string {
	n := w.u64()
	s := make([]string, n)
	for i := range s {
		s[i] = w.str()
	}
	return s
}

func putU64(out *[]byte, v uint64) { *out = binary.LittleEndian.AppendUint64(*out, v) }

func putStr(out *[]byte, s string) {
	putU64(out, uint64(len(s)))
	*out = append(*out, s...)
	for len(*out)%8 != 0 {
		*out = append(*out, 0)
	}
}

var (
	logf       = func(string, ...any) {}
	signingKey string
)

func main() {
	if len(os.Args) != 6 {
		fmt.Fprintln(os.Stderr, "usage: s4-build-hook <nix> <worker store URI> <log file> <signing key> <verbosity>")
		os.Exit(2)
	}
	nix, worker, logPath, verbosity := os.Args[1], os.Args[2], os.Args[3], os.Args[5]
	signingKey = os.Args[4]
	if f, err := os.OpenFile(logPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		logf = func(format string, a ...any) { fmt.Fprintf(f, "%d "+format+"\n", append([]any{os.Getpid()}, a...)...) }
	}
	in := wire{bufio.NewReader(os.Stdin)}

	// The settings of the daemon: (1, name, value)* 0.
	var names, values []string
	for in.u64() != 0 {
		names = append(names, in.str())
		values = append(values, in.str())
	}
	logf("started, %d settings", len(names))

	stateDir := "/var/lib/s4-hook"
	_ = os.MkdirAll(stateDir, 0o755)

	for {
		var msg string
		func() {
			defer func() {
				if recover() != nil {
					msg = ""
				}
			}()
			msg = in.str()
		}()
		if msg != "try" {
			logf("end of input (%q)", msg)
			return
		}
		amWilling := in.u64()
		system := in.str()
		drvPath := in.str()
		features := in.strs()
		logf("try system=%s drv=%s features=%v amWilling=%d", system, drvPath, features, amWilling)

		if system != "x86_64-linux" {
			logf("decline-permanently %s", drvPath)
			fmt.Fprint(os.Stderr, "# decline-permanently\n")
			return
		}
		// Simulate a worker that starts: the first try of each derivation gets "postpone".
		marker := filepath.Join(stateDir, filepath.Base(drvPath))
		if _, err := os.Stat(marker); err != nil {
			_ = os.WriteFile(marker, nil, 0o644)
			logf("postpone %s", drvPath)
			fmt.Fprint(os.Stderr, "# postpone\n")
			continue
		}
		os.Exit(delegate(nix, worker, verbosity, names, values, amWilling, system, drvPath, features, in.r))
	}
}

// delegate starts `nix __build-remote` with only the chosen worker and connects it to the daemon.
func delegate(nix, worker, verbosity string, names, values []string, amWilling uint64, system, drvPath string,
	features []string, rest io.Reader) int {
	machine := fmt.Sprintf("%s %s - 100 1 %s - -", worker, system, strings.Join(append([]string{"benchmark", "big-parallel", "kvm", "nixos-test"}, features...), ","))
	var buf []byte
	for i, n := range names {
		v := values[i]
		if n == "builders" {
			v = machine
		}
		putU64(&buf, 1)
		putStr(&buf, n)
		putStr(&buf, v)
	}
	putU64(&buf, 0)
	putStr(&buf, "try")
	putU64(&buf, amWilling)
	putStr(&buf, system)
	putStr(&buf, drvPath)
	putU64(&buf, uint64(len(features)))
	for _, f := range features {
		putStr(&buf, f)
	}

	cmd := exec.Command(nix, "__build-remote", verbosity)
	cmd.Args[0] = "nix"
	cmd.Stdin = io.MultiReader(strings.NewReader(string(buf)), rest)
	cmd.Stderr = os.Stderr // the "# accept" line, the JSON log messages and the errors go to the daemon
	cmd.Stdout = os.Stderr
	// fd 4: the log of the builder; fd 5: its read side (build-remote reads SSH errors from it).
	cmd.ExtraFiles = []*os.File{nil, os.NewFile(4, "builder-out"), os.NewFile(5, "builder-out-read")}
	logf("accept %s on %s (delegated to build-remote)", drvPath, worker)
	if err := cmd.Run(); err != nil {
		logf("build-remote for %s failed: %v", drvPath, err)
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		return 1
	}
	// build-remote copies the outputs without a signature (secret-key-files signs only local builds): sign them.
	outs, err := exec.Command(nix+"-store", "--query", "--outputs", drvPath).Output()
	if err != nil {
		logf("query outputs of %s: %v", drvPath, err)
		return 1
	}
	args := append([]string{"--extra-experimental-features", "nix-command", "store", "sign", "--key-file", signingKey},
		strings.Fields(string(outs))...)
	if out, err := exec.Command(nix, args...).CombinedOutput(); err != nil {
		logf("sign outputs of %s: %v: %s", drvPath, err, out)
		return 1
	}
	logf("done %s (outputs signed)", drvPath)
	return 0
}
