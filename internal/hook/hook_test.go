package hook

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/nixwire"
)

const drv = "/nix/store/aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa-x.drv"

// daemonInput is what nix-daemon writes: settings, the try messages, then (after an accept) inputs and outputs.
func daemonInput(tries int, withIO bool) []byte { return daemonInputW(tries, withIO, 0) }

// daemonInputW is daemonInput with the amWilling of each try.
func daemonInputW(tries int, withIO bool, amWilling uint64) []byte {
	var b nixwire.Buffer
	b.Uint64(1)
	b.String("builders")
	b.String("")
	b.Uint64(1)
	b.String("builders-use-substitutes")
	b.String("true")
	b.Uint64(0)
	for range tries {
		b.String("try")
		b.Uint64(amWilling)
		b.String("x86_64-linux")
		b.String(drv)
		b.Strings([]string{"kvm"})
	}
	if withIO {
		b.Strings([]string{"/nix/store/bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb-in"})
		b.Strings([]string{"out"})
	}
	return b.B
}

type fakeDaemon struct {
	mu       sync.Mutex
	acquire  []api.AcquireResponse // answers in order; the last one repeats
	acqErr   error
	verdicts []api.Verdict
	acquired []api.AcquireRequest
	released []api.Outcome
	reports  []api.ReleaseRequest
}

func (d *fakeDaemon) Acquire(_ context.Context, req api.AcquireRequest) (api.AcquireResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.acquired = append(d.acquired, req)
	if d.acqErr != nil {
		return api.AcquireResponse{}, d.acqErr
	}
	r := d.acquire[0]
	if len(d.acquire) > 1 {
		d.acquire = d.acquire[1:]
	}
	return r, nil
}

func (d *fakeDaemon) Renew(context.Context, string, api.RenewRequest) error { return nil }

func (d *fakeDaemon) Release(_ context.Context, _ string, req api.ReleaseRequest) (api.ReleaseResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	o := req.Outcome
	d.released = append(d.released, o)
	d.reports = append(d.reports, req)
	if o == api.Success {
		return api.ReleaseResponse{}, nil
	}
	v := d.verdicts[0]
	d.verdicts = d.verdicts[1:]
	return api.ReleaseResponse{Verdict: v, Reason: "test"}, nil
}

type fakeRunner struct {
	codes  []int
	inputs [][]byte
}

func (r *fakeRunner) Run(_ context.Context, input []byte, stderr io.Writer) (bool, int, error) {
	r.inputs = append(r.inputs, input)
	_, _ = io.WriteString(stderr, "building on the worker\n")
	c := r.codes[0]
	r.codes = r.codes[1:]
	return true, c, nil
}

type fakeSigner struct{ signed []string }

func (s *fakeSigner) Sign(_ context.Context, d string) error {
	s.signed = append(s.signed, d)
	return nil
}

func accept(id string) api.AcquireResponse {
	return api.AcquireResponse{Decision: api.Accept, LeaseID: "l-" + id, Worker: &api.WorkerRef{ID: id,
		StoreURI: "ssh-ng://nixda@" + id, HostKey: "ssh-ed25519 AAAA" + id, System: "x86_64-linux",
		Features: []string{"kvm", "nixos-test"}}}
}

func newHook(d Daemon, r Runner, s Signer) *Hook {
	return &Hook{Daemon: d, Runner: r, Signer: s, SSHKeyFile: "/run/key", Sleep: func(time.Duration) {}}
}

func TestPostponeThenAccept(t *testing.T) {
	d := &fakeDaemon{acquire: []api.AcquireResponse{{Decision: api.Postpone}, accept("w1")}}
	r := &fakeRunner{codes: []int{0}}
	s := &fakeSigner{}
	var out bytes.Buffer
	code := newHook(d, r, s).Run(context.Background(), bytes.NewReader(daemonInput(2, true)), &out)
	if code != 0 {
		t.Fatalf("exit %d, output %q", code, out.String())
	}
	want := "# postpone\n# accept\nssh-ng://nixda@w1\nbuilding on the worker\n"
	if out.String() != want {
		t.Fatalf("output %q, want %q", out.String(), want)
	}
	if !reflect.DeepEqual(s.signed, []string{drv}) {
		t.Fatalf("signed %v", s.signed)
	}
	if !reflect.DeepEqual(d.released, []api.Outcome{api.Success}) {
		t.Fatalf("released %v", d.released)
	}
	// The input of build-remote: builders replaced by the one worker, the try, the inputs and the outputs.
	in := nixwire.NewReader(bytes.NewReader(r.inputs[0]))
	settings, err := ReadSettings(in)
	if err != nil {
		t.Fatal(err)
	}
	if settings[0].Name != "builders" || !strings.HasPrefix(settings[0].Value, "ssh-ng://nixda@w1 x86_64-linux /run/key 1000 1 kvm,nixos-test - ") {
		t.Fatalf("builders = %q", settings[0].Value)
	}
	if w, _ := in.String(); w != "try" {
		t.Fatalf("word %q", w)
	}
	tr, err := ReadTry(in)
	if err != nil || tr.DrvPath != drv || !reflect.DeepEqual(tr.Features, []string{"kvm"}) {
		t.Fatalf("try %+v %v", tr, err)
	}
	ins, _ := in.Strings()
	outs, _ := in.Strings()
	if len(ins) != 1 || !reflect.DeepEqual(outs, []string{"out"}) {
		t.Fatalf("inputs %v outputs %v", ins, outs)
	}
}

func TestRetryOnAnotherWorker(t *testing.T) {
	d := &fakeDaemon{acquire: []api.AcquireResponse{accept("w1"), {Decision: api.Postpone}, accept("w2")},
		verdicts: []api.Verdict{api.Retry}}
	r := &fakeRunner{codes: []int{1, 0}}
	s := &fakeSigner{}
	var out bytes.Buffer
	code := newHook(d, r, s).Run(context.Background(), bytes.NewReader(daemonInput(1, true)), &out)
	if code != 0 {
		t.Fatalf("exit %d, output %q", code, out.String())
	}
	if strings.Count(out.String(), "# accept") != 1 {
		t.Fatalf("more than one accept: %q", out.String())
	}
	if len(r.inputs) != 2 || !bytes.Contains(r.inputs[1], []byte("ssh-ng://nixda@w2 ")) {
		t.Fatalf("second build-remote not on w2")
	}
	if got := d.acquired[len(d.acquired)-1].Attempt; got != 2 {
		t.Fatalf("attempt %d", got)
	}
	if !reflect.DeepEqual(d.released, []api.Outcome{api.Failure, api.Success}) {
		t.Fatalf("released %v", d.released)
	}
	// After the accept, nix-daemon shows only JSON log messages of the hook to the client (VM test worker-lost).
	var moved string
	for _, l := range strings.Split(out.String(), "\n") {
		if strings.Contains(l, "again on another worker") {
			moved = l
		}
	}
	msg, ok := strings.CutPrefix(moved, "@nix ")
	var m struct {
		Action string `json:"action"`
		Level  int    `json:"level"`
		Msg    string `json:"msg"`
	}
	if !ok || json.Unmarshal([]byte(msg), &m) != nil || m.Action != "msg" || !strings.Contains(m.Msg, "w1") {
		t.Fatalf("the message of the move is not a JSON log message: %q", moved)
	}
}

func TestBuildFailureIsFinal(t *testing.T) {
	d := &fakeDaemon{acquire: []api.AcquireResponse{accept("w1")}, verdicts: []api.Verdict{api.Final}}
	r := &fakeRunner{codes: []int{1}}
	s := &fakeSigner{}
	code := newHook(d, r, s).Run(context.Background(), bytes.NewReader(daemonInput(1, true)), io.Discard)
	if code != 1 || len(r.inputs) != 1 || len(s.signed) != 0 {
		t.Fatalf("exit %d, runs %d, signed %v", code, len(r.inputs), s.signed)
	}
}

func TestMaxAttempts(t *testing.T) {
	d := &fakeDaemon{acquire: []api.AcquireResponse{accept("w1")},
		verdicts: []api.Verdict{api.Retry, api.Retry, api.Retry}}
	r := &fakeRunner{codes: []int{1, 1, 1}}
	code := newHook(d, r, &fakeSigner{}).Run(context.Background(), bytes.NewReader(daemonInput(1, true)), io.Discard)
	if code != 1 || len(r.inputs) != 3 {
		t.Fatalf("exit %d, runs %d", code, len(r.inputs))
	}
}

func TestDaemonDownPostpones(t *testing.T) {
	d := &fakeDaemon{acqErr: errors.New("connection refused")}
	var out bytes.Buffer
	code := newHook(d, &fakeRunner{}, &fakeSigner{}).Run(context.Background(),
		bytes.NewReader(daemonInput(3, false)), &out)
	if code != 0 {
		t.Fatalf("exit %d", code)
	}
	if strings.Count(out.String(), "# postpone\n") != 3 || strings.Count(out.String(), "not available") != 1 {
		t.Fatalf("output %q", out.String())
	}
}

func TestPostponeReasonOnce(t *testing.T) {
	limit := api.AcquireResponse{Decision: api.Postpone, Reason: "the limit of 64 vCPUs is reached"}
	d := &fakeDaemon{acquire: []api.AcquireResponse{limit, limit, {Decision: api.Postpone}, limit}}
	var out bytes.Buffer
	newHook(d, &fakeRunner{}, &fakeSigner{}).Run(context.Background(), bytes.NewReader(daemonInput(4, false)), &out)
	if strings.Count(out.String(), "64 vCPUs") != 2 || strings.Count(out.String(), "# postpone\n") != 4 {
		t.Fatalf("output %q: the reason once, and again after a change", out.String())
	}
}

func TestDecline(t *testing.T) {
	d := &fakeDaemon{acquire: []api.AcquireResponse{{Decision: api.Decline, Reason: "no pool for aarch64-linux"}}}
	var out bytes.Buffer
	newHook(d, &fakeRunner{}, &fakeSigner{}).Run(context.Background(), bytes.NewReader(daemonInput(1, false)), &out)
	want := `@nix {"action":"msg","level":0,"msg":"nixda: no pool for aarch64-linux"}` + "\n# decline\n"
	if out.String() != want {
		t.Fatalf("output %q", out.String())
	}
}

func TestLocalLeaseDeclines(t *testing.T) {
	d := &fakeDaemon{acquire: []api.AcquireResponse{{Decision: api.Local, LeaseID: "l-1"}}}
	h := newHook(d, &fakeRunner{}, &fakeSigner{})
	h.LocalBuilds = true
	var out bytes.Buffer
	h.Run(context.Background(), bytes.NewReader(daemonInputW(2, false, 1)), &out)
	if strings.Count(out.String(), "# decline\n") != 2 || strings.Contains(out.String(), "# accept") {
		t.Fatalf("output %q: a local lease gives decline (nix-daemon builds)", out.String())
	}
	if len(d.acquired) != 2 || !d.acquired[0].AmWilling || len(d.released) != 0 {
		t.Fatalf("acquired %+v, released %v: amWilling goes to the daemon; the hook releases nothing",
			d.acquired, d.released)
	}
}

func TestDeclineLocalBuilds(t *testing.T) {
	d := &fakeDaemon{acquire: []api.AcquireResponse{{Decision: api.Decline, Reason: "no pool"}}}
	h := newHook(d, &fakeRunner{}, &fakeSigner{})
	h.LocalBuilds = true
	var out bytes.Buffer
	h.Run(context.Background(), bytes.NewReader(daemonInput(1, false)), &out)
	want := `@nix {"action":"msg","level":4,"msg":"nixda: no pool"}` + "\n# decline\n"
	if out.String() != want {
		t.Fatalf("output %q", out.String())
	}
}

func TestDaemonDownLocalBuilds(t *testing.T) {
	d := &fakeDaemon{acqErr: errors.New("connection refused")}
	h := newHook(d, &fakeRunner{}, &fakeSigner{})
	h.LocalBuilds = true
	var out bytes.Buffer
	h.Run(context.Background(), bytes.NewReader(daemonInput(2, false)), &out)
	if strings.Count(out.String(), "# decline\n") != 2 || strings.Count(out.String(), "run on this host") != 1 {
		t.Fatalf("output %q: decline each try, the message once", out.String())
	}
}

func TestFilterReply(t *testing.T) {
	in := "@nix {\"action\":\"msg\"}\n# accept\nssh-ng://x\nlog line\n# not a reply any more\n"
	var out bytes.Buffer
	ok, err := FilterReply(strings.NewReader(in), &out)
	if err != nil || !ok {
		t.Fatalf("ok %v err %v", ok, err)
	}
	if out.String() != "@nix {\"action\":\"msg\"}\nlog line\n# not a reply any more\n" {
		t.Fatalf("output %q", out.String())
	}
	out.Reset()
	ok, _ = FilterReply(strings.NewReader("# postpone\n"), &out)
	if ok || out.Len() != 0 {
		t.Fatalf("postpone: ok %v output %q", ok, out.String())
	}
}

func TestMachineLine(t *testing.T) {
	w := api.WorkerRef{StoreURI: "ssh-ng://nixda@10.0.0.5", System: "x86_64-linux", HostKey: "ssh-ed25519 AAAA"}
	got := MachineLine(w, "/k")
	want := "ssh-ng://nixda@10.0.0.5 x86_64-linux /k 1000 1 - - " + base64.StdEncoding.EncodeToString([]byte("ssh-ed25519 AAAA"))
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestOutputPaths(t *testing.T) {
	old := `{"/nix/store/x.drv":{"outputs":{"out":{"path":"/nix/store/abc-x"},"dev":{"path":"/nix/store/abc-x-dev"}}}}`
	p, err := outputPaths([]byte(old))
	if err != nil || !reflect.DeepEqual(p, []string{"/nix/store/abc-x", "/nix/store/abc-x-dev"}) {
		t.Fatalf("old format: %v %v", p, err)
	}
	newFmt := `{"version":4,"derivations":{"x.drv":{"outputs":{"out":{"path":"abc-x"},"ca":{}}}}}`
	p, err = outputPaths([]byte(newFmt))
	if err != nil || !reflect.DeepEqual(p, []string{"/nix/store/abc-x"}) {
		t.Fatalf("new format: %v %v", p, err)
	}
}

func FuzzHookInput(f *testing.F) {
	f.Add(daemonInput(2, true))
	f.Fuzz(func(t *testing.T, data []byte) {
		d := &fakeDaemon{acquire: []api.AcquireResponse{accept("w1")}, verdicts: []api.Verdict{api.Final}}
		newHook(d, &fakeRunner{codes: []int{1}}, &fakeSigner{}).Run(context.Background(), bytes.NewReader(data),
			io.Discard)
	})
}

type lostDaemon struct {
	fakeDaemon
	renewals atomic.Int32
}

// Renew says "lost" only when the renewal names the worker and the derivation (the daemon needs them to restore a
// lease that it does not know), and only from the second renewal on: the worker is lost during the build.
func (d *lostDaemon) Renew(_ context.Context, lease string, from api.RenewRequest) error {
	if lease == "l-w1" && from.Worker == "w1" && strings.HasSuffix(from.DrvPath, ".drv") && d.renewals.Add(1) > 1 {
		return api.ErrWorkerLost
	}
	return nil
}

// blockingRunner waits for the end of ctx on the first run (a build on a worker that does not answer).
type blockingRunner struct{ runs int }

func (r *blockingRunner) Run(ctx context.Context, _ []byte, _ io.Writer) (bool, int, error) {
	r.runs++
	if r.runs == 1 {
		<-ctx.Done()
		return true, 1, nil
	}
	return true, 0, nil
}

// A worker that is lost before the build starts there: the first renewal of the build phase says so, and the build
// moves at once.
func TestLostWorkerBeforeTheBuild(t *testing.T) {
	d := &lostDaemon{fakeDaemon: fakeDaemon{acquire: []api.AcquireResponse{accept("w1"), accept("w2")},
		verdicts: []api.Verdict{api.Retry}}}
	d.renewals.Store(1) // the next renewal of w1 says "lost"
	r := &fakeRunner{codes: []int{0}}
	h := newHook(d, r, &fakeSigner{})
	var out bytes.Buffer
	if code := h.Run(context.Background(), bytes.NewReader(daemonInput(1, true)), &out); code != 0 {
		t.Fatalf("exit %d: %s", code, out.String())
	}
	if len(r.inputs) != 1 || !strings.Contains(string(r.inputs[0]), "w2") {
		t.Fatalf("runs %d", len(r.inputs))
	}
}

func TestLostWorkerStopsAndMovesBuild(t *testing.T) {
	d := &lostDaemon{fakeDaemon: fakeDaemon{acquire: []api.AcquireResponse{accept("w1"), accept("w2")},
		verdicts: []api.Verdict{api.Retry}}}
	r := &blockingRunner{}
	h := newHook(d, r, &fakeSigner{})
	h.RenewInterval = time.Millisecond
	var out bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- h.Run(context.Background(), bytes.NewReader(daemonInput(1, true)), &out) }()
	select {
	case code := <-done:
		if code != 0 || r.runs != 2 || !strings.Contains(out.String(), "worker w1 is lost") {
			t.Fatalf("exit %d, runs %d, output %q", code, r.runs, out.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the build on the lost worker did not stop")
	}
}
