package transport

import (
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/orchestrator"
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
const ExcludeConversationConfigKey = "promptpacket.excludeConversation"

// DefaultStaleWindow is the built-in default attach eligibility window: pending
// entries older than this are not attached (matching the ~30-day local log
// retention decision). The effective value comes from the configuration
// setting attachStaleWindowDays (default 30, overridable at repo, machine and
// org-policy layers); this constant remains the documented default seam.
const DefaultStaleWindow = 30 * 24 * time.Hour

// DefaultHookTimeout is the built-in default hard internal timeout for a
// commit-path hook run (commit-msg and post-commit, issue #27). It is
// deliberately generous above the ~500ms typical budget: a slow hook warns
// once, stops work and exits 0 (the commit succeeds without a new
// trailer/note) instead of visibly stalling a commit. The effective timeout
// comes from the configuration setting hookTimeoutSeconds (default 5,
// overridable at repo, machine and org-policy layers); this constant remains
// the documented default seam.
const DefaultHookTimeout = 5 * time.Second

// HookOptions carries injectable seams for tests. Now nil means time.Now.
// Timeout > 0 overrides the configured hookTimeoutSeconds for tests; 0 or a
// negative value uses the effective configuration value (built-in default 5s).
type HookOptions struct {
	Now     func() time.Time
	Timeout time.Duration
	// HookStep is a test-only seam invoked at commit-path phase checkpoints
	// with the run context. Production hooks leave it nil. A test can block
	// on ctx.Done() to simulate a stuck phase without sleeping for the real
	// timeout or leaving goroutines/child processes behind.
	HookStep func(ctx context.Context, phase string) error

	// effective is the resolved configuration for the hook run (set by the
	// wrapper after loading repo/machine/org-policy cache config locally).
	effective *config.Effective
	// commonGitDir is resolved once during config bootstrap and reused by
	// capture for the per-clone watermark location (no extra git child).
	commonGitDir string
}

func (o HookOptions) currentTime() time.Time {
	if o.Now != nil {
		return o.Now()
	}
	return time.Now()
}

// hookTimeoutFor resolves the hook timeout: an explicit test-seam Timeout
// wins; otherwise the effective configured hookTimeoutSeconds (built-in
// default 5s).
func (o HookOptions) hookTimeoutFor(eff config.Effective) time.Duration {
	if o.Timeout > 0 {
		return o.Timeout
	}
	if seconds := eff.Int(config.SettingHookTimeoutSeconds); seconds > 0 {
		return time.Duration(seconds) * time.Second
	}
	return DefaultHookTimeout
}

func (o HookOptions) staleWindowDays() int {
	if o.effective != nil {
		if days := o.effective.Int(config.SettingAttachStaleWindowDays); days > 0 {
			return days
		}
	}
	return config.DefaultInt(config.SettingAttachStaleWindowDays)
}

// reasoningTailLength resolves the capture redact-then-truncate setting. An
// explicit 0/-1 in config means keep the whole redacted reasoning text.
func (o HookOptions) reasoningTailLength() int {
	if o.effective != nil {
		if _, ok := o.effective.ByKey[config.SettingReasoningTailLength]; ok {
			return o.effective.Int(config.SettingReasoningTailLength)
		}
	}
	return config.DefaultInt(config.SettingReasoningTailLength)
}

// step is the per-phase cancellation checkpoint for a hook run. It returns
// the context error when the timeout/deadline has expired and invokes the
// test seam, if any. The seam is called on the hook goroutine (no background
// goroutines) and must honour ctx.
func (o HookOptions) step(ctx context.Context, phase string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if o.HookStep != nil {
		if err := o.HookStep(ctx, phase); err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
	}
	return nil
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
	// OrchestratorLocal is the parsed local per-clone exact-session opt-in key
	// (promptpacket.captureOrchestratorSession, ADR 0016) read alongside the
	// exclusion key.
	OrchestratorLocal orchestrator.LocalRules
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
	// StaleWindowDays is the configured attach window used for this pass
	// (printed in the stale warning so the configured value is named).
	StaleWindowDays int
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
	return loadFilterConfigContext(context.Background(), r, false)
}

func loadFilterConfigContext(ctx context.Context, r gitutil.Repo, readOrchestrator bool) FilterConfig {
	cfg := FilterConfig{Excluded: map[ConversationKey]bool{}}
	values, err := r.ConfigGetAllContext(ctx, ExcludeConversationConfigKey)
	if err != nil {
		cfg.ReadErr = err
	}
	for _, raw := range values {
		key, ok := parseExcludedConversation(raw)
		if !ok {
			cfg.Malformed++
			continue
		}
		cfg.Excluded[key] = true
	}
	if readOrchestrator {
		// Only read the local exact-session opt-in key when the effective
		// orchestratorPromptCapture setting is true, so the default inactive
		// (human-first) hook path keeps its existing single config read and
		// emits no malformed-key warnings for a key that cannot activate.
		cfg.OrchestratorLocal = orchestrator.LoadLocalRulesContext(ctx, r)
	}
	return cfg
}

// filterPendingEntries applies the transport pollution filters:
//
//  1. locally excluded conversations (`promptpacket.excludeConversation`) are
//     skipped and dropped;
//  2. entries labelled `promptOrigin: "orchestrator"` are skipped and dropped by
//     default (only top-level/human prompts attach by default, matching D10);
//  3. entries older than the configured stale window are skipped and dropped;
//     the built-in default is 30 days (attachStaleWindowDays setting).
//
// Partial drops keep the remaining entries. Entries timestamped after now are
// kept but counted as future clock skew (warned in post-commit; branch
// attribution refuses to guess for them). An entry matching more than one
// drop category is counted once, in the order above. Malformed timestamps are
// left for validation to reject rather than silently dropped.
func filterPendingEntries(raw []logschema.Entry, excluded map[ConversationKey]bool, now time.Time) ([]logschema.Entry, FilterReport) {
	return filterPendingEntriesWithDays(raw, excluded, now, config.DefaultInt(config.SettingAttachStaleWindowDays))
}

// filterPendingEntriesWithDays is filterPendingEntries with the configured
// stale window (attachStaleWindowDays) supplied by the caller. Hooks pass the
// effective configuration value; tests keep the default wrapper.
func filterPendingEntriesWithDays(raw []logschema.Entry, excluded map[ConversationKey]bool, now time.Time, staleWindowDays int) ([]logschema.Entry, FilterReport) {
	return filterPendingEntriesWithOptions(raw, excluded, now, staleWindowDays, false)
}

// filterPendingEntriesWithOptions is filterPendingEntriesWithDays with the
// orchestrator opt-in include flag (ADR 0016). When includeOrchestrator is
// true (effective orchestratorPromptCapture enabled AND at least one matcher
// rule configured; capture only emits matched direct-child entries under that
// condition), promptOrigin orchestrator entries survive the transport filter.
// When false (the default) they are skipped and dropped with the existing
// count/source-id warning, so default exclusion is unchanged. Both hooks pass
// the same flag value so trailer hash and note body match.
func filterPendingEntriesWithOptions(raw []logschema.Entry, excluded map[ConversationKey]bool, now time.Time, staleWindowDays int, includeOrchestrator bool) ([]logschema.Entry, FilterReport) {
	return filterPendingEntriesWithTailOptions(raw, excluded, now, staleWindowDays, includeOrchestrator, false)
}

// filterPendingEntriesWithTailOptions is
// filterPendingEntriesWithOptions with the reasoningTailCapture opt-out. When
// omitReasoningTail is true, any pre-existing reasoningTail already sitting in
// the pending spool is stripped during filtering, before normalization and
// trailer hashing, so a spooled tail written under an earlier config cannot
// bypass an in-force force-off. Both hooks pass the same effective setting.
func filterPendingEntriesWithTailOptions(raw []logschema.Entry, excluded map[ConversationKey]bool, now time.Time, staleWindowDays int, includeOrchestrator bool, omitReasoningTail bool) ([]logschema.Entry, FilterReport) {
	if staleWindowDays <= 0 {
		staleWindowDays = config.DefaultInt(config.SettingAttachStaleWindowDays)
	}
	staleWindow := time.Duration(staleWindowDays) * 24 * time.Hour
	report := FilterReport{RawEntries: len(raw), StaleWindowDays: staleWindowDays}
	kept := make([]logschema.Entry, 0, len(raw))
	seenExcluded := map[ConversationKey]bool{}
	seenOrchestrator := map[ConversationKey]bool{}
	staleCutoff := now.Add(-staleWindow)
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
		if e.PromptOrigin == "orchestrator" && !includeOrchestrator {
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
		if omitReasoningTail {
			e.ReasoningTail = ""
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
		out = append(out, fmt.Sprintf("promptpacket.excludeConversation skipped %d pending entries from locally excluded conversation(s) [%s]; excluded entries are intentionally dropped and never attached",
			report.ExcludedEntries, conversationListLabel(report.ExcludedConversations)))
	}
	if report.OrchestratorEntries > 0 {
		out = append(out, fmt.Sprintf("%d pending entries with promptOrigin orchestrator were not attached (source/id: %s); only top-level/human prompts attach by default",
			report.OrchestratorEntries, conversationListLabel(report.OrchestratorConversations)))
	}
	if report.StaleEntries > 0 {
		days := report.StaleWindowDays
		if days <= 0 {
			days = config.DefaultInt(config.SettingAttachStaleWindowDays)
		}
		out = append(out, fmt.Sprintf("%d stale pending entries older than the %d-day attach window were not attached and were dropped", report.StaleEntries, days))
	}
	if report.FutureSkewEntries > 0 {
		out = append(out, fmt.Sprintf("%d pending entries are timestamped after the current time (future clock skew); no branch was guessed for them and unattributed entries resolve to unknown", report.FutureSkewEntries))
	}
	out = append(out, orchestrator.LocalRuleWarnings(cfg.OrchestratorLocal)...)
	return out
}
