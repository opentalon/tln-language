package main

import (
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"

	"github.com/opentalon/tln-language/internal/diagnostic"
	"github.com/opentalon/tln-language/pkg/tln"
)

const verifyUsage = "usage: tln verify [--budget N] <file.tln>"

func runVerify() {
	os.Exit(verifyMain(os.Args[2:], os.Stdout, os.Stderr))
}

// verifyMain runs `tln verify` and returns its exit code: 0 no issues,
// 1 issues found, 2 usage or compile error.
func verifyMain(args []string, stdout, stderr io.Writer) int {
	var path string
	budget := tln.DefaultVerifyBudget
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--budget" && i+1 < len(args):
			n, err := strconv.Atoi(args[i+1])
			if err != nil || n <= 0 {
				fmt.Fprintf(stderr, "tln verify: --budget wants a positive integer, got %q\n", args[i+1])
				return diagnostic.ExitUsage
			}
			budget = n
			i++
		case strings.HasPrefix(a, "-") || path != "":
			fmt.Fprintln(stderr, verifyUsage)
			return diagnostic.ExitUsage
		default:
			path = a
		}
	}
	if path == "" {
		fmt.Fprintln(stderr, verifyUsage)
		return diagnostic.ExitUsage
	}

	src, err := os.ReadFile(path)
	if err != nil {
		fmt.Fprintf(stderr, "tln verify: %v\n", err)
		return diagnostic.ExitUsage
	}
	report, err := tln.Verify(string(src), tln.WithFilename(path), tln.WithVerifyBudget(budget))
	if err != nil {
		// A *tln.CompileError lists its diagnostics; exit 2 either way.
		fmt.Fprintln(stderr, err)
		return diagnostic.ExitUsage
	}
	printVerifyReport(stdout, report)
	if len(report.Findings) > 0 {
		return diagnostic.ExitError
	}
	return 0
}

func printVerifyReport(w io.Writer, report *tln.VerifyReport) {
	for _, s := range report.Skipped {
		fmt.Fprintf(w, "SKIPPED   rule %q: %s\n", s.Rule, s.Reason)
	}
	for _, f := range report.Findings {
		switch f.Kind {
		case tln.FindingConflict:
			fmt.Fprintf(w, "CONFLICT  %q allows %s\n", f.Rules[1], f.Target)
			fmt.Fprintf(w, "          %q blocks %s\n", f.Rules[0], f.Target)
			fmt.Fprintln(w, "          counterexample (shrunk):")
			for _, line := range tln.GivenLines(f.Counterexample) {
				fmt.Fprintf(w, "            %s\n", line)
			}
		case tln.FindingDead:
			records := "candidate records"
			if !f.Exhaustive {
				records = "sampled candidate records"
			}
			if f.Defeated {
				fmt.Fprintf(w, "DEAD      %q never fires: every match is defeated (no surviving firing in %d %s)\n", f.Rules[0], f.Candidates, records)
			} else {
				fmt.Fprintf(w, "DEAD      %q can never fire (no firing found in %d %s)\n", f.Rules[0], f.Candidates, records)
			}
		}
	}
	switch n := len(report.Findings); n {
	case 0:
		fmt.Fprintln(w, "no issues")
	case 1:
		fmt.Fprintln(w, "1 issue")
	default:
		fmt.Fprintf(w, "%d issues\n", n)
	}
}
