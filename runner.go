package main

import (
	"context"
	"encoding/hex"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

type runnerOptions struct {
	Remote          string
	Pipeline        string
	AcceptedActor   string
	Backend         executionBackend
	Interval        time.Duration
	ReportNoPending bool
	SkipStaleBase   bool
	Target          string
	// RunLock, when set, is held exclusively from an accepted request's first
	// step until its result is recorded locally.
	RunLock string
	// RunHold, when set with RunLock, is probed once the run lock is taken: a
	// measured run holding it leaves the request pending.
	RunHold string
}

func cmdRunner(args []string) error {
	if len(args) == 0 {
		return usageError("usage: hn runner <once|watch> --accept-pipeline NAME --accept-actor ACTOR")
	}
	switch args[0] {
	case "automatic-once", "automatic-watch":
		return runAutomaticRunner(args[0], args[1:])
	case "once":
		options, err := parseRunnerOptions("runner once", args[1:], false)
		if err != nil {
			return err
		}
		options.ReportNoPending = true
		// Like watch: a stop signal cancels the running step, which kills its
		// whole process group, instead of leaving the step running after hn exits.
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		ran, err := runnerOnceContext(ctx, options)
		if err != nil && ctx.Err() != nil && !ran {
			return fmt.Errorf("runner stopped by signal; no result was recorded")
		}
		return err
	case "watch":
		options, err := parseRunnerOptions("runner watch", args[1:], true)
		if err != nil {
			return err
		}
		return runnerWatch(options)
	default:
		return fmt.Errorf("unknown runner command %q", args[0])
	}
}

func parseRunnerOptions(name string, args []string, watching bool) (runnerOptions, error) {
	flags := quietFlags(name)
	remote := flags.String("remote", "origin", "Git remote to synchronize")
	pipeline := flags.String("accept-pipeline", "", "only execute this pipeline name")
	actor := flags.String("accept-actor", "", "only execute requests signed by this actor")
	backendName := flags.String("backend", "sandbox", "execution backend: sandbox or host")
	allowHost := flags.Bool("allow-unsafe-host-execution", false, "permit an unsandboxed host backend")
	skipStale := flags.Bool("skip-stale-base", false, "skip when the explicit remote target differs from the signed proposal base")
	target := flags.String("target", "", "exact remote refs/heads/NAME; requires --skip-stale-base")
	interval := flags.Duration("interval", 30*time.Second, "watch polling interval")
	runLock := flags.String("run-lock", "", "hold an exclusive lock on this file from an accepted request's first step until its result is recorded locally")
	runHold := flags.String("run-hold", "", "leave an accepted request pending while another process holds this file's lock; requires --run-lock")
	if err := flags.Parse(args); err != nil {
		return runnerOptions{}, err
	}
	if flags.NArg() != 0 || !validPipelineName(*pipeline) || !validActorID(*actor) {
		return runnerOptions{}, usageError("runner requires --accept-pipeline NAME and a full --accept-actor ACTOR fingerprint")
	}
	if *runHold != "" && *runLock == "" {
		return runnerOptions{}, usageError("runner --run-hold requires --run-lock")
	}
	if watching && *interval < time.Second {
		return runnerOptions{}, fmt.Errorf("runner watch interval must be at least 1s")
	}
	if err := validateRunnerTargetOptions(*skipStale, *target); err != nil {
		return runnerOptions{}, err
	}
	backend, err := selectBackend(*backendName, *allowHost)
	if err != nil {
		return runnerOptions{}, err
	}
	if _, err := loadIdentity(); err != nil {
		return runnerOptions{}, err
	}
	return runnerOptions{
		Remote:        *remote,
		Pipeline:      *pipeline,
		AcceptedActor: *actor,
		Backend:       backend,
		Interval:      *interval,
		SkipStaleBase: *skipStale,
		Target:        *target,
		RunLock:       *runLock,
		RunHold:       *runHold,
	}, nil
}

func validActorID(actor string) bool {
	decoded, err := hex.DecodeString(actor)
	return err == nil && len(decoded) == 32
}

func runnerOnce(options runnerOptions) (bool, error) {
	return runnerOnceContext(context.Background(), options)
}

func runnerOnceContext(ctx context.Context, options runnerOptions) (bool, error) {
	if err := validateRunnerTargetOptions(options.SkipStaleBase, options.Target); err != nil {
		return false, err
	}
	if err := runnerSync(options.Remote); err != nil {
		return false, err
	}
	// The scan below decides only (subject, pipeline, commit): it never
	// reads a run log, so collectEvents must drop verified attachment
	// bytes exactly as the list reads do; without this, every historical
	// log is read whole and held for the whole scan.
	defer releaseAttachmentsDuring()()
	events, err := collectEvents()
	if err != nil {
		return false, err
	}
	identity, err := loadIdentity()
	if err != nil {
		return false, err
	}
	lineage, err := buildLineageIndex(events)
	if err != nil {
		return false, err
	}
	var firstError error
	for index := range events {
		request := &events[index]
		if request.Event.Kind != "run.request" || request.Event.Automatic != nil || request.Event.Pipeline != options.Pipeline || request.Event.Actor != options.AcceptedActor {
			continue
		}
		if withdrawal := findRunWithdrawal(events, request.ID); withdrawal != nil {
			runnerLog("Runner skipped %s: withdrawn by requester (%s)", shortID(request.ID), shortID(withdrawal.ID))
			continue
		}
		alreadyRan := false
		for _, result := range currentRunResults(events, request.ID) {
			if result.Event.Actor == identity.Actor {
				alreadyRan = true
				break
			}
		}
		if alreadyRan {
			continue
		}
		reason, err := runnerSkipReason(events, lineage, request)
		if err == nil && reason == "" && options.SkipStaleBase {
			var target string
			target, err = observeRunnerTarget(ctx, options.Remote, options.Target)
			if err == nil {
				proposal, _ := lineage.candidate(request.Event.Subject)
				if target != proposal.Event.Base {
					reason = "stale base: remote target differs from signed proposal base"
				}
			}
		}
		if err != nil {
			runnerError("skipped %s: %v", shortID(request.ID), err)
			if firstError == nil {
				firstError = err
			}
			continue
		}
		if reason != "" {
			runnerLog("Runner skipped %s: %s", shortID(request.ID), reason)
			continue
		}
		runnerLog("Runner accepted request %s from %s for pipeline %s", shortID(request.ID), shortID(request.Event.Actor), oneLine(request.Event.Pipeline))
		stored, held, err := executeRunRequestUnderRunLock(ctx, events, request, identity, options)
		if err != nil {
			runnerError("skipped %s: %v", shortID(request.ID), err)
			if firstError == nil {
				firstError = err
			}
			continue
		}
		if held {
			runnerLog("Runner held request %s: a measured run holds %s", shortID(request.ID), options.RunHold)
			return false, nil
		}
		runnerLog("Runner recorded %s result %s with %s backend", stored.Event.Outcome, shortID(stored.ID), options.Backend.Name())
		if err := runnerSync(options.Remote); err != nil {
			return true, err
		}
		return true, nil
	}
	if firstError != nil {
		return false, firstError
	}
	if options.ReportNoPending {
		runnerLog("No pending %s requests from actor %s.", oneLine(options.Pipeline), shortID(options.AcceptedActor))
	}
	return false, nil
}

func runnerWatch(options runnerOptions) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	runnerLog("Watching %s for pipeline %s requests from actor %s with %s backend", safeDiagnostic(options.Remote), oneLine(options.Pipeline), shortID(options.AcceptedActor), options.Backend.Name())
	for {
		ran, err := runnerOnceContext(ctx, options)
		if err != nil {
			if ctx.Err() != nil {
				runnerLog("Runner stopped.")
				return nil
			}
			runnerError("%v", err)
			ran = false
		}
		if ran {
			continue
		}
		timer := time.NewTimer(options.Interval)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			runnerLog("Runner stopped.")
			return nil
		case <-timer.C:
		}
	}
}

func runnerLog(format string, args ...any) {
	fmt.Printf("%s %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

func runnerError(format string, args ...any) {
	fmt.Fprintf(os.Stderr, "%s hn runner: %s\n", time.Now().UTC().Format(time.RFC3339), fmt.Sprintf(format, args...))
}

func runnerSync(remote string) error {
	started := time.Now()
	runnerLog("Runner sync started for %s", safeDiagnostic(remote))
	err := cmdSync([]string{remote})
	if err != nil {
		runnerLog("Runner sync failed for %s after %s", safeDiagnostic(remote), time.Since(started).Round(time.Millisecond))
	} else {
		runnerLog("Runner sync completed for %s after %s", safeDiagnostic(remote), time.Since(started).Round(time.Millisecond))
	}
	return err
}

func runAutomaticRunner(action string, args []string) error {
	flags := quietFlags(action)
	remote := flags.String("remote", "origin", "Git remote to synchronize")
	interval := flags.Duration("interval", 30*time.Second, "poll interval")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *interval < time.Second || *remote == "" || strings.HasPrefix(*remote, "-") {
		return fmt.Errorf("invalid automatic runner options")
	}
	path, err := automaticLedgerPath()
	if err != nil {
		return err
	}
	if _, err := readAutomaticLedger(path); err != nil {
		return fmt.Errorf("register the automatic runner before starting it: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	for {
		err := runnerSync(*remote)
		if err == nil {
			err = automaticSchedule("observe", "")
		}
		if err == nil {
			var ran bool
			ran, err = automaticRunOnce(ctx)
			if ran && err == nil {
				err = runnerSync(*remote)
			}
		}
		if action == "automatic-once" {
			return err
		}
		if err != nil {
			runnerError("automatic checks: %v", err)
		}
		timer := time.NewTimer(*interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}
