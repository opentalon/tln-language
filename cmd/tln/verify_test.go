package main

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

const verifyPolicy = `
rule "Swap is fine" {
  for records where type == "tool_call" and attr "tool.name" == "plan.swap_session"
  allow "plan.swap_session"
}

rule "No swap on rest day" {
  for records where type == "tool_call"
    and attr "tool.name" == "plan.swap_session"
    and attr "day.type" == "rest"
  block "plan.swap_session"
}

rule "Legacy cap" {
  for records where type == "tool_call" and attr "arg.load" > 10 and attr "arg.load" < 5
  block "plan.set_weekly_load"
}
`

func writeVerifyFixture(t *testing.T, src string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "policy.tln")
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestVerifyCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := verifyMain([]string{writeVerifyFixture(t, verifyPolicy)}, &stdout, &stderr)
	want := `CONFLICT  "Swap is fine" allows plan.swap_session
          "No swap on rest day" blocks plan.swap_session
          counterexample (shrunk):
            record 1 type "tool_call"
            attr 1 "tool.name" "plan.swap_session"
            attr 1 "day.type" "rest"
DEAD      "Legacy cap" can never fire (no firing found in 8 candidate records)
2 issues
`
	if code != 1 || stdout.String() != want {
		t.Fatalf("exit %d, stdout:\n%s\nstderr:\n%s\nwant exit 1, stdout:\n%s", code, stdout.String(), stderr.String(), want)
	}
}

func TestVerifyCommandExitCodes(t *testing.T) {
	var stdout, stderr bytes.Buffer
	clean := `rule "Fine" {
  for records where type == "tool_call" and attr "x" > 1
  allow "x"
}
`
	if code := verifyMain([]string{writeVerifyFixture(t, clean)}, &stdout, &stderr); code != 0 || stdout.String() != "no issues\n" {
		t.Fatalf("clean: exit %d, stdout %q", code, stdout.String())
	}
	if code := verifyMain([]string{writeVerifyFixture(t, `rule "x" {`)}, &stdout, &stderr); code != 2 {
		t.Fatalf("compile error: exit %d, want 2", code)
	}
	if code := verifyMain(nil, &stdout, &stderr); code != 2 {
		t.Fatalf("no file: exit %d, want 2", code)
	}
}
