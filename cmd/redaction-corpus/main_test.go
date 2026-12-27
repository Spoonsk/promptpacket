package main

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/Spoonsk/promptreceipts/internal/redaction"
	"github.com/Spoonsk/promptreceipts/internal/redaction/corpus"
)

func TestRunHelp(t *testing.T) {
	for _, args := range [][]string{{"-h"}, {"--help"}} {
		var out, errOut bytes.Buffer
		code := run(args, &out, &errOut)
		if code != 0 {
			t.Errorf("run(%v) exit = %d, want 0", args, code)
		}
		if errOut.Len() != 0 {
			t.Errorf("run(%v) stderr = %q, want empty", args, errOut.String())
		}
		if !strings.Contains(out.String(), "Usage:") || !strings.Contains(out.String(), "redaction-corpus") {
			t.Errorf("run(%v) help missing usage:\n%s", args, out.String())
		}
	}
}

func TestRunRejectsUnexpectedArgument(t *testing.T) {
	var out, errOut bytes.Buffer
	code := run([]string{"--bogus"}, &out, &errOut)
	if code != 2 {
		t.Fatalf("exit = %d, want 2", code)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if !strings.Contains(errOut.String(), "unexpected argument") {
		t.Errorf("stderr missing unexpected-argument message: %q", errOut.String())
	}
}

func TestRunValidCorpusExitsZeroAndReportLeaksNoSyntheticValues(t *testing.T) {
	cases, err := corpus.Load()
	if err != nil {
		t.Fatalf("corpus.Load: %v", err)
	}
	var out, errOut bytes.Buffer
	code := run(nil, &out, &errOut)
	if code != 0 {
		t.Fatalf("exit = %d, want 0; stderr=%q", code, errOut.String())
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errOut.String())
	}
	report := out.String()
	for _, want := range []string{
		"promptreceipts redaction corpus report",
		"Secret-bearing cases:",
		"CATCH RATE",
		"Near-miss cases (acceptable-loss",
		"Misses (secret-bearing cases not fully redacted):",
		"Near-miss detail",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("report missing %q:\n%s", want, report)
		}
	}
	for _, c := range cases {
		for _, secret := range c.SyntheticSecrets {
			if strings.Contains(report, secret) {
				t.Errorf("report leaked synthetic value for case %s", c.ID)
			}
		}
	}
}

func TestRunLoadErrorExitsOne(t *testing.T) {
	var out, errOut bytes.Buffer
	code := runWith(nil, &out, &errOut,
		func() ([]corpus.Case, error) { return nil, errors.New("malformed corpus") },
		redaction.Redact)
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	if !strings.Contains(errOut.String(), "malformed corpus") {
		t.Errorf("stderr = %q, want load error", errOut.String())
	}
}

func TestRunMissIsReportOnlyAndExitsZero(t *testing.T) {
	cases := []corpus.Case{{
		ID:                   "credentials/password/intentional-miss",
		Category:             "credentials/password",
		Description:          "synthetic example",
		Prompt:               "synthetic example CORPUS-MISS-VALUE",
		ExpectedPlaceholders: map[string]int{"password": 1},
		SyntheticSecrets:     []string{"CORPUS-MISS-VALUE"},
	}}
	var out, errOut bytes.Buffer
	code := runWith(nil, &out, &errOut,
		func() ([]corpus.Case, error) { return cases, nil },
		func(in string) (redaction.Result, error) {
			return redaction.Result{Text: in, Counts: map[redaction.Type]int{}}, nil
		})
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (catch-rate misses are report-only; no invented threshold)", code)
	}
	if errOut.Len() != 0 {
		t.Errorf("stderr = %q, want empty", errOut.String())
	}
	report := out.String()
	if !strings.Contains(report, "[MISS] credentials/password/intentional-miss") {
		t.Errorf("report missing MISS line:\n%s", report)
	}
	if !strings.Contains(report, "the maintainer's call") {
		t.Errorf("report missing maintainer-threshold note:\n%s", report)
	}
	if strings.Contains(report, "CORPUS-MISS-VALUE") {
		t.Errorf("report leaked prompt value:\n%s", report)
	}
}

func TestRunEngineErrorExitsOneWithoutLeakingPrompt(t *testing.T) {
	cases := []corpus.Case{{
		ID:                   "example/case",
		Category:             "example-cat",
		Description:          "example",
		Prompt:               "synthetic example CORPUS-SECRET-VALUE",
		ExpectedPlaceholders: map[string]int{"password": 1},
	}}
	var out, errOut bytes.Buffer
	code := runWith(nil, &out, &errOut,
		func() ([]corpus.Case, error) { return cases, nil },
		func(string) (redaction.Result, error) { return redaction.Result{}, errors.New("engine down") })
	if code != 1 {
		t.Fatalf("exit = %d, want 1", code)
	}
	if out.Len() != 0 {
		t.Errorf("stdout = %q, want empty", out.String())
	}
	msg := errOut.String()
	if !strings.Contains(msg, "example/case") || !strings.Contains(msg, "engine down") {
		t.Errorf("stderr = %q, want case id and engine error", msg)
	}
	if strings.Contains(msg, "CORPUS-SECRET-VALUE") {
		t.Errorf("stderr leaked prompt value: %q", msg)
	}
}
