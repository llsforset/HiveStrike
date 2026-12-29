package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// AllBuiltInTasks returns the full 26-task collaboration benchmark:
//   - 20 Core tasks (10 WFA + 10 SEC fast architectural regression tasks)
//   - 6 Hard tasks (3 WFA-Hard + 3 SEC-Hard deep-water high-pressure tasks)
func AllBuiltInTasks() []CollabTask {
	out := make([]CollabTask, 0, 26)
	for _, t := range buildWFATasks() {
		if t.Tier == "" {
			t.Tier = TierCore
		}
		out = append(out, t)
	}
	for _, t := range buildSECTasks() {
		if t.Tier == "" {
			t.Tier = TierCore
		}
		out = append(out, t)
	}
	for _, t := range buildHardTasks() {
		if t.Tier == "" {
			t.Tier = TierHard
		}
		out = append(out, t)
	}
	return out
}

func selectTasks(all []CollabTask, suiteFilter, tierFilter, taskFilter string) ([]CollabTask, error) {
	suiteFilter = strings.ToLower(strings.TrimSpace(suiteFilter))
	tierFilter = strings.ToLower(strings.TrimSpace(tierFilter))
	var wantedIDs []string
	if strings.TrimSpace(taskFilter) != "" {
		for _, p := range strings.Split(taskFilter, ",") {
			if id := strings.ToLower(strings.TrimSpace(p)); id != "" {
				wantedIDs = append(wantedIDs, id)
			}
		}
	}
	var out []CollabTask
	for _, t := range all {
		tTier := t.Tier
		if tTier == "" {
			tTier = TierCore
		}
		if suiteFilter != "" && suiteFilter != "all" && string(t.Suite) != suiteFilter {
			continue
		}
		if tierFilter != "" && tierFilter != "all" && string(tTier) != tierFilter {
			continue
		}
		if len(wantedIDs) > 0 && !slices.Contains(wantedIDs, strings.ToLower(t.ID)) {
			continue
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no tasks matched -suite=%q -tier=%q -task=%q", suiteFilter, tierFilter, taskFilter)
	}
	return out, nil
}

func execute(ctx context.Context) error {
	listOnly := flag.Bool("list", false, "list all benchmark tasks, provenance, and collaboration bottlenecks")
	verifySelf := flag.Bool("verify-self", false, "run deterministic 0->100 reference verification on selected tasks (no LLM required)")
	suite := flag.String("suite", "all", "task suite to run: all | wfa | sec")
	tier := flag.String("tier", "all", "difficulty tier to run: all | core | hard")
	taskIDs := flag.String("task", "", "comma-separated task IDs to run (empty = all in suite/tier)")
	armFlag := flag.String("arm", "both", "comparison arm: both (Iso-Budget Solo vs Squad) | squad | solo")
	fetchWFA := flag.String("fetch-wfa", "", "optional comma-separated official upstream WorkflowArena OPS IDs (e.g. WFA-OPS-001,WFA-OPS-009,WFA-OPS-015)")
	cacheDir := flag.String("cache-dir", filepath.Join(os.TempDir(), "blacklance-wfa-cache"), "local cache dir for -fetch-wfa upstream packages")
	baseCfg := flag.String("config", "config.tsecbench.yaml", "production BlackLance YAML config to inherit models & features from")
	gateway := flag.String("gateway", envOr("LLM_GATEWAY_URL", "https://modelservice.jdcloud.com/v1"), "OpenAI-compatible LLM gateway URL")
	modelName := flag.String("model", os.Getenv("BLACKLANCE_MODEL"), "optional model override (empty uses models from -config, e.g. jd/deepseek-v4.1-flash-1214)")
	fastModel := flag.String("fast-model", "", "optional model ID for fast scout tier")
	apiKeyEnv := flag.String("api-key-env", "BLACKLANCE_MODEL_KEY", "environment variable holding model API key")
	budget := flag.Duration("budget", 0, "override per-task wall-clock budget (0 uses each task's default)")
	tokenCap := flag.Int64("token-cap", 1500000, "per-task Iso-Token cap applied identically to solo and squad arms")
	maxOps := flag.Int("max-operators", 8, "maximum concurrent operators ceiling (1+7 orthogonal scaling) in squad arm")
	ctfWFAAdapter := flag.Bool("ctf-wfa-adapter", true, "enable CTF-to-WFA workspace adapter and upgraded collaboration governance on WFA tasks")
	keepDir := flag.String("keep-dir", "", "optional directory to retain per-task blacklance.db and operator transcripts")
	scoreOnly := flag.String("score-ndjson", "", "optional existing NDJSON results path to aggregate into Markdown report without re-running")
	outPath := flag.String("out", "", "optional output NDJSON file path (defaults to stdout)")
	summaryMD := flag.String("summary-md", "", "optional path to write Chinese Markdown collaboration scorecard")
	quiet := flag.Bool("quiet", false, "suppress live engine log lines during benchmark run")
	batch := flag.Bool("wfa-batch", false, "run a local WFA document batch with a shared deadline and checkpoint directory")
	window := flag.Duration("batch-time", 8*time.Hour, "WFA batch wall-clock limit")
	helpers := flag.Int("batch-helpers", maxSheetHelpers, fmt.Sprintf("WFA assistants per document (0-%d), excluding the writer", maxSheetHelpers))
	officeSeed := flag.Int64("wfa-office-seed", 0, "positive seed selects the four local WFA office documents in batch mode")
	mode := flag.String("wfa-mode", modeAdaptive, "WFA collaboration: adaptive, solo, central, board, discussion")
	batchCap := flag.Int64("batch-token-cap", 10000000, "total WFA token allowance including reviewers")
	resume := flag.Bool("batch-resume", false, "resume the WFA batch in -keep-dir without resetting its deadline")
	flag.Parse()
	if *resume && !*batch {
		return fmt.Errorf("-batch-resume requires -wfa-batch")
	}
	var batchPolicy wfaPolicy
	if *batch {
		// The legacy flag includes the owner. Keep it unambiguous on resume.
		var totalSet, helpersSet bool
		flag.Visit(func(f *flag.Flag) {
			totalSet = totalSet || f.Name == "max-operators"
			helpersSet = helpersSet || f.Name == "batch-helpers"
		})
		if *helpers < 0 || *helpers > maxSheetHelpers || (totalSet && helpersSet) {
			return fmt.Errorf("use -batch-helpers 0..%d or -max-operators 1..%d, not both", maxSheetHelpers, maxSheetWorkers)
		}
		if !totalSet {
			*maxOps = 1 + *helpers
		}
		if (*suite != "wfa" && *suite != "all") || *fetchWFA != "" || (*armFlag != "squad" && *armFlag != "both") || *budget != 0 || *summaryMD != "" || *scoreOnly != "" {
			return fmt.Errorf("-wfa-batch supports built-in WFA documents only, use -batch-time and -out")
		}
		batchPolicy = wfaPolicy{OfficeSeed: *officeSeed, Mode: *mode, PerDoc: *maxOps, Window: *window, TokenCap: *batchCap, DocumentCap: *tokenCap}
		if err := batchPolicy.validateCapacity(); err != nil {
			return err
		}
		*suite = "wfa"
	}

	loadDotEnvIfPresent(".env")

	if strings.TrimSpace(*scoreOnly) != "" {
		return renderExistingNDJSON(*scoreOnly, *summaryMD)
	}

	tasks := AllBuiltInTasks()
	if *officeSeed != 0 {
		if *officeSeed < 1 || *officeSeed > 2147483646 {
			return fmt.Errorf("office seed must be an integer from 1 to 2147483646")
		}
		tasks = officeTasks(*officeSeed)
	}
	if strings.TrimSpace(*fetchWFA) != "" {
		ids := strings.Split(*fetchWFA, ",")
		upTasks, err := FetchUpstreamWFATasks(ctx, *cacheDir, ids)
		if err != nil {
			return err
		}
		tasks = append(tasks, upTasks...)
	}

	selected, err := selectTasks(tasks, *suite, *tier, *taskIDs)
	if err != nil {
		return err
	}

	if *listOnly {
		fmt.Printf("%-24s | %-4s | %-4s | %-15s | %-22s | %-28s | %s\n",
			"TASK_ID", "TIER", "VOL", "IDEAL_TOPOLOGY", "FAULT_INJECTION", "SOURCE_BENCHMARK", "TITLE")
		fmt.Println(strings.Repeat("-", 140))
		for _, t := range selected {
			fault := string(t.Fault)
			if fault == "" {
				fault = "-"
			}
			tr := t.Tier
			if tr == "" {
				tr = TierCore
			}
			fmt.Printf("%-24s | %-4s | %-4s | %-15s | %-22s | %-28s | %s\n",
				t.ID, tr, t.Suite, t.ExpectedTopology, fault, clipStr(t.Provenance.Benchmark, 28), t.Title)
		}
		return nil
	}

	if *verifySelf {
		for i, t := range selected {
			if err := VerifyTaskSelf(ctx, t); err != nil {
				return fmt.Errorf("[FAIL %d/%d] %w", i+1, len(selected), err)
			}
			if t.ApplyReferenceSolution != nil {
				fmt.Printf("[PASS %2d/%2d] %-24s -> initial=unresolved, reference=100.0/100 (resolved=true)\n", i+1, len(selected), t.ID)
			} else {
				fmt.Printf("[PASS %2d/%2d] %-24s -> initial=unresolved, official grade_entry.py verified\n", i+1, len(selected), t.ID)
			}
		}
		fmt.Printf("All %d selected collaboration benchmark tasks passed self-verification.\n", len(selected))
		return nil
	}

	rcfg := RunConfig{
		BaseConfigPath: *baseCfg,
		GatewayURL:     *gateway,
		Model:          *modelName,
		FastModel:      *fastModel,
		APIKeyEnv:      *apiKeyEnv,
		BudgetPerTask:  *budget,
		TokenCap:       *tokenCap,
		MaxOperators:   *maxOps,
		KeepDir:          *keepDir,
		Quiet:            *quiet,
		UseCTFWFAAdapter: *ctfWFAAdapter,
	}

	if *batch {
		return runWFABatch(ctx, selected, rcfg, batchPolicy, *resume, *outPath)
	}

	var arms []string
	switch strings.ToLower(strings.TrimSpace(*armFlag)) {
	case "both":
		arms = []string{"solo", "squad"}
	case "squad", "solo":
		arms = []string{strings.ToLower(strings.TrimSpace(*armFlag))}
	default:
		return fmt.Errorf("invalid -arm %q (use both, squad, or solo)", *armFlag)
	}

	outWriter := os.Stdout
	if *outPath != "" {
		f, err := os.Create(*outPath)
		if err != nil {
			return err
		}
		defer f.Close()
		outWriter = f
	}
	enc := json.NewEncoder(outWriter)
	var records []TaskRunRecord
	for i, t := range selected {
		for j := range arms {
			// Alternate arm order across tasks to cancel out warm-cache ordering bias!
			arm := arms[(i+j)%len(arms)]
			rec := RunTaskWithEngine(ctx, t, arm, rcfg)
			records = append(records, rec)
			if err := enc.Encode(rec); err != nil {
				return err
			}
			log.Printf("[%d/%d] %s (%s): score=%.1f/100 resolved=%v ops=%d tokens=%d rework=%.1f%% elapsed=%dms",
				i+1, len(selected), t.ID, arm, rec.Eval.ContinuousScore, rec.Eval.Resolved,
				rec.Metrics.OperatorsLaunched, rec.Metrics.TotalTokens, rec.Metrics.ReworkRatePct, rec.Metrics.WallClockMS)
		}
	}

	cmp := CompareArms(records)
	md := RenderScorecardMarkdown(records, cmp)
	if *summaryMD != "" {
		if err := os.WriteFile(*summaryMD, []byte(md), 0o644); err != nil {
			return err
		}
		log.Printf("Wrote Markdown scorecard to %s", *summaryMD)
	} else if *outPath != "" {
		fmt.Print(md)
	}
	return nil
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func loadDotEnvIfPresent(path string) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(k)
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if k != "" && os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}

func renderExistingNDJSON(ndjsonPath, summaryMD string) error {
	raw, err := os.ReadFile(ndjsonPath)
	if err != nil {
		return err
	}
	var records []TaskRunRecord
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var rec TaskRunRecord
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			return err
		}
		records = append(records, rec)
	}
	md := RenderScorecardMarkdown(records, CompareArms(records))
	if summaryMD != "" {
		return os.WriteFile(summaryMD, []byte(md), 0o644)
	}
	fmt.Print(md)
	return nil
}

func clipStr(s string, maxLen int) string {
	r := []rune(s)
	if len(r) <= maxLen {
		return s
	}
	return string(r[:maxLen-1]) + "…"
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := execute(ctx); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
