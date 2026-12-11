package runtimeupgrade

// The runtime-upgrade-watch command line (the executable lives at
// cli/runtime-upgrade-watch). docopt, like the validator and the commitment
// oracle.

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/docopt/docopt-go"
)

// Stamped by the build (cli/runtime-upgrade-watch main.Version).
var Version string

func requireVersion() string {
	if Version != "" {
		return Version
	}
	return "0.0.0-dev"
}

func usage() string {
	return `SN25 runtime upgrade watch.

Reads Finney's finalized head every interval and counts the on-chain signals
that a runtime upgrade is pending before it is enacted: System.AuthorizedUpgrade,
a Scheduler.Agenda upgrade call, a recent multisig operation of the sudo key or
its proxy delegates that carries an upgrade call (or is hash-only on a
SudoUncheckedSetCode delegate), and a preimage holding an upgrade call. Writes
them as Prometheus gauges (urnetwork_sn_runtime_upgrade_*). Read-only: it never
signs or submits anything and needs no key.

Usage:
    runtime-upgrade-watch [--endpoint=<url>...] [--metrics_file=<path>] [--interval=<duration>]
        [--window_blocks=<n>] [--max_head_age=<duration>] [--timeout=<duration>] [--once]
    runtime-upgrade-watch -h | --help
    runtime-upgrade-watch --version

Options:
    -h --help                   Show this help and exit.
    --version                   Show version.
    --endpoint=<url>            Subtensor RPC endpoint (ws, wss, http or https), repeatable, tried in
                                order each pass. Without one: entrypoint-finney, lite and archive
                                at opentensor.ai.
    --metrics_file=<path>       Prometheus textfile written after every pass, in an existing
                                directory. Without it each sample is printed to stdout.
    --interval=<duration>       Time between passes [default: 60s].
    --window_blocks=<n>         A multisig operation counts while its first approval is at most this
                                many blocks behind the finalized head [default: 7200].
    --max_head_age=<duration>   A pass fails when the endpoint's finalized head is older [default: 10m].
    --timeout=<duration>        One RPC request's timeout; block and metadata reads get ten times
                                as long [default: 60s].
    --once                      Run one pass and exit: 0 when nothing is pending, 2 when an upgrade
                                is pending, 1 when the pass failed.
`
}

// Entry point; takes os.Args[1:].
func Run(args []string) {
	opts, err := docopt.ParseArgs(usage(), args, requireVersion())
	if err != nil {
		panic(err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	code := runCommand(ctx, opts, os.Stdout, os.Stderr, nil)
	stop()
	os.Exit(code)
}

type runOptions struct {
	settings    Settings
	metricsFile string
	interval    time.Duration
	once        bool
}

func parseRunOptions(opts docopt.Opts) (runOptions, error) {
	text := func(name string) string {
		value, _ := opts.String(name)
		return value
	}
	duration := func(name string) (time.Duration, error) {
		value, err := time.ParseDuration(text(name))
		if err != nil || value <= 0 {
			return 0, fmt.Errorf("%s must be a positive duration", name)
		}
		return value, nil
	}
	settings := DefaultSettings()
	if endpoints, _ := opts["--endpoint"].([]string); len(endpoints) > 0 {
		settings.Endpoints = endpoints
	}
	var err error
	options := runOptions{settings: settings, metricsFile: text("--metrics_file")}
	if options.interval, err = duration("--interval"); err != nil {
		return runOptions{}, err
	}
	if options.settings.MaxHeadAge, err = duration("--max_head_age"); err != nil {
		return runOptions{}, err
	}
	if options.settings.RequestTimeout, err = duration("--timeout"); err != nil {
		return runOptions{}, err
	}
	window, err := strconv.ParseUint(text("--window_blocks"), 10, 64)
	if err != nil || window == 0 {
		return runOptions{}, errors.New("--window_blocks must be a positive integer")
	}
	options.settings.WindowBlocks = window
	options.once, _ = opts.Bool("--once")
	if options.metricsFile != "" && !strings.HasPrefix(options.metricsFile, "/") {
		return runOptions{}, errors.New("--metrics_file must be an absolute path")
	}
	return options, nil
}

// Runs passes until the context ends (or one pass with --once). newCallers
// replaces the HTTP transport in tests.
func runCommand(ctx context.Context, opts docopt.Opts, stdout io.Writer, stderr io.Writer, newCallers func(Settings) ([]caller, error)) int {
	options, err := parseRunOptions(opts)
	if err != nil {
		fmt.Fprintf(stderr, "runtime-upgrade-watch: %v\n", err)
		return 1
	}
	if newCallers == nil {
		newCallers = httpCallers
	}
	callers, err := newCallers(options.settings)
	if err != nil {
		fmt.Fprintf(stderr, "runtime-upgrade-watch: %v\n", err)
		return 1
	}
	return loop(ctx, options, newWatcher(options.settings, callers, time.Now), time.Now, stdout, stderr)
}

func httpCallers(settings Settings) ([]caller, error) {
	callers := make([]caller, 0, len(settings.Endpoints))
	for _, endpoint := range settings.Endpoints {
		caller, err := newHTTPCaller(endpoint, settings.RequestTimeout)
		if err != nil {
			return nil, err
		}
		callers = append(callers, caller)
	}
	return callers, nil
}

func summary(observed observation) string {
	return fmt.Sprintf("block %d %s/%d via %s: pending authorized_upgrade=%d scheduler=%d multisig=%d preimage=%d, opaque_ops=%d, watched %d",
		observed.block, observed.specName, observed.specVersion, observed.endpoint, observed.authorizedUpgrade, observed.scheduled,
		observed.multisig, observed.preimage, observed.opaque, observed.watched)
}

func loop(ctx context.Context, options runOptions, watch *watcher, clock func() time.Time, stdout io.Writer, stderr io.Writer) int {
	sample := newMetrics(clock())
	lastLog := ""
	var lastLogAt time.Time
	for {
		observed, err := watch.pass(ctx)
		now := clock()
		code := 0
		if err != nil {
			if ctx.Err() != nil {
				return 0
			}
			sample.failed(now)
			code = 1
			fmt.Fprintf(stderr, "runtime-upgrade-watch: pass failed: %v\n", err)
		} else {
			sample.succeeded(observed, now)
			if observed.pending() > 0 {
				code = 2
			}
			// A line when what is pending changes, and hourly otherwise.
			state := fmt.Sprintf("%d %d %d %d %d %d %s", observed.authorizedUpgrade, observed.scheduled, observed.multisig, observed.preimage,
				observed.opaque, observed.specVersion, strings.Join(observed.details, "\n"))
			if state != lastLog || now.Sub(lastLogAt) >= time.Hour {
				fmt.Fprintf(stderr, "runtime-upgrade-watch: %s\n", strings.TrimSpace(summary(observed)+"\n"+strings.Join(observed.details, "\n")))
				lastLog, lastLogAt = state, now
			}
		}
		if options.metricsFile != "" {
			if err := sample.write(options.metricsFile, now); err != nil {
				fmt.Fprintf(stderr, "runtime-upgrade-watch: write %s: %v\n", options.metricsFile, err)
				if options.once {
					return 1
				}
			}
		} else {
			fmt.Fprint(stdout, sample.render(now))
		}
		if options.once {
			return code
		}
		timer := time.NewTimer(options.interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return 0
		case <-timer.C:
		}
	}
}
