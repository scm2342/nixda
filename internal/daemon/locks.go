package daemon

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"syscall"
)

// A local lease ends when nix-daemon releases the output locks of the derivation (plans/12 §2.2). nix-daemon locks
// the file "<output path>.lock" with flock, or "<drv path>.<output>.lock" for an output without a known path
// (floating content-addressed). nixda sees the locks without root: stat gives the inode of the lock file, and
// /proc/locks has the inodes of all held locks.

// LockWatcher tells if a process holds one of the lock files.
type LockWatcher interface {
	Held(files []string) bool
}

// ProcLocks is the LockWatcher of the host: it reads the file /proc/locks.
type ProcLocks string

// Held implements LockWatcher. When nixda cannot read the locks, the answer is false: the lease ends after the
// grace time, and nixda counts too few builds on the host, not too many.
func (p ProcLocks) Held(files []string) bool {
	if len(files) == 0 {
		return false
	}
	b, err := os.ReadFile(string(p))
	if err != nil {
		return false
	}
	held := lockedInodes(b)
	for _, f := range files {
		var st syscall.Stat_t
		if syscall.Stat(f, &st) == nil && held[st.Ino] {
			return true
		}
	}
	return false
}

// lockedInodes returns the inodes of the held locks in the text of /proc/locks. A line is for example
// "1: FLOCK  ADVISORY  WRITE 1234 00:1f:5678 0 EOF"; a line with "->" is a process that waits for a lock. The device
// is not compared: on btrfs, stat gives another device number than the kernel in /proc/locks.
func lockedInodes(b []byte) map[uint64]bool {
	m := map[uint64]bool{}
	sc := bufio.NewScanner(bytes.NewReader(b))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) < 6 || f[1] == "->" {
			continue
		}
		parts := strings.Split(f[5], ":")
		if len(parts) != 3 {
			continue
		}
		if ino, err := strconv.ParseUint(parts[2], 10, 64); err == nil {
			m[ino] = true
		}
	}
	return m
}

// LockFiles returns the lock files of the outputs of a derivation: it reads the outputs from the .drv file.
func LockFiles(drvPath string) ([]string, error) {
	b, err := os.ReadFile(drvPath)
	if err != nil {
		return nil, err
	}
	outs, err := drvOutputs(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", drvPath, err)
	}
	files := make([]string, 0, len(outs))
	for _, o := range outs {
		if o.path != "" {
			files = append(files, o.path+".lock")
		} else {
			files = append(files, drvPath+"."+o.name+".lock")
		}
	}
	return files, nil
}

type drvOutput struct{ name, path string }

var errDrvFormat = errors.New("not a derivation in the ATerm format (Derive)")

// drvOutputs reads the first list of a derivation in the ATerm format:
// Derive([("out","/nix/store/…-name","",""),…],…).
func drvOutputs(b []byte) ([]drvOutput, error) {
	r := &aterm{b: b}
	if !r.lit("Derive([") {
		return nil, errDrvFormat
	}
	var outs []drvOutput
	if r.lit("]") {
		return outs, nil
	}
	for {
		var fields [4]string
		if !r.lit("(") {
			return nil, errDrvFormat
		}
		for i := range fields {
			if i > 0 && !r.lit(",") {
				return nil, errDrvFormat
			}
			s, ok := r.str()
			if !ok {
				return nil, errDrvFormat
			}
			fields[i] = s
		}
		if !r.lit(")") {
			return nil, errDrvFormat
		}
		outs = append(outs, drvOutput{name: fields[0], path: fields[1]})
		if r.lit("]") {
			return outs, nil
		}
		if !r.lit(",") {
			return nil, errDrvFormat
		}
	}
}

type aterm struct {
	b []byte
	i int
}

func (a *aterm) lit(s string) bool {
	if bytes.HasPrefix(a.b[a.i:], []byte(s)) {
		a.i += len(s)
		return true
	}
	return false
}

// str reads a string with the escapes of Nix (\" \\ \n \r \t).
func (a *aterm) str() (string, bool) {
	if !a.lit(`"`) {
		return "", false
	}
	var sb strings.Builder
	for a.i < len(a.b) {
		c := a.b[a.i]
		a.i++
		switch c {
		case '"':
			return sb.String(), true
		case '\\':
			if a.i >= len(a.b) {
				return "", false
			}
			e := a.b[a.i]
			a.i++
			switch e {
			case 'n':
				sb.WriteByte('\n')
			case 'r':
				sb.WriteByte('\r')
			case 't':
				sb.WriteByte('\t')
			default:
				sb.WriteByte(e)
			}
		default:
			sb.WriteByte(c)
		}
	}
	return "", false
}
