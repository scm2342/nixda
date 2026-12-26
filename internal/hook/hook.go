package hook

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/nixwire"
)

// Daemon is the part of the API that the hook uses.
type Daemon interface {
	Acquire(ctx context.Context, req api.AcquireRequest) (api.AcquireResponse, error)
	Renew(ctx context.Context, lease string, r api.RenewRequest) error
	Release(ctx context.Context, lease string, req api.ReleaseRequest) (api.ReleaseResponse, error)
}

// Runner runs build-remote with the given input. It must not send the reply of build-remote ("# accept" and the
// machine) to the daemon; all other output goes to stderr. accepted is false when build-remote did not accept.
type Runner interface {
	Run(ctx context.Context, input []byte, stderr io.Writer) (accepted bool, exitCode int, err error)
}

// Signer signs the outputs of a derivation.
type Signer interface {
	Sign(ctx context.Context, drvPath string) error
}

// Hook is one process of the build hook.
type Hook struct {
	Daemon Daemon
	Runner Runner
	Signer Signer
	// Cache: the binary cache in the region (plans/13 §2.3); nil: no cache.
	Cache      Cache
	SSHKeyFile string
	// MaxAttempts is the maximum number of builds of one derivation (default 3).
	MaxAttempts int
	// RetryWait is the wait between two acquire requests for a moved build (default 5 s).
	RetryWait time.Duration
	// MaxRetryTime is the maximum wait for a new slot for a moved build (default 30 minutes).
	MaxRetryTime time.Duration
	// RenewInterval is the interval of the lease renewals (default 30 s).
	RenewInterval time.Duration
	// LocalBuilds: nix-daemon of the coordinator builds a declined build itself (max-jobs > 0; plans/10 §2.1). A
	// decline is then normal, and the builds do not wait for a daemon that is not available.
	LocalBuilds bool
	Sleep       func(time.Duration)

	daemonDown bool
	// postponed is the last reason of a postpone that the user saw (a cost guard; plans/09 §2.4).
	postponed string
}

func (h *Hook) defaults() {
	if h.MaxAttempts == 0 {
		h.MaxAttempts = 3
	}
	if h.RetryWait == 0 {
		h.RetryWait = 5 * time.Second
	}
	if h.MaxRetryTime == 0 {
		h.MaxRetryTime = 30 * time.Minute
	}
	if h.RenewInterval == 0 {
		h.RenewInterval = 30 * time.Second
	}
	if h.Sleep == nil {
		h.Sleep = time.Sleep
	}
}

// Run speaks the hook protocol on stdin and stderr. It returns the exit code of the process.
func (h *Hook) Run(ctx context.Context, stdin io.Reader, stderr io.Writer) int {
	h.defaults()
	r := nixwire.NewReader(bufio.NewReader(stdin))
	settings, err := ReadSettings(r)
	if err != nil {
		fmt.Fprintf(stderr, "nixda build-hook: %v\n", err)
		return 1
	}
	for {
		word, err := r.String()
		if err != nil || word != "try" {
			// EOF or another word: nix-daemon does not need the hook any more.
			return 0
		}
		t, err := ReadTry(r)
		if err != nil {
			fmt.Fprintf(stderr, "nixda build-hook: read try: %v\n", err)
			return 1
		}
		resp, err := h.Daemon.Acquire(ctx, api.AcquireRequest{DrvPath: t.DrvPath, System: t.System,
			Features: t.Features, Attempt: 1, AmWilling: t.AmWilling != 0})
		if err != nil && h.LocalBuilds {
			// The host builds itself (plans/10 §2.1).
			if !h.daemonDown {
				fmt.Fprintf(stderr, "nixda: the nixda daemon is not available (%v); the builds run on this host\n", err)
				h.daemonDown = true
			}
			fmt.Fprint(stderr, "# decline\n")
			continue
		}
		if err != nil {
			// The builds wait, they do not fail (plans/08 §3). Tell the user once.
			if !h.daemonDown {
				fmt.Fprintf(stderr, "nixda: the nixda daemon is not available (%v); the builds wait\n", err)
				h.daemonDown = true
			}
			fmt.Fprint(stderr, "# postpone\n")
			continue
		}
		h.daemonDown = false
		switch resp.Decision {
		case api.Postpone:
			// nix-daemon asks again every few seconds: show a reason only when it changes.
			if resp.Reason != "" && resp.Reason != h.postponed {
				logMsg(stderr, lvlWarn, "nixda: the build waits: %s", resp.Reason)
			}
			h.postponed = resp.Reason
			fmt.Fprint(stderr, "# postpone\n")
		case api.Decline:
			if resp.Reason != "" {
				lvl := lvlError
				if h.LocalBuilds {
					lvl = lvlTalkative
				}
				logMsg(stderr, lvl, "nixda: %s", resp.Reason)
			}
			fmt.Fprint(stderr, "# decline\n")
		case api.Local:
			// A slot of the pool local (plans/12 §2.2): nix-daemon builds on this host; the daemon ends the lease.
			logMsg(stderr, lvlTalkative, "nixda: %s builds on this host", t.DrvPath)
			h.postponed = ""
			fmt.Fprint(stderr, "# decline\n")
		case api.Accept:
			return h.build(ctx, r, stderr, settings, t, resp)
		default:
			fmt.Fprintf(stderr, "nixda build-hook: unknown decision %q\n", resp.Decision)
			fmt.Fprint(stderr, "# postpone\n")
		}
	}
}

// build runs one accepted build, and moves it to another worker after an infrastructure failure.
func (h *Hook) build(ctx context.Context, r *nixwire.Reader, stderr io.Writer, settings []Setting, t Try,
	resp api.AcquireResponse) int {
	fmt.Fprintf(stderr, "# accept\n%s\n", resp.Worker.StoreURI)
	inputs, err := r.Strings()
	if err != nil {
		h.release(ctx, resp.LeaseID, api.Success) // free the slot; nothing ran
		logMsg(stderr, lvlError, "nixda build-hook: read inputs: %v", err)
		return 1
	}
	outputs, err := r.Strings()
	if err != nil {
		h.release(ctx, resp.LeaseID, api.Success)
		logMsg(stderr, lvlError, "nixda build-hook: read outputs: %v", err)
		return 1
	}

	// The report of the copy goes with the first release only (one copy for each build).
	stats := h.push(ctx, stderr, t, inputs, resp)
	report := func(o api.Outcome) api.ReleaseRequest {
		r := api.ReleaseRequest{Outcome: o, Cache: stats}
		stats = nil
		return r
	}
	for attempt := 1; ; attempt++ {
		code := h.runOnce(ctx, stderr, settings, t, inputs, outputs, resp)
		if code == 0 {
			if err := h.Signer.Sign(ctx, t.DrvPath); err != nil {
				logMsg(stderr, lvlError, "nixda: sign the outputs of %s: %v", t.DrvPath, err)
				_, _ = h.Daemon.Release(ctx, resp.LeaseID, report(api.Success))
				return 1
			}
			_, _ = h.Daemon.Release(ctx, resp.LeaseID, report(api.Success))
			return 0
		}
		rel, err := h.Daemon.Release(ctx, resp.LeaseID, report(api.Failure))
		if err != nil {
			logMsg(stderr, lvlError, "nixda: release the lease: %v", err)
			return code
		}
		if rel.Verdict != api.Retry {
			return code
		}
		if attempt >= h.MaxAttempts {
			logMsg(stderr, lvlError, "nixda: %s: infrastructure failure after %d attempts (%s)", t.DrvPath, attempt,
				rel.Reason)
			return code
		}
		logMsg(stderr, lvlWarn, "nixda: worker %s failed (%s); building %s again on another worker",
			resp.Worker.ID, rel.Reason, t.DrvPath)
		resp, err = h.acquireForRetry(ctx, t, attempt+1)
		if err != nil {
			logMsg(stderr, lvlError, "nixda: %v", err)
			return code
		}
	}
}

func (h *Hook) runOnce(ctx context.Context, stderr io.Writer, settings []Setting, t Try, inputs, outputs []string,
	resp api.AcquireResponse) int {
	input := BuildRemoteInput(settings, MachineLine(*resp.Worker, h.SSHKeyFile), t, inputs, outputs)
	rctx, stop := context.WithCancel(ctx)
	defer stop()
	lost := make(chan struct{})
	from := api.RenewRequest{Worker: resp.Worker.ID, DrvPath: t.DrvPath, Phase: api.PhaseBuild}
	// The new phase goes to the daemon at once (nixda status), not only after the first interval.
	if err := h.Daemon.Renew(ctx, resp.LeaseID, from); errors.Is(err, api.ErrWorkerLost) {
		logMsg(stderr, lvlWarn, "nixda: worker %s is lost; the build stops there", resp.Worker.ID)
		return 1
	}
	go h.renewLoop(rctx, resp.LeaseID, from, lost, stop)
	accepted, code, err := h.Runner.Run(rctx, input, stderr)
	select {
	case <-lost:
		logMsg(stderr, lvlWarn, "nixda: worker %s is lost; the build stops there", resp.Worker.ID)
		if code == 0 {
			code = 1
		}
		return code
	default:
	}
	if err != nil {
		logMsg(stderr, lvlError, "nixda: build-remote: %v", err)
		if code == 0 {
			code = 1
		}
	}
	if !accepted && code == 0 {
		// build-remote did not take the build (for example: the worker does not answer).
		code = 1
	}
	return code
}

// push copies the inputs to the cache in the region before build-remote, so that the worker substitutes them
// (builders-use-substitutes). A later worker finds them there too. The lease stays renewed during the copy. A failure
// does not stop the build: build-remote then copies the inputs as without a cache.
func (h *Hook) push(ctx context.Context, stderr io.Writer, t Try, inputs []string,
	resp api.AcquireResponse) *api.CacheStats {
	if h.Cache == nil || len(inputs) == 0 {
		return nil
	}
	pctx, stop := context.WithCancel(ctx)
	defer stop()
	from := api.RenewRequest{Worker: resp.Worker.ID, DrvPath: t.DrvPath, Phase: api.PhaseCache}
	// A lost worker: the copy still helps the next worker; the build phase then moves the build.
	_ = h.Daemon.Renew(ctx, resp.LeaseID, from)
	go h.renewLoop(pctx, resp.LeaseID, from, make(chan struct{}), stop)
	start := time.Now()
	n, err := h.Cache.Push(pctx, inputs)
	stats := &api.CacheStats{Paths: n, Seconds: time.Since(start).Seconds()}
	if err != nil {
		stats.Failed = true
		logMsg(stderr, lvlWarn, "nixda: copy the inputs of %s to the cache: %v", t.DrvPath, err)
		return stats
	}
	if n > 0 {
		logMsg(stderr, lvlInfo, "nixda: %d paths of the inputs of %s copied to the cache in %s", n, t.DrvPath,
			time.Since(start).Round(time.Second))
	}
	return stats
}

// renewLoop renews the lease. When the daemon says that the worker is lost, it closes lost and stops the build.
// Other errors (the daemon restarts, the lease is unknown after a restart) do not stop the build: the renewal sends
// the worker and the derivation, so that the daemon can restore the lease.
func (h *Hook) renewLoop(ctx context.Context, lease string, from api.RenewRequest, lost chan struct{}, stop func()) {
	t := time.NewTicker(h.RenewInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := h.Daemon.Renew(ctx, lease, from); errors.Is(err, api.ErrWorkerLost) {
				close(lost)
				stop()
				return
			}
		}
	}
}

func (h *Hook) release(ctx context.Context, lease string, o api.Outcome) {
	_, _ = h.Daemon.Release(ctx, lease, api.ReleaseRequest{Outcome: o})
}

var errRetryTimeout = errors.New("no worker for the build in time")

func (h *Hook) acquireForRetry(ctx context.Context, t Try, attempt int) (api.AcquireResponse, error) {
	var waited time.Duration
	for {
		resp, err := h.Daemon.Acquire(ctx, api.AcquireRequest{DrvPath: t.DrvPath, System: t.System,
			Features: t.Features, Attempt: attempt})
		if err == nil {
			switch resp.Decision {
			case api.Accept:
				return resp, nil
			case api.Decline:
				return resp, fmt.Errorf("no pool for the build: %s", resp.Reason)
			}
		}
		if waited >= h.MaxRetryTime {
			return resp, errRetryTimeout
		}
		h.Sleep(h.RetryWait)
		waited += h.RetryWait
	}
}

// FilterReply copies the output of build-remote to w, but not its reply (the first line that starts with "# ") and,
// after "# accept", not the next line (the machine). It returns true when the reply was "# accept".
func FilterReply(r io.Reader, w io.Writer) (bool, error) {
	br := bufio.NewReader(r)
	accepted, replied, skipNext := false, false, false
	for {
		line, err := br.ReadString('\n')
		if line != "" {
			switch {
			case skipNext:
				skipNext = false
			case !replied && strings.HasPrefix(line, "# "):
				replied = true
				if strings.TrimRight(line, "\n") == "# accept" {
					accepted, skipNext = true, true
				}
			default:
				if _, werr := io.WriteString(w, line); werr != nil {
					return accepted, werr
				}
			}
		}
		if err == io.EOF {
			return accepted, nil
		}
		if err != nil {
			return accepted, err
		}
	}
}

// Log levels of Nix.
const (
	lvlError     = 0
	lvlWarn      = 1
	lvlInfo      = 3
	lvlTalkative = 4
)

// logMsg writes a message for the client. After the accept, nix-daemon passes only JSON log messages of the hook
// to the client and drops all other lines (Nix: derivation-building-goal.cc).
func logMsg(w io.Writer, level int, format string, args ...any) {
	b, _ := json.Marshal(struct {
		Action string `json:"action"`
		Level  int    `json:"level"`
		Msg    string `json:"msg"`
	}{"msg", level, fmt.Sprintf(format, args...)})
	fmt.Fprintf(w, "@nix %s\n", b)
}
