// Command nixda: a Nix remote builder and store that runs the builds on cloud VMs (plans/01).
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/ebs"
	"github.com/aws/aws-sdk-go-v2/service/ec2"

	"github.com/scm2342/nixda/internal/api"
	"github.com/scm2342/nixda/internal/config"
	"github.com/scm2342/nixda/internal/daemon"
	"github.com/scm2342/nixda/internal/hook"
	"github.com/scm2342/nixda/internal/mcp"
	"github.com/scm2342/nixda/internal/provider"
	awsprovider "github.com/scm2342/nixda/internal/provider/aws"
	"github.com/scm2342/nixda/internal/provider/static"
	"github.com/scm2342/nixda/internal/worker"
)

// Version is set by the build.
var Version = "dev"

const usage = `nixda – Nix builds on cloud VMs

Coordinator:
  nixda serve --config FILE              the daemon
  nixda build-hook --config FILE V       the build hook of nix-daemon (nix.conf: build-hook)
  nixda config check [--config FILE]     check the configuration of nixda serve
  nixda status [--socket PATH] [--json]  pools, workers, waiting builds
  nixda workers list|drain|terminate [ID]
  nixda aws upload-image [--config FILE] [--label L] IMAGE
                                         upload a worker image (packages.worker-image-aws), print the AMI ID
  nixda aws images list|prune [--config FILE] [--json] [--min-age D] [--dry-run]
                                         the AMIs of the coordinator; prune deletes the unused ones
  nixda mcp [--socket PATH] [--allow-changes]
                                         an MCP server (stdio) for agents: debugging, development

Worker:
  nixda worker run [--config FILE]       the dead-man check (a service)
  nixda worker heartbeat [--config FILE] the heartbeat (the coordinator calls it through SSH)
  nixda worker boot [--config FILE]      a cloud worker: the boot data from the metadata service
  nixda worker journal [--lines N]       the journal of the worker (the coordinator calls it through SSH)
  nixda worker spot-watch [--config FILE]
                                         a cloud worker: the spot events for the heartbeat

  nixda version
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	switch cmd, args := os.Args[1], os.Args[2:]; cmd {
	case "serve":
		err = serve(ctx, args)
	case "build-hook":
		os.Exit(buildHook(ctx, args))
	case "status":
		err = status(ctx, args)
	case "workers":
		err = workers(ctx, args)
	case "worker":
		err = workerCmd(ctx, args)
	case "mcp":
		err = mcpCmd(ctx, args)
	case "config":
		err = configCmd(args)
	case "aws":
		err = awsCmd(ctx, args)
	case "version", "--version":
		fmt.Println(Version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		fmt.Fprintf(os.Stderr, "nixda: unknown command %q\n\n%s", cmd, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixda: %v\n", err)
		os.Exit(1)
	}
}

func logger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			if a.Key == slog.TimeKey {
				return slog.Attr{} // the journal has the time
			}
			return a
		},
	}))
}

func serve(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	path := fs.String("config", "/etc/nixda/config.json", "the configuration file")
	_ = fs.Parse(args)
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(cfg.StateDir, 0o750); err != nil {
		return err
	}
	log := logger()
	providers := map[string]provider.Provider{}
	if cfg.Providers.Static != nil {
		providers["static"] = static.New(cfg.Providers.Static, time.Now)
	}
	if a := cfg.Providers.AWS; a != nil {
		// The credentials: the default chain of the AWS SDK (instance profile, AWS_PROFILE, environment).
		ac, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(a.Region))
		if err != nil {
			return fmt.Errorf("aws: %w", err)
		}
		providers["aws"] = awsprovider.New(ec2.NewFromConfig(ac), *a, cfg.CoordinatorID, log)
	}
	prober := daemon.SSHProber{SSH: cfg.SSH, KeyFile: cfg.SSHKeyFile, User: cfg.WorkerUser,
		Dir: filepath.Join(cfg.StateDir, "known-hosts")}
	if err := os.MkdirAll(prober.Dir, 0o700); err != nil {
		return err
	}
	log.Info("nixda serve", "version", Version, "coordinator", cfg.CoordinatorID, "pools", len(cfg.Pools))
	d := daemon.New(cfg, providers, prober, time.Now, log)
	if cfg.Metrics != "none" {
		srv := &http.Server{Addr: cfg.Metrics, Handler: d.MetricsHandler(), ReadHeaderTimeout: 10 * time.Second}
		go func() {
			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				log.Error("metrics endpoint", "addr", cfg.Metrics, "err", err)
			}
		}()
		go func() { <-ctx.Done(); _ = srv.Close() }()
	}
	go d.Run(ctx)
	return d.Serve(ctx)
}

// hookConfig is the configuration of the build hook (/etc/nixda/hook.json).
type hookConfig struct {
	Socket         string `json:"socket"`
	Nix            string `json:"nix"`
	SSHKeyFile     string `json:"sshKeyFile"`
	SigningKeyFile string `json:"signingKeyFile"`
	MaxAttempts    int    `json:"maxAttempts"`
	// RenewInterval of the lease (default 30s; the VM tests use less).
	RenewInterval config.Duration `json:"renewInterval"`
	// LocalBuilds: the host builds the declined builds itself (plans/10 §2.1).
	LocalBuilds bool `json:"localBuilds,omitempty"`
	// Cache: the hook copies the inputs to the binary cache in the region (plans/13 §2.3).
	Cache *hookCache `json:"cache,omitempty"`
}

type hookCache struct {
	WriteURL string            `json:"writeUrl"`
	Upstream []string          `json:"upstream,omitempty"`
	Env      map[string]string `json:"env,omitempty"`
}

func buildHook(ctx context.Context, args []string) int {
	fs := flag.NewFlagSet("build-hook", flag.ContinueOnError)
	path := fs.String("config", "/etc/nixda/hook.json", "the configuration file")
	if err := fs.Parse(args); err != nil || fs.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: nixda build-hook --config FILE <verbosity>")
		return 2
	}
	var c hookConfig
	b, err := os.ReadFile(*path)
	if err == nil {
		err = json.Unmarshal(b, &c)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "nixda build-hook: %s: %v\n", *path, err)
		return 1
	}
	if c.Socket == "" {
		c.Socket = "/run/nixda/nixda.sock"
	}
	if c.Nix == "" {
		c.Nix = "nix"
	}
	h := &hook.Hook{
		Daemon: api.NewClient(c.Socket),
		Runner: hook.BuildRemote{Nix: c.Nix, Verbosity: fs.Arg(0),
			ExtraFiles: []*os.File{nil, os.NewFile(4, "builder-out"), os.NewFile(5, "builder-out-read")}},
		Signer:        hook.NixSigner{Nix: c.Nix, KeyFile: c.SigningKeyFile},
		SSHKeyFile:    c.SSHKeyFile,
		MaxAttempts:   c.MaxAttempts,
		RenewInterval: c.RenewInterval.D(),
		LocalBuilds:   c.LocalBuilds,
	}
	if c.Cache != nil {
		h.Cache = hook.NixCache{Nix: c.Nix, WriteURL: c.Cache.WriteURL, KeyFile: c.SigningKeyFile,
			Upstream: c.Cache.Upstream, Env: c.Cache.Env}
	}
	return h.Run(ctx, os.Stdin, os.Stderr)
}

func clientFlags(name string, args []string) (*flag.FlagSet, *api.Client, *bool) {
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	socket := fs.String("socket", "/run/nixda/nixda.sock", "the socket of the daemon")
	asJSON := fs.Bool("json", false, "print JSON")
	_ = fs.Parse(args)
	return fs, api.NewClient(*socket), asJSON
}

// configCmd checks the configuration (the check of the NixOS module, nix/checks.nix).
func configCmd(args []string) error {
	if len(args) == 0 || args[0] != "check" {
		return errors.New("usage: nixda config check [--config FILE]")
	}
	fs := flag.NewFlagSet("config", flag.ExitOnError)
	path := fs.String("config", "/etc/nixda/config.json", "the configuration file")
	_ = fs.Parse(args[1:])
	if _, err := config.Load(*path); err != nil {
		return err
	}
	fmt.Println("ok")
	return nil
}

// awsCmd is the image management of the provider aws (plans/09 §2.3). It uses the credentials of the environment
// (AWS_PROFILE and so on) and the region of the configuration.
func awsCmd(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: nixda aws upload-image|images (see nixda help)")
	}
	sub := args[0]
	if sub == "images" {
		if len(args) < 2 {
			return errors.New("usage: nixda aws images list|prune")
		}
		sub, args = "images "+args[1], args[1:]
	}
	fs := flag.NewFlagSet("aws", flag.ExitOnError)
	path := fs.String("config", "/etc/nixda/config.json", "the configuration file")
	label := fs.String("label", "worker", "the label of the image (tag nixda:image; imageTag of a pool)")
	asJSON := fs.Bool("json", false, "print JSON")
	minAge := fs.Duration("min-age", 7*24*time.Hour, "prune: only images older than this")
	dryRun := fs.Bool("dry-run", false, "prune: only print the images")
	_ = fs.Parse(args[1:])
	cfg, err := config.Load(*path)
	if err != nil {
		return err
	}
	if cfg.Providers.AWS == nil {
		return fmt.Errorf("%s has no providers.aws", *path)
	}
	ac, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(cfg.Providers.AWS.Region))
	if err != nil {
		return err
	}
	im := &awsprovider.Images{EBS: ebs.NewFromConfig(ac), EC2: ec2.NewFromConfig(ac), Coordinator: cfg.CoordinatorID,
		Log: logger()}
	switch sub {
	case "upload-image":
		if fs.NArg() != 1 {
			return errors.New("usage: nixda aws upload-image [--label L] IMAGE")
		}
		ami, err := im.Upload(ctx, fs.Arg(0), *label)
		if err != nil {
			return err
		}
		fmt.Println(ami)
		return nil
	case "images list", "images prune":
		var l []awsprovider.Image
		if sub == "images list" {
			l, err = im.List(ctx, cfg.Pools)
		} else {
			l, err = im.Prune(ctx, cfg.Pools, *minAge, *dryRun)
		}
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(l)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "AMI\tLABEL\tAGE\tUSED BY\tSOURCE")
		for _, x := range l {
			used := strings.Join(x.UsedBy, ",")
			if used == "" {
				used = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", x.ID, x.Label, awsprovider.FormatAge(time.Since(x.Created)), used,
				x.Source)
		}
		if sub == "images prune" && *dryRun {
			fmt.Fprintln(tw, "(dry run: nothing deleted)")
		}
		return tw.Flush()
	default:
		return fmt.Errorf("unknown command nixda aws %s", sub)
	}
}

// mcpCmd is the MCP server on stdin and stdout (IDEA-0007, plans/09 step b). The log goes to stderr.
func mcpCmd(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("mcp", flag.ExitOnError)
	socket := fs.String("socket", "/run/nixda/nixda.sock", "the socket of the daemon")
	allow := fs.Bool("allow-changes", false, "enable the tools that change something (drain, terminate)")
	_ = fs.Parse(args)
	s := &mcp.Server{Backend: api.NewClient(*socket), AllowChanges: *allow, Version: Version}
	return s.Serve(ctx, os.Stdin, os.Stdout)
}

func status(ctx context.Context, args []string) error {
	_, c, asJSON := clientFlags("status", args)
	s, err := c.Status(ctx)
	if err != nil {
		return err
	}
	if *asJSON {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(s)
	}
	tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "coordinator %s\n\n", s.CoordinatorID)
	fmt.Fprintln(tw, "POOL\tPROVIDER\tSYSTEM\tWORKERS\tSLOTS FREE/ALL\tWAITING\tPROBLEM")
	for _, p := range s.Pools {
		problem := "-"
		switch {
		case p.Error != "":
			problem = "error: " + p.Error
		case p.Limited != "":
			problem = "limit: " + p.Limited
		case p.LastFailure != "":
			problem = "launch failed: " + p.LastFailure
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d/%d\t%d/%d\t%d\t%s\n", p.Name, p.Provider, p.System, p.Workers, p.MaxWorkers,
			p.FreeSlots, p.Slots, p.Waiting, problem)
	}
	if len(s.InstanceHours) > 0 {
		var parts []string
		total := 0.0
		for _, t := range slices.Sorted(maps.Keys(s.InstanceHours)) {
			parts = append(parts, fmt.Sprintf("%s %.2f", t, s.InstanceHours[t]))
			total += s.InstanceHours[t]
		}
		cost := ""
		if s.CostEstimate != nil {
			cost = fmt.Sprintf("; cost estimate %.2f USD (spot prices)", *s.CostEstimate)
		}
		fmt.Fprintf(tw, "\ninstance hours today (UTC): %.2f (%s)%s\n", total, strings.Join(parts, ", "), cost)
	}
	fmt.Fprintln(tw)
	printWorkers(tw, s.Workers)
	if len(s.Builds) > 0 {
		// plans/13 §2.4: cache = the copy of the inputs to the cache, build = build-remote (copy, build, copy back).
		fmt.Fprintln(tw, "\nWORKER\tPHASE\tPHASE FOR\tBUILD FOR\tDERIVATION")
		for _, b := range s.Builds {
			phase := b.Phase
			if phase == "" {
				phase = "-"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", b.Worker, phase, time.Since(b.PhaseSince).Round(time.Second),
				time.Since(b.Started).Round(time.Second), b.DrvPath)
		}
	}
	if len(s.Queue) > 0 {
		fmt.Fprintln(tw, "\nWAITING SINCE\tPOOL\tDERIVATION")
		for _, q := range s.Queue {
			fmt.Fprintf(tw, "%s\t%s\t%s\n", time.Since(q.Since).Round(time.Second), q.Pool, q.DrvPath)
		}
	}
	return tw.Flush()
}

func printWorkers(tw *tabwriter.Writer, ws []api.WorkerState) {
	fmt.Fprintln(tw, "WORKER\tPOOL\tINSTANCE\tTYPE\tADDRESS\tSTATE\tBUILDS\tAGE\tHEARTBEAT\tREASON")
	for _, w := range ws {
		hb := "-"
		if !w.Heartbeat.IsZero() {
			hb = time.Since(w.Heartbeat).Round(time.Second).String() + " ago"
		}
		typ := "-"
		if w.Type != "" {
			typ = w.Type
			if w.Market != "" {
				typ += " " + w.Market
			}
			if w.Zone != "" {
				typ += " " + w.Zone
			}
		}
		reason := w.Reason
		if reason == "" {
			reason = "-"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%d/%d\t%s\t%s\t%s\n", w.ID, w.Pool, w.Instance, typ, w.Address,
			w.State, len(w.Leases), w.Slots, time.Since(w.Created).Round(time.Second), hb, reason)
	}
}

func workers(ctx context.Context, args []string) error {
	if len(args) == 0 {
		args = []string{"list"}
	}
	act := args[0]
	fs, c, asJSON := clientFlags("workers", args[1:])
	switch act {
	case "list":
		s, err := c.Status(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			return json.NewEncoder(os.Stdout).Encode(s.Workers)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
		printWorkers(tw, s.Workers)
		return tw.Flush()
	case "drain", "terminate":
		if fs.NArg() != 1 {
			return fmt.Errorf("usage: nixda workers %s <worker ID>", act)
		}
		return c.WorkerAction(ctx, fs.Arg(0), act)
	default:
		return fmt.Errorf("unknown action %q (list, drain, terminate)", act)
	}
}

func workerCmd(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: nixda worker run|heartbeat|boot|spot-watch|journal [--config FILE]")
	}
	fs := flag.NewFlagSet("worker", flag.ExitOnError)
	path := fs.String("config", "/etc/nixda/worker.json", "the configuration file")
	lines := fs.Int("lines", 200, "journal: the number of lines")
	_ = fs.Parse(args[1:])
	c, err := worker.Load(*path)
	if err != nil {
		return err
	}
	switch args[0] {
	case "run":
		return worker.Run(ctx, c, logger())
	case "heartbeat":
		return worker.Heartbeat(c, os.Stdout)
	case "journal":
		return worker.Journal(ctx, *lines, os.Stdout)
	case "boot", "spot-watch":
		if c.Cloud == nil {
			return fmt.Errorf("nixda worker %s: the configuration has no cloud part", args[0])
		}
		m := &worker.IMDS{Endpoint: c.Cloud.MetadataEndpoint}
		if args[0] == "boot" {
			return worker.Boot(ctx, c, m, logger())
		}
		return worker.SpotWatch(ctx, c, m, logger())
	default:
		return fmt.Errorf("unknown action %q (run, heartbeat)", args[0])
	}
}
