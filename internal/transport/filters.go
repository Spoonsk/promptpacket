package transport

import (
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

// Log pollution guards (issue #26) run identically in commit-msg and
// post-commit before validation/normalization/branch attribution so the
// trailer hash computed by commit-msg always matches the note body written by
// post-commit. They are warn-only, value-free (no prompt text or secrets in any
// warning), local-only (one bounded `git config --local --get-all` read; no
// network and no history scanning) and never drop a prompt silently.

// ExcludeConversationConfigKey is the local per-clone git config key
// (multivalue) listing `<source>/<id>` conversations the transport must skip
// and intentionally drop. It is not committable: every clone must set it.
const ExcludeConversationConfigKey = "promptreceipts.excludeConversation"

// DefaultStaleWindow is the default attach eligibility window: pending entries
// older than this are not attached (matching the ~30-day local log retention
// decision). A future configuration rewrite will make it overridable.
const DefaultStaleWindow = 30 * 24 * time.Hour

// HookOptions carries injectable seams for tests. Now nil means time.Now.
type HookOptions struct {
	Now func() time.Time
}

func (o HookOptions) currentTime() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// ConversationKey identifies a conversation both for exclusion config parsing
// and for value-free warnings (source/id only, never prompt text).
type ConversationKey struct {
	Source string
	ID     string
}

// FilterConfig is the parsed local exclusion configuration.
type FilterConfig struct {
	Excluded  map[ConversationKey]bool
	Malformed int
	ReadErr   error
}

// FilterReport summarises what the pollution filters dropped or flagged for
// one pending spool. Counts and source/id labels are all that is ever printed;
// prompt text, model text and timestamps are never echoed.
type FilterReport struct {
	RawEntries                int
	KeptEntries               int
	ExcludedEntries           int
	ExcludedConversations     []ConversationKey
	OrchestratorEntries       int
	OrchestratorConversations []ConversationKey
	StaleEntries              int
	FutureSkewEntries         int
}

// DroppedEntries is the number of pending entries intentionally not attached.
func (r FilterReport) DroppedEntries() int {
	return r.ExcludedEntries + r.OrchestratorEntries + r.StaleEntries
}

// parseExcludedConversation parses one `<source>/<id>` config value. Leading
// and trailing whitespace on the whole value is ignored; empty, slash-less,
// missing-side, whitespace-containing or control-character values are
// malformed and skipped. The value is never echoed in warnings.
func parseExcludedConversation(raw string) (ConversationKey, bool) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ConversationKey{}, false
	}
	slash := strings.Index(v, "/")
	if slash <= 0 || slash == len(v)-1 {
		return ConversationKey{}, false
	}
	source := v[:slash]
	id := v[slash+1:]
	if !isSafeWarningToken(source) || !isSafeWarningToken(id) {
		return ConversationKey{}, false
	}
	return ConversationKey{Source: source, ID: id}, true
}

func isSafeWarningToken(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			return false
		}
	}
	return true
}

// sanitizeWarningToken makes an entry-derived token safe to print on a single
// warning line: whitespace/control characters become '?' and long values are
// truncated. It never carries prompt text.
func sanitizeWarningToken(s string) string {
	if s == "" {
		return "(empty)"
	}
	var b strings.Builder
	for _, r := range s {
		if r <= 0x20 || r == 0x7f || unicode.IsControl(r) || unicode.IsSpace(r) {
			b.WriteByte('?')
			continue
		}
		b.WriteRune(r)
	}
	out := b.String()
	const maxTokenRunes = 128
	if utf8.RuneCountInString(out) > maxTokenRunes {
		out = string([]rune(out)[:maxTokenRunes]) + "..."
	}
	return out
}

func conversationListLabel(keys []ConversationKey) string {
	const maxListed = 10
	parts := make([]string, 0, len(keys))
	for i, key := range keys {
		if i == maxListed {
			parts = append(parts, fmt.Sprintf("and %d more", len(keys)-maxListed))
			break
		}
		parts = append(parts, sanitizeWarningToken(key.Source)+"/"+sanitizeWarningToken(key.ID))
	}
	return strings.Join(parts, ", ")
}

// loadFilterConfig reads the local per-clone exclusion key (one bounded git
// config invocation) and parses its multivalue entries. Malformed/empty values
// are counted and later warned about by setting name only; read errors fail
// open (no exclusions) with a loud warning and never block the commit.
func loadFilterConfig(r gitutil.Repo) FilterConfig {
	cfg := FilterConfig{Excluded: map[ConversationKey]bool{}}
	values, err := r.ConfigGetAll(ExcludeConversationConfigKey)
	if err != nil {
		cfg.ReadErr = err
		return cfg
	}
	for _, raw := range values {
		key, ok := parseExcludedConversation(raw)
		if !ok {
			cfg.Malformed++
			continue
		}
		cfg.Excluded[key] = true
	}
	return cfg
}

// filterPendingEntries applies the transport pollution filters:
//
//  1. locally excluded conversations (`promptreceipts.excludeConversation`) are
//     skipped and dropped;
//  2. entries labelled `promptOrigin: "orchestrator"` are skipped and dropped by
//     default (only top-level/human prompts attach by default, matching D10);
//  3. entries older than DefaultStaleWindow before now are skipped and dropped.
//
// Partial drops keep the remaining entries. Entries timestamped after now are
// kept but counted as future clock skew (warned in post-commit; branch
// attribution refuses to guess for them). An entry matching more than one
// drop category is counted once, in the order above. Malformed timestamps are
// left for validation to reject rather than silently dropped.
func filterPendingEntries(raw []logschema.Entry, excluded map[ConversationKey]bool, now time.Time) ([]logschema.Entry, FilterReport) {
	report := FilterReport{RawEntries: len(raw)}
	kept := make([]logschema.Entry, 0, len(raw))
	seenExcluded := map[ConversationKey]bool{}
	seenOrchestrator := map[ConversationKey]bool{}
	staleCutoff := now.Add(-DefaultStaleWindow)
	for _, e := range raw {
		key := ConversationKey{Source: e.Conversation.Source, ID: e.Conversation.ID}
		if excluded != nil && excluded[key] {
			report.ExcludedEntries++
			if !seenExcluded[key] {
				seenExcluded[key] = true
				report.ExcludedConversations = append(report.ExcludedConversations, key)
			}
			continue
		}
		if e.PromptOrigin == "orchestrator" {
			report.OrchestratorEntries++
			if !seenOrchestrator[key] {
				seenOrchestrator[key] = true
				report.OrchestratorConversations = append(report.OrchestratorConversations, key)
			}
			continue
		}
		if ts, err := time.Parse(time.RFC3339Nano, e.Timestamp); err == nil {
			if ts.Before(staleCutoff) {
				report.StaleEntries++
				continue
			}
			if ts.After(now) {
				report.FutureSkewEntries++
			}
		}
		kept = append(kept, e)
	}
	report.KeptEntries = len(kept)
	return kept, report
}

// filterWarnings renders value-free warning messages for a filter pass. It
// prints counts, the setting name, and (for exclusions/orchestrator entries
// only) sanitized source/id labels; never prompt text, secrets, model text or
// arbitrary malformed config values.
func filterWarnings(report FilterReport, cfg FilterConfig) []string {
	var out []string
	if cfg.ReadErr != nil {
		out = append(out, fmt.Sprintf("could not read %s from local git config; no conversations were excluded (commit continues)", ExcludeConversationConfigKey))
	}
	if cfg.Malformed > 0 {
		out = append(out, fmt.Sprintf("%s has %d malformed or empty value(s); invalid values were ignored (expected <source>/<id>)", ExcludeConversationConfigKey, cfg.Malformed))
	}
	if report.ExcludedEntries > 0 {
		out = append(out, fmt.Sprintf("promptreceipts.excludeConversation skipped %d pending entries from locally excluded conversation(s) [%s]; excluded entries are intentionally dropped and never attached",
			report.ExcludedEntries, conversationListLabel(report.ExcludedConversations)))
	}
	if report.OrchestratorEntries > 0 {
		out = append(out, fmt.Sprintf("%d pending entries with promptOrigin orchestrator were not attached (source/id: %s); only top-level/human prompts attach by default",
			report.OrchestratorEntries, conversationListLabel(report.OrchestratorConversations)))
	}
	if report.StaleEntries > 0 {
		out = append(out, fmt.Sprintf("%d stale pending entries older than the 30-day attach window were not attached and were dropped", report.StaleEntries))
	}
	if report.FutureSkewEntries > 0 {
		out = append(out, fmt.Sprintf("%d pending entries are timestamped after the current time (future clock skew); no branch was guessed for them and unattributed entries resolve to unknown", report.FutureSkewEntries))
	}
	return out
}
