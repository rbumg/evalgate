// Command evalgate runs golden-dataset evals against an OpenAI-compatible
// endpoint and gates on regression against a committed baseline.
//
// Exit codes: 0 pass, 1 regression or failed required case, 2 infrastructure
// or usage error.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/rbumg/evalgate/internal/baseline"
	"github.com/rbumg/evalgate/internal/config"
	"github.com/rbumg/evalgate/internal/llm"
	"github.com/rbumg/evalgate/internal/report"
	"github.com/rbumg/evalgate/internal/runner"
)

var version = "dev"

const usage = `evalgate — eval regression gates for CI

Usage:
  evalgate run [flags] [suite files or dirs ...]   run suites and gate on the baseline
  evalgate validate [suite files or dirs ...]      parse and validate suites
  evalgate version

Run "evalgate run -h" for flags.
`

func main() {
	os.Exit(realMain(os.Args[1:]))
}

func realMain(args []string) int {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, usage)
		return 2
	}
	switch args[0] {
	case "run":
		return cmdRun(args[1:])
	case "validate":
		return cmdValidate(args[1:])
	case "version":
		fmt.Println("evalgate", version)
		return 0
	case "-h", "--help", "help":
		fmt.Print(usage)
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func cmdValidate(args []string) int {
	fs := flag.NewFlagSet("validate", flag.ExitOnError)
	fs.Parse(args)
	paths := fs.Args()
	if len(paths) == 0 {
		paths = []string{"evals"}
	}
	suites, err := config.Load(paths)
	if err != nil {
		fmt.Fprintln(os.Stderr, "evalgate:", err)
		return 2
	}
	total := 0
	for _, s := range suites {
		total += len(s.Cases)
		fmt.Printf("suite %s: %d cases\n", s.Name, len(s.Cases))
	}
	fmt.Printf("ok: %d suites, %d cases\n", len(suites), total)
	return 0
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	var (
		endpoint       = fs.String("endpoint", "https://api.openai.com/v1", "base URL of the OpenAI-compatible endpoint")
		model          = fs.String("model", "", "model to evaluate (required)")
		apiKeyEnv      = fs.String("api-key-env", "OPENAI_API_KEY", "environment variable holding the endpoint API key")
		judgeEndpoint  = fs.String("judge-endpoint", "", "base URL for the judge model (default: same as --endpoint)")
		judgeModel     = fs.String("judge-model", "", "judge model for llm_judge checks (default: same as --model)")
		judgeKeyEnv    = fs.String("judge-api-key-env", "", "environment variable holding the judge API key (default: same as --api-key-env)")
		baselinePath   = fs.String("baseline", "baseline.json", "path to the baseline file")
		updateBaseline = fs.Bool("update-baseline", false, "write the baseline instead of gating against it")
		tolerance      = fs.Float64("tolerance", 0.01, "allowed aggregate score drop before failing")
		repeat         = fs.Int("repeat", 1, "runs per case, aggregated to damp flakiness")
		aggregate      = fs.String("aggregate", "mean", "score aggregation across repeats: mean or median")
		concurrency    = fs.Int("concurrency", 4, "parallel cases")
		rps            = fs.Float64("rps", 0, "max requests/second to the target endpoint (0 = unlimited)")
		maxRetries     = fs.Int("max-retries", 3, "retries per request on 429/5xx")
		temperature    = fs.Float64("temperature", 0, "sampling temperature")
		seedFlag       = fs.String("seed", "", "deterministic seed passed through when the endpoint supports it")
		timeout        = fs.Duration("timeout", 2*time.Minute, "per-request timeout")
		format         = fs.String("format", "table", "output format: table, markdown, or json")
		output         = fs.String("output", "", "write the report to this file instead of stdout")
	)
	fs.Parse(args)

	fail := func(err error) int {
		fmt.Fprintln(os.Stderr, "evalgate:", err)
		return 2
	}

	if *model == "" {
		return fail(errors.New("--model is required"))
	}
	if *aggregate != "mean" && *aggregate != "median" {
		return fail(fmt.Errorf("--aggregate must be mean or median, got %q", *aggregate))
	}
	var seed *int64
	if *seedFlag != "" {
		n, err := strconv.ParseInt(*seedFlag, 10, 64)
		if err != nil {
			return fail(fmt.Errorf("--seed must be an integer: %w", err))
		}
		seed = &n
	}

	paths := fs.Args()
	if len(paths) == 0 {
		paths = []string{"evals"}
	}
	suites, err := config.Load(paths)
	if err != nil {
		return fail(err)
	}

	httpClient := &http.Client{Timeout: *timeout}
	target := &llm.Client{
		BaseURL:     *endpoint,
		APIKey:      os.Getenv(*apiKeyEnv),
		Model:       *model,
		Temperature: *temperature,
		Seed:        seed,
		MaxRetries:  *maxRetries,
		HTTPClient:  httpClient,
	}

	jEndpoint := *judgeEndpoint
	if jEndpoint == "" {
		jEndpoint = *endpoint
	}
	jModel := *judgeModel
	if jModel == "" {
		jModel = *model
	}
	jKeyEnv := *judgeKeyEnv
	if jKeyEnv == "" {
		jKeyEnv = *apiKeyEnv
	}
	judge := &llm.Client{
		BaseURL:    jEndpoint,
		APIKey:     os.Getenv(jKeyEnv),
		Model:      jModel,
		MaxRetries: *maxRetries,
		HTTPClient: httpClient,
	}

	// Prior baseline, if any. Missing files are fine: first run, or
	// --update-baseline creating one.
	var base *baseline.File
	baseResponses := map[string]string{}
	if b, err := baseline.Load(*baselinePath); err == nil {
		base = &b
		baseResponses = b.Responses()
	} else if !errors.Is(err, os.ErrNotExist) {
		return fail(err)
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	results := runner.Run(ctx, suites, target, judge, baseResponses, runner.Options{
		Concurrency: *concurrency,
		RPS:         *rps,
		Repeat:      *repeat,
		Aggregate:   *aggregate,
	})
	if len(results.Errors) > 0 {
		for _, e := range results.Errors {
			fmt.Fprintln(os.Stderr, "evalgate: error:", e)
		}
		return 2
	}

	if *updateBaseline {
		if err := baseline.FromResults(results).Save(*baselinePath); err != nil {
			return fail(err)
		}
		fmt.Printf("wrote %s (aggregate %.4f, %d suites)\n", *baselinePath, results.Aggregate, len(results.Suites))
		return 0
	}

	cmp := baseline.Compare(results, base, *tolerance)

	var rendered string
	switch *format {
	case "table":
		rendered = report.Text(results, cmp)
	case "markdown":
		rendered = report.Markdown(results, cmp)
	case "json":
		data, err := report.JSON(results, cmp)
		if err != nil {
			return fail(err)
		}
		rendered = string(data) + "\n"
	default:
		return fail(fmt.Errorf("--format must be table, markdown, or json, got %q", *format))
	}

	if *output != "" {
		if err := os.WriteFile(*output, []byte(rendered), 0o644); err != nil {
			return fail(err)
		}
	} else {
		fmt.Print(rendered)
	}

	if cmp.Failed {
		return 1
	}
	return 0
}
