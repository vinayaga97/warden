// Command warden is the single binary behind both surfaces:
//
//	warden scan [flags] DIR        CI gate (exit 0 pass, 1 policy failure, 2 error)
//	warden serve [flags]           HTTP API used by the Cloudflare Workflow
//	warden rules                   print the rule catalog
//	warden eval analyzer [flags]   rule precision/recall on labelled fixtures
//	warden eval agent [flags]      scenario evals against the agent endpoint
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sort"
	"strconv"
	"syscall"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/vinayaga97/warden/analyzer/internal/agenteval"
	"github.com/vinayaga97/warden/analyzer/internal/engine"
	"github.com/vinayaga97/warden/analyzer/internal/evals"
	"github.com/vinayaga97/warden/analyzer/internal/policy"
	"github.com/vinayaga97/warden/analyzer/internal/rules"
	"github.com/vinayaga97/warden/analyzer/internal/sarif"
	"github.com/vinayaga97/warden/analyzer/internal/server"
	"github.com/vinayaga97/warden/analyzer/internal/snapshot"
	"github.com/vinayaga97/warden/analyzer/internal/source"
)

const usage = `usage:
  warden scan [--policy FILE] [--waivers FILE] [--format text|json|sarif] DIR
  warden serve [--addr :8080] [--max-concurrent 4]
  warden rules
  warden eval analyzer [--cases DIR] [--json FILE]
  warden eval agent --endpoint URL [--cases DIR] [--trials 3] [--json FILE]`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	code := 0
	switch os.Args[1] {
	case "scan":
		code, err = cmdScan(os.Args[2:])
	case "serve":
		err = cmdServe(os.Args[2:])
	case "rules":
		err = cmdRules()
	case "eval":
		code, err = cmdEval(os.Args[2:])
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "warden:", err)
		os.Exit(2)
	}
	os.Exit(code)
}

func loadPolicy(path string) (*policy.Policy, error) {
	if path == "" {
		return policy.Default(), nil
	}
	return policy.Load(path)
}

func cmdScan(args []string) (int, error) {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	policyPath := fs.String("policy", "", "policy YAML (default: embedded default policy)")
	waiversPath := fs.String("waivers", "", "waivers YAML/JSON list")
	format := fs.String("format", "text", "text | json | sarif")
	if err := fs.Parse(args); err != nil {
		return 0, err
	}
	dir := "."
	if fs.NArg() > 0 {
		dir = fs.Arg(0)
	}
	pol, err := loadPolicy(*policyPath)
	if err != nil {
		return 0, err
	}
	var waivers []policy.Waiver
	if *waiversPath != "" {
		data, err := os.ReadFile(*waiversPath)
		if err != nil {
			return 0, err
		}
		if err := yaml.Unmarshal(data, &waivers); err != nil {
			return 0, fmt.Errorf("waivers: %w", err)
		}
	}
	snap, err := snapshot.FromDir(dir, snapshot.DefaultLimits)
	if err != nil {
		return 0, err
	}
	rep, err := engine.Run(context.Background(), snap, pol, waivers, engine.Options{})
	if err != nil {
		return 0, err
	}
	switch *format {
	case "json":
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		err = enc.Encode(rep)
	case "sarif":
		err = sarif.Write(os.Stdout, rep)
	default:
		writeText(os.Stdout, rep)
	}
	if err != nil {
		return 0, err
	}
	if !rep.Pass {
		return 1, nil
	}
	return 0, nil
}

func writeText(w io.Writer, rep *engine.Report) {
	for _, f := range rep.Findings {
		loc := f.Path
		if loc == "" {
			loc = "(repo)"
		} else if f.Line > 0 {
			loc += ":" + strconv.Itoa(f.Line)
		}
		tag := string(f.Severity)
		if f.Waived {
			tag = "waived"
		}
		fmt.Fprintf(w, "%-8s %-26s %s  %s\n", tag, f.RuleID, loc, f.Message)
	}
	for _, re := range rep.RuleErrors {
		fmt.Fprintf(w, "RULE ERROR %s: %s\n", re.RuleID, re.Error)
	}
	status := "PASS"
	if !rep.Pass {
		status = "FAIL"
	}
	fmt.Fprintf(w, "\n%s  policy=%s@v%d files=%d errors=%d warnings=%d info=%d waived=%d (%dms)\n",
		status, rep.Policy, rep.PolicyVersion, rep.FilesScanned, rep.Summary.Errors, rep.Summary.Warnings,
		rep.Summary.Infos, rep.Summary.Waived, rep.DurationMs)
}

func cmdServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	addr := fs.String("addr", envOr("ADDR", ":8080"), "listen address")
	maxConc := fs.Int("max-concurrent", envInt("MAX_CONCURRENT_SCANS", 4), "max concurrent scans before 503")
	policyPath := fs.String("policy", os.Getenv("WARDEN_POLICY"), "policy YAML")
	if err := fs.Parse(args); err != nil {
		return err
	}
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	pol, err := loadPolicy(*policyPath)
	if err != nil {
		return err
	}
	gh := source.NewGitHub(os.Getenv("GITHUB_TOKEN"))
	srv := &http.Server{
		Addr:              *addr,
		Handler:           server.New(gh, pol, log, *maxConc).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      3 * time.Minute,
		IdleTimeout:       60 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	errc := make(chan error, 1)
	go func() {
		log.Info("analyzer listening", "addr", *addr, "policy", pol.Name, "policyVersion", pol.Version, "maxConcurrent", *maxConc)
		errc <- srv.ListenAndServe()
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		// Containers receive SIGTERM before being stopped: drain in-flight scans.
		log.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer cancel()
		return srv.Shutdown(shutdownCtx)
	}
	return nil
}

func cmdRules() error {
	pol := policy.Default()
	ids := make([]string, 0)
	for _, r := range rules.All() {
		ids = append(ids, r.Meta().ID)
	}
	sort.Strings(ids)
	for _, id := range ids {
		r, _ := rules.Get(id)
		m := r.Meta()
		sev := pol.Rules[id].Severity
		if sev == "" {
			sev = m.DefaultSeverity
		}
		fmt.Printf("%-26s %-8s %s\n", id, sev, m.Title)
	}
	return nil
}

func cmdEval(args []string) (int, error) {
	if len(args) == 0 {
		return 0, errors.New("eval: expected 'analyzer' or 'agent'")
	}
	switch args[0] {
	case "analyzer":
		fs := flag.NewFlagSet("eval analyzer", flag.ContinueOnError)
		cases := fs.String("cases", "internal/evals/testdata/cases", "cases directory")
		jsonOut := fs.String("json", "", "write JSON results to FILE")
		if err := fs.Parse(args[1:]); err != nil {
			return 0, err
		}
		cs, err := evals.LoadCases(*cases)
		if err != nil {
			return 0, err
		}
		res, err := evals.Run(context.Background(), cs, policy.Default(), evals.DefaultThresholds)
		if err != nil {
			return 0, err
		}
		res.WriteTable(os.Stdout)
		if err := writeJSONFile(*jsonOut, res); err != nil {
			return 0, err
		}
		if !res.Pass {
			return 1, nil
		}
		return 0, nil
	case "agent":
		fs := flag.NewFlagSet("eval agent", flag.ContinueOnError)
		endpoint := fs.String("endpoint", envOr("WARDEN_EVAL_ENDPOINT", "http://localhost:5173/eval/turn"), "agent eval endpoint")
		cases := fs.String("cases", "../evals/agent", "agent cases directory")
		trials := fs.Int("trials", 3, "trials per case")
		judge := fs.Bool("judge", true, "run the LLM judge for rubric scoring")
		jsonOut := fs.String("json", "", "write JSON results to FILE")
		if err := fs.Parse(args[1:]); err != nil {
			return 0, err
		}
		cs, err := agenteval.LoadCases(*cases)
		if err != nil {
			return 0, err
		}
		runner := agenteval.NewRunner(*endpoint, os.Getenv("EVAL_TOKEN"))
		res, err := runner.Run(context.Background(), cs, agenteval.Options{Trials: *trials, Judge: *judge})
		if err != nil {
			return 0, err
		}
		res.WriteTable(os.Stdout)
		if err := writeJSONFile(*jsonOut, res); err != nil {
			return 0, err
		}
		if !res.Pass {
			return 1, nil
		}
		return 0, nil
	}
	return 0, fmt.Errorf("eval: unknown suite %q", args[0])
}

func writeJSONFile(path string, v any) error {
	if path == "" {
		return nil
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

func envOr(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string, def int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return def
}
