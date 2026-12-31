package cli

import (
	"fmt"
	"strconv"

	"github.com/Spoonsk/promptpacket/internal/reviewtable"
)

// Render-time reasoning-tail display environment variables read by
// `promptpacket review-table`. They are pipeline environment variables for
// Markdown display truncation only (never configuration settings or org
// policy keys). Unset or empty values use the documented defaults.
const (
	envTableReasoningTailFloor   = "PROMPTPACKET_TABLE_REASONING_TAIL_FLOOR"
	envTableReasoningTailCeiling = "PROMPTPACKET_TABLE_REASONING_TAIL_CEILING"
	envTableReasoningTailScale   = "PROMPTPACKET_TABLE_REASONING_TAIL_SCALE"
	envListReasoningTailLength   = "PROMPTPACKET_LIST_REASONING_TAIL_LENGTH"
)

// parseDisplaySettingsEnv parses the four render-time display variables
// strictly. Diagnostics are value-free: they name the environment variable and
// its allowed range/constraint only, never echoing raw environment content.
func parseDisplaySettingsEnv(getenv func(string) string) (reviewtable.DisplaySettings, error) {
	display := reviewtable.DefaultDisplaySettings()
	if raw := getenv(envTableReasoningTailFloor); raw != "" {
		n, ok := parseStrictDisplayInt(raw, reviewtable.MinTableReasoningTailLength, reviewtable.MaxTableReasoningTailLength)
		if !ok {
			return display, fmt.Errorf("%s must be an integer from %d to %d", envTableReasoningTailFloor, reviewtable.MinTableReasoningTailLength, reviewtable.MaxTableReasoningTailLength)
		}
		display.TableFloor = n
	}
	if raw := getenv(envTableReasoningTailCeiling); raw != "" {
		n, ok := parseStrictDisplayInt(raw, reviewtable.MinTableReasoningTailLength, reviewtable.MaxTableReasoningTailLength)
		if !ok {
			return display, fmt.Errorf("%s must be an integer from %d to %d", envTableReasoningTailCeiling, reviewtable.MinTableReasoningTailLength, reviewtable.MaxTableReasoningTailLength)
		}
		display.TableCeiling = n
	}
	if raw := getenv(envTableReasoningTailScale); raw != "" {
		n, ok := parseStrictDisplayInt(raw, reviewtable.MinTableReasoningTailScale, reviewtable.MaxTableReasoningTailScale)
		if !ok {
			return display, fmt.Errorf("%s must be an integer from %d to %d", envTableReasoningTailScale, reviewtable.MinTableReasoningTailScale, reviewtable.MaxTableReasoningTailScale)
		}
		display.TableScale = n
	}
	if raw := getenv(envListReasoningTailLength); raw != "" {
		n, ok := parseStrictDisplayInt(raw, reviewtable.MinTableReasoningTailLength, reviewtable.MaxTableReasoningTailLength)
		if !ok {
			return display, fmt.Errorf("%s must be an integer from %d to %d", envListReasoningTailLength, reviewtable.MinTableReasoningTailLength, reviewtable.MaxTableReasoningTailLength)
		}
		display.ListLength = n
	}
	if display.TableFloor > display.TableCeiling {
		return display, fmt.Errorf("%s must not exceed %s", envTableReasoningTailFloor, envTableReasoningTailCeiling)
	}
	return display, nil
}

// parseStrictDisplayInt accepts only unsigned ASCII digits (no signs,
// whitespace, decimals or empty string) within min..max. Overflow and
// out-of-range values return ok=false.
func parseStrictDisplayInt(raw string, min, max int) (int, bool) {
	if raw == "" {
		return 0, false
	}
	for i := 0; i < len(raw); i++ {
		if raw[i] < '0' || raw[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < min || n > max {
		return 0, false
	}
	return n, true
}
