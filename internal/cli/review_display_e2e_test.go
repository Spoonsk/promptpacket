package cli

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/reasoningtail"
	"github.com/Spoonsk/promptpacket/internal/reviewtable"
)

func newReviewDisplayRepo(t *testing.T, prompt, tail string) (*testRepo, string) {
	t.Helper()
	env := newE2EEnv(t)
	r := newTestRepo(t, env)
	r.commit("Base commit", map[string]string{"base.txt": "base\n"})
	entry := e2eEntry("rev-display", "opencode", "ses_display_1234567890", 1,
		prompt, "Claude Sonnet", "4.5", "claude-sonnet-4-5-20250929")
	entry.ReasoningTail = tail
	body, err := logschema.EncodeContainer([]logschema.Entry{entry})
	if err != nil {
		t.Fatal(err)
	}
	logCommit := r.commit("Log commit", map[string]string{"log.txt": "log\n"})
	r.writeNoteRaw(logCommit, string(body))
	return r, logCommit
}

func TestE2EReviewTableDisplayEnvDefaultsAndOverrides(t *testing.T) {
	tail := strings.Repeat("abcdefg ", 200) // 1600 runes; 8-rune words make 180/500 windows mid-word
	rSmall, logSmall := newReviewDisplayRepo(t, "small prompt", tail)

	t.Run("default env unset truncates full table at floor 180 word boundary", func(t *testing.T) {
		res := rSmall.cli("review-table", logSmall)
		if res.code != 0 {
			t.Fatalf("default review-table failed: %d %s", res.code, res.stderr)
		}
		want := reasoningtail.Truncate(tail, 180)
		if !strings.Contains(res.stdout, `"`+want+`"`) {
			t.Errorf("default table tail missing 180-budget word-boundary tail %q:\n%s", want, res.stdout)
		}
		if strings.Contains(res.stdout, tail) {
			t.Errorf("default table output rendered full stored tail")
		}
	})

	t.Run("default list length 500 with table-only", func(t *testing.T) {
		res := rSmall.cli("review-table", "--table-only", "--view", "list", logSmall)
		if res.code != 0 {
			t.Fatalf("default list review-table failed: %d %s", res.code, res.stderr)
		}
		want := reasoningtail.Truncate(tail, 500)
		if !strings.Contains(res.stdout, `**Reasoning tail:** "`+want+`"`) {
			t.Errorf("default list tail missing 500-budget word-boundary tail %q:\n%s", want, res.stdout)
		}
		if strings.Contains(res.stdout, tail) {
			t.Errorf("default list output rendered full stored tail")
		}
	})

	t.Run("floor override 300 works with table-only", func(t *testing.T) {
		res := rSmall.cliEnv([]string{"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR=300"}, "review-table", "--table-only", logSmall)
		if res.code != 0 {
			t.Fatalf("floor override failed: %d %s", res.code, res.stderr)
		}
		want := reasoningtail.Truncate(tail, 300)
		if !strings.Contains(res.stdout, `"`+want+`"`) {
			t.Errorf("floor 300 tail missing %q:\n%s", want, res.stdout)
		}
	})

	t.Run("list length override 250", func(t *testing.T) {
		res := rSmall.cliEnv([]string{"PROMPTPACKET_LIST_REASONING_TAIL_LENGTH=250"}, "review-table", "--table-only", "--view", "list", logSmall)
		if res.code != 0 {
			t.Fatalf("list override failed: %d %s", res.code, res.stderr)
		}
		want := reasoningtail.Truncate(tail, 250)
		if len([]rune(want)) > 250 {
			t.Fatalf("test expected truncation <=250")
		}
		if !strings.Contains(res.stdout, `**Reasoning tail:** "`+want+`"`) {
			t.Errorf("list 250 tail missing %q:\n%s", want, res.stdout)
		}
	})

	t.Run("empty env values use defaults", func(t *testing.T) {
		res := rSmall.cliEnv([]string{
			"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR=",
			"PROMPTPACKET_TABLE_REASONING_TAIL_CEILING=",
			"PROMPTPACKET_TABLE_REASONING_TAIL_SCALE=",
			"PROMPTPACKET_LIST_REASONING_TAIL_LENGTH=",
		}, "review-table", "--table-only", logSmall)
		if res.code != 0 {
			t.Fatalf("empty env defaults failed: %d %s", res.code, res.stderr)
		}
		want := reasoningtail.Truncate(tail, 180)
		if !strings.Contains(res.stdout, `"`+want+`"`) {
			t.Errorf("empty env values did not use default floor 180")
		}
	})

	// Larger prompt for scaling/ceiling tests: prompt 500 runes.
	rBig, logBig := newReviewDisplayRepo(t, strings.Repeat("p", 500), tail)
	t.Run("scale override 50 with floor 100 gives target 200", func(t *testing.T) {
		res := rBig.cliEnv([]string{
			"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR=100",
			"PROMPTPACKET_TABLE_REASONING_TAIL_SCALE=50",
		}, "review-table", "--table-only", logBig)
		if res.code != 0 {
			t.Fatalf("scale override failed: %d %s", res.code, res.stderr)
		}
		// prompt 500, floor 100: budgetBase 400, scale 50% -> target 200.
		want := reasoningtail.Truncate(tail, 200)
		if !strings.Contains(res.stdout, `"`+want+`"`) {
			t.Errorf("scale 50/floor 100 tail missing %q:\n%s", want, res.stdout)
		}
	})

	t.Run("ceiling override 150 caps target", func(t *testing.T) {
		res := rBig.cliEnv([]string{
			"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR=100",
			"PROMPTPACKET_TABLE_REASONING_TAIL_CEILING=150",
		}, "review-table", "--table-only", logBig)
		if res.code != 0 {
			t.Fatalf("ceiling override failed: %d %s", res.code, res.stderr)
		}
		want := reasoningtail.Truncate(tail, 150)
		if !strings.Contains(res.stdout, `"`+want+`"`) {
			t.Errorf("ceiling 150 tail missing %q:\n%s", want, res.stdout)
		}
	})

	t.Run("scale 0 absolute fixed floor", func(t *testing.T) {
		res := rBig.cliEnv([]string{
			"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR=120",
			"PROMPTPACKET_TABLE_REASONING_TAIL_SCALE=0",
		}, "review-table", "--table-only", logBig)
		if res.code != 0 {
			t.Fatalf("scale 0 failed: %d %s", res.code, res.stderr)
		}
		want := reasoningtail.Truncate(tail, 120)
		if !strings.Contains(res.stdout, `"`+want+`"`) {
			t.Errorf("scale 0 tail missing %q:\n%s", want, res.stdout)
		}
	})

	t.Run("floor == ceiling absolute fixed length", func(t *testing.T) {
		res := rBig.cliEnv([]string{
			"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR=140",
			"PROMPTPACKET_TABLE_REASONING_TAIL_CEILING=140",
		}, "review-table", "--table-only", logBig)
		if res.code != 0 {
			t.Fatalf("floor==ceiling failed: %d %s", res.code, res.stderr)
		}
		want := reasoningtail.Truncate(tail, 140)
		if !strings.Contains(res.stdout, `"`+want+`"`) {
			t.Errorf("floor==ceiling tail missing %q:\n%s", want, res.stdout)
		}
	})

	t.Run("json retains full stored tail and extract unchanged", func(t *testing.T) {
		res := rSmall.cliEnv([]string{
			"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR=100",
			"PROMPTPACKET_LIST_REASONING_TAIL_LENGTH=50",
		}, "review-table", "--json", logSmall)
		if res.code != 0 {
			t.Fatalf("json review-table failed: %d %s", res.code, res.stderr)
		}
		var report reviewtable.Report
		if err := json.Unmarshal([]byte(res.stdout), &report); err != nil {
			t.Fatalf("parse JSON report: %v\n%s", err, res.stdout)
		}
		if len(report.Rows) != 1 || report.Rows[0].ReasoningTail != tail {
			t.Errorf("JSON report reasoningTail = %d runes, want full stored %d", len([]rune(report.Rows[0].ReasoningTail)), len([]rune(tail)))
		}
		extractRes := rSmall.cli("extract", logSmall)
		if extractRes.code != 0 {
			t.Fatalf("extract failed: %d %s", extractRes.code, extractRes.stderr)
		}
		if !strings.Contains(extractRes.stdout, tail) {
			t.Errorf("extract output did not retain full stored tail")
		}
	})

	t.Run("invalid display env values fail loud exit 2 value-free", func(t *testing.T) {
		cases := []struct {
			name string
			env  string
			val  string
		}{
			{"floor non-int", "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", "abcXYZBAD"},
			{"floor decimal", "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", "12.5XYZBAD"},
			{"floor plus sign", "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", "+180XYZBAD"},
			{"floor leading space", "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", " 180XYZBAD"},
			{"floor trailing space", "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", "180 XYZBAD"},
			{"floor zero", "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", "0"},
			{"floor negative", "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", "-1"},
			{"floor too high", "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR", "10001"},
			{"ceiling non-int", "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING", "xyzXYZBAD"},
			{"ceiling zero", "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING", "0"},
			{"ceiling too high", "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING", "10001"},
			{"scale too high", "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE", "101"},
			{"scale negative", "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE", "-1"},
			{"scale decimal", "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE", "1.0XYZBAD"},
			{"scale plus sign", "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE", "+5"},
			{"list non-int", "PROMPTPACKET_LIST_REASONING_TAIL_LENGTH", "badXYZBAD"},
			{"list zero", "PROMPTPACKET_LIST_REASONING_TAIL_LENGTH", "0"},
			{"list negative", "PROMPTPACKET_LIST_REASONING_TAIL_LENGTH", "-3"},
			{"list too high", "PROMPTPACKET_LIST_REASONING_TAIL_LENGTH", "10001"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				res := rSmall.cliEnv([]string{tc.env + "=" + tc.val}, "review-table", "--table-only", logSmall)
				if res.code != 2 {
					t.Fatalf("invalid %s=%q exit = %d, want 2; stdout=%q stderr=%q", tc.env, tc.val, res.code, res.stdout, res.stderr)
				}
				if res.stdout != "" {
					t.Errorf("invalid env still wrote stdout: %q", res.stdout)
				}
				if !strings.Contains(res.stderr, tc.env) {
					t.Errorf("stderr does not name %s: %q", tc.env, res.stderr)
				}
				if strings.Contains(tc.val, "XYZBAD") && strings.Contains(res.stderr, "XYZBAD") {
					t.Errorf("stderr echoed raw env content: %q", res.stderr)
				}
				if !strings.Contains(res.stderr, "1 to 10000") && !strings.Contains(res.stderr, "0 to 100") {
					t.Errorf("stderr missing allowed range/constraint: %q", res.stderr)
				}
			})
		}

		t.Run("floor above ceiling", func(t *testing.T) {
			res := rSmall.cliEnv([]string{
				"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR=500",
				"PROMPTPACKET_TABLE_REASONING_TAIL_CEILING=100",
			}, "review-table", "--table-only", logSmall)
			if res.code != 2 {
				t.Fatalf("floor > ceiling exit = %d, want 2; stderr=%q", res.code, res.stderr)
			}
			if !strings.Contains(res.stderr, "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR") ||
				!strings.Contains(res.stderr, "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING") ||
				!strings.Contains(res.stderr, "must not exceed") {
				t.Errorf("floor > ceiling diagnostic missing vars/constraint: %q", res.stderr)
			}
			if strings.Contains(res.stderr, "500") || strings.Contains(res.stderr, "100 ") {
				t.Errorf("floor > ceiling diagnostic echoed raw values: %q", res.stderr)
			}
		})
	})

	t.Run("help mentions display env vars defaults and ranges", func(t *testing.T) {
		res := rSmall.cli("review-table", "--help")
		if res.code != 0 {
			t.Fatalf("review-table --help exit = %d: %s", res.code, res.stderr)
		}
		for _, want := range []string{
			"PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR",
			"PROMPTPACKET_TABLE_REASONING_TAIL_CEILING",
			"PROMPTPACKET_TABLE_REASONING_TAIL_SCALE",
			"PROMPTPACKET_LIST_REASONING_TAIL_LENGTH",
			"default 180",
			"default 1000",
			"default 100",
			"default 500",
			"1..10000",
			"0..100",
			"pipeline environment variables",
		} {
			if !strings.Contains(res.stdout, want) {
				t.Errorf("--help missing %q:\n%s", want, res.stdout)
			}
		}
	})
}
