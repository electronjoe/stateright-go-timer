package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	sr "github.com/ANRGUSC/stateright-frontends/go"
	"github.com/electronjoe/stateright-go-timer/internal/rt"
	"github.com/electronjoe/stateright-go-timer/internal/rt/registry"
	"github.com/electronjoe/stateright-go-timer/internal/scenarios"
)

func main() {
	revFlag := flag.String("rev", "all", "upstream revision: all, go1230, cl611496, cl617497, cl620136, cl621616")
	scenarioFlag := flag.String("scenario", "all", "comma-separated scenario names or 'all'")
	backendFlag := flag.String("backend", "both", "backend: tl, upstream, or both")
	recordDir := flag.String("record-dir", "", "optional directory to write SR_RECORD JSON files")
	timeoutSec := flag.Int("timeout", 120, "per-scenario timeout in seconds")
	strictFlag := flag.Bool("strict", false, "exit non-zero if any property is Violated or Inconclusive")
	ctlStarOnlyFlag := flag.Bool("ctlstar-only", false, "run native Stateright-TL v0.4 CTL* properties only (forces -backend tl)")
	summaryOnly := flag.Bool("summary", false, "print compact summary matrix at the end")
	flag.Parse()

	var backend sr.Backend
	switch *backendFlag {
	case "tl", "stateright-tl":
		backend = sr.TL
	case "upstream", "stateright":
		backend = sr.Upstream
	case "both":
		backend = sr.Both
	default:
		fmt.Fprintf(os.Stderr, "unknown backend %q\n", *backendFlag)
		os.Exit(2)
	}
	if *ctlStarOnlyFlag {
		backend = sr.TL
	}

	var revs []rt.Factory
	if *revFlag == "all" {
		revs = registry.All()
	} else {
		for _, name := range strings.Split(*revFlag, ",") {
			f, err := registry.ByName(strings.TrimSpace(name))
			if err != nil {
				fmt.Fprintf(os.Stderr, "%v\n", err)
				os.Exit(2)
			}
			revs = append(revs, f)
		}
	}

	scenFilter := map[string]bool{}
	if *scenarioFlag != "all" {
		for _, name := range strings.Split(*scenarioFlag, ",") {
			scenFilter[strings.TrimSpace(name)] = true
		}
	}

	type cell struct {
		status string
		states int
	}
	matrix := map[string]map[string]cell{}
	var scenNames []string

	matched := 0
	failures := 0
	for _, rf := range revs {
		matrix[rf.Meta.Name] = map[string]cell{}
		allScens := scenarios.AllForRevision(rf)
		for _, sc := range allScens {
			if len(scenFilter) > 0 && !scenFilter[sc.Name] {
				continue
			}
			if *ctlStarOnlyFlag && len(sc.CTLStarProperties) == 0 {
				continue
			}
			matched++
			if rf.Meta.Name == revs[0].Meta.Name {
				scenNames = append(scenNames, sc.Name)
			}
			recPath := ""
			if *recordDir != "" {
				if err := os.MkdirAll(*recordDir, 0o755); err != nil {
					fmt.Fprintf(os.Stderr, "mkdir record-dir: %v\n", err)
					os.Exit(1)
				}
				recPath = filepath.Join(*recordDir, fmt.Sprintf("%s__%s.json", rf.Meta.Name, sc.Name))
			}
			ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*timeoutSec)*time.Second)
			rep, elapsed, err := scenarios.RunScenario(ctx, sc, backend, recPath, *ctlStarOnlyFlag)
			cancel()
			if err != nil {
				fmt.Fprintf(os.Stderr, "ERROR running %s/%s: %v\n", rf.Meta.Name, sc.Name, err)
				os.Exit(1)
			}
			if !*summaryOnly {
				scenarios.PrintReport(sc, rep, elapsed)
			}
			status := "PASS"
			for _, r := range rep.Results {
				if r.Verdict == sr.Violated {
					failures++
					status = fmt.Sprintf("FAIL(%s)", r.Name)
					break
				}
				if r.Verdict == sr.Inconclusive {
					failures++
					status = fmt.Sprintf("INCONC(%s)", r.Name)
					break
				}
			}
			states := 0
			if rep.Complete != nil {
				states = rep.Complete.States
			}
			matrix[rf.Meta.Name][sc.Name] = cell{status: status, states: states}
		}
	}

	if matched == 0 {
		fmt.Fprintf(os.Stderr, "no scenario matched rev=%q scenario=%q\n", *revFlag, *scenarioFlag)
		os.Exit(2)
	}

	fmt.Println("\n==================== REVISION x SCENARIO MATRIX ====================")
	fmt.Printf("%-10s", "REVISION")
	for _, sn := range scenNames {
		fmt.Printf(" | %-30s", sn)
	}
	fmt.Println()
	fmt.Println(strings.Repeat("-", 10+len(scenNames)*33))
	for _, rf := range revs {
		fmt.Printf("%-10s", rf.Meta.Name)
		for _, sn := range scenNames {
			c := matrix[rf.Meta.Name][sn]
			fmt.Printf(" | %-30s", fmt.Sprintf("%s [%d]", c.status, c.states))
		}
		fmt.Println()
	}

	if *strictFlag && failures > 0 {
		fmt.Fprintf(os.Stderr, "\nSTRICT CHECK FAILED: %d property violation(s)/inconclusive result(s)\n", failures)
		os.Exit(1)
	}
}
