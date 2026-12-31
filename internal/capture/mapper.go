package capture

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/redaction"
)

// formatTimestampUTC renders a UTC RFC 3339 timestamp, keeping millisecond
// precision when the source has it (the schema's D7 rule) and no local offset.
func formatTimestampUTC(t time.Time) string {
	t = t.UTC()
	if t.Nanosecond()%int(time.Millisecond) == 0 {
		return t.Format("2006-01-02T15:04:05.000Z")
	}
	return t.Format(time.RFC3339Nano)
}

func redactText(input string, sets []*redaction.RuleSet) (redaction.Result, error) {
	if len(sets) == 0 {
		return redaction.Redact(input)
	}
	return redaction.RedactWithRules(input, sets...)
}

// redactionApply is the capture mapper's redaction call seam (package tests
// inject a failure to prove fail-closed behavior). Production always uses the
// deterministic built-in + additive rule engine.
var redactionApply = redactText

// boundedReasoningSuffix keeps a raw reasoning suffix large enough for the
// configured tail plus a redaction/precision margin. Positive tail lengths only
// ever keep the final N runes of the redacted text, so dropping remote leading
// reasoning before redaction cannot change the stored tail or leak a value
// (values before the suffix are truncated out; values inside it are redacted).
func boundedReasoningSuffix(raw string, tailLength int) string {
	limit := tailLength*2 + 512
	if limit < 1024 {
		limit = 1024
	}
	// Slice a UTF-8-safe byte tail before converting to runes: full reasoning
	// can be many megabytes (session-state events are capped at 64 MiB), and
	// converting the whole string to []rune would allocate multiples of it.
	// The last limit runes occupy at most limit*utf8.UTFMax bytes.
	if len(raw) <= limit {
		return raw
	}
	maxTailBytes := limit * utf8.UTFMax
	tail := raw
	if len(raw) > maxTailBytes {
		tail = raw[len(raw)-maxTailBytes:]
		// Drop any continuation bytes from a rune cut by the byte boundary.
		for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
			tail = tail[1:]
		}
	}
	if len(tail) <= limit {
		return tail
	}
	runes := []rune(tail)
	if len(runes) <= limit {
		return tail
	}
	return string(runes[len(runes)-limit:])
}

// isPromptTextUsable rejects binary/non-text content (including NUL bytes and
// invalid UTF-8) before anything can be captured. Image and other binary
// attachments are never read by the providers in the first place.
func isPromptTextUsable(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, r := range s {
		if r == 0 {
			return false
		}
	}
	return strings.TrimSpace(s) != ""
}

// targetPromptForRepo applies multi-repo workspace targeting. For a direct
// single-repo session every captured human prompt belongs to that repo. For a
// multi-root or ancestor workspace a prompt is attributed to the current repo
// only when affected-file evidence (path hints or write/edit paths) falls
// inside the repo root; otherwise it is skipped so prompts never leak across
// sibling repositories. filesChanged is returned repo-relative.
func targetPromptForRepo(rec PromptRecord, session CapturedSession, repoRoot string) (include bool, filesChanged []string, reason string) {
	if isNonLocalWindowsPath(repoRoot) {
		return false, nil, "repository path is non-local on Windows"
	}
	evidenceInRepo := false
	for _, p := range rec.PathHints {
		if !isNonLocalWindowsPath(p) && isWithin(repoRoot, p) {
			evidenceInRepo = true
			break
		}
	}
	if !evidenceInRepo {
		for _, p := range rec.FilesChanged {
			if !isNonLocalWindowsPath(p) && isWithin(repoRoot, p) {
				evidenceInRepo = true
				break
			}
		}
	}
	if !session.Direct && !evidenceInRepo {
		if len(rec.PathHints) == 0 && len(rec.FilesChanged) == 0 {
			return false, nil, "insufficient path evidence in multi-repo workspace"
		}
		return false, nil, "path evidence outside this repository"
	}
	filesChanged = repoRelativePaths(repoRoot, rec.FilesChanged)
	return true, filesChanged, ""
}

func repoRelativePaths(repoRoot string, paths []string) []string {
	if len(paths) == 0 || isNonLocalWindowsPath(repoRoot) {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, p := range paths {
		if isNonLocalWindowsPath(p) {
			continue
		}
		abs := normalizeAbs(p)
		if abs == "" || isNonLocalWindowsPath(abs) || !isWithin(repoRoot, abs) {
			continue
		}
		rel, err := relativeInside(repoRoot, abs)
		if err != nil || rel == "" || seen[rel] {
			continue
		}
		seen[rel] = true
		out = append(out, rel)
	}
	return out
}

// mapPromptEntry redacts a normalized prompt record and maps it to the
// promptpacket-log/0.2 schema. Redaction runs on the raw prompt and the raw
// reasoning text before truncation (a bounded raw suffix for positive
// reasoningTailLength; full text for 0/-1), and the redacted reasoning tail is
// then truncated to the last N runes at a word boundary (built-in capture
// default 2000); the raw values are never returned in an entry or in an error
// message. ok=false means the record was intentionally dropped (empty/binary
// prompt, orchestrator origin not explicitly opted in) without error.
func mapPromptEntry(rec PromptRecord, filesChanged []string, opts Options) (entry logschema.Entry, ok bool, redactedCounts map[redaction.Type]int, err error) {
	// Defense in depth (ADR 0016): orchestrator records are captured only after
	// shared Sync matched them against the active opt-in matcher and set
	// OrchestratorOptIn; every other path drops them (human-first default).
	if rec.PromptOrigin == PromptOriginOrchestrator && !rec.OrchestratorOptIn {
		return logschema.Entry{}, false, nil, nil
	}
	if rec.ConversationID == "" || rec.Source == "" {
		return logschema.Entry{}, false, nil, fmt.Errorf("capture record is missing conversation identity")
	}
	if !isPromptTextUsable(rec.Prompt) {
		return logschema.Entry{}, false, nil, nil
	}
	// Redaction happens at capture time, before any pending write. A redaction
	// failure aborts the whole capture run (never store raw, attach nothing).
	promptRes, rerr := redactionApply(rec.Prompt, opts.RuleSets)
	if rerr != nil {
		return logschema.Entry{}, false, nil, fmt.Errorf("redaction failed for %s/%s; no raw prompt was stored", rec.Source, rec.ConversationID)
	}
	counts := map[redaction.Type]int{}
	for typ, n := range promptRes.Counts {
		counts[typ] += n
	}
	if strings.TrimSpace(promptRes.Text) == "" {
		return logschema.Entry{}, false, nil, nil
	}

	reasoningTail := ""
	if !opts.OmitReasoningTail && rec.Reasoning != "" {
		// D4: redact reasoning in memory first, then truncate to the configured
		// reasoningTailLength. Never store full or raw reasoning. When a positive
		// tail length is configured, only a bounded raw suffix (large enough to
		// hold the tail plus a redaction margin) is redacted: live sessions can
		// hold megabytes of full reasoning and redacting all of it would blow the
		// commit-path time budget. The redact-then-truncate order is preserved on
		// the retained suffix, and anything before it could never be stored.
		rawReasoning := rec.Reasoning
		if opts.ReasoningTailLength > 0 {
			rawReasoning = boundedReasoningSuffix(rawReasoning, opts.ReasoningTailLength)
		}
		reasRes, rerr := redactionApply(rawReasoning, opts.RuleSets)
		if rerr != nil {
			return logschema.Entry{}, false, nil, fmt.Errorf("redaction failed for %s/%s reasoning; no raw reasoning was stored", rec.Source, rec.ConversationID)
		}
		for typ, n := range reasRes.Counts {
			counts[typ] += n
		}
		tail := config.TruncateReasoningTail(reasRes.Text, opts.ReasoningTailLength)
		if strings.TrimSpace(tail) != "" {
			reasoningTail = tail
		}
	}

	seq := rec.Sequence
	if seq < 1 {
		seq = 1
	}
	ts := rec.Timestamp
	basis := rec.TimestampBasis
	if ts.IsZero() {
		now := opts.Now
		if now.IsZero() {
			now = time.Now()
		}
		ts = now
		if basis == "" {
			basis = "exchange"
		}
	}
	entryID := strings.TrimSpace(rec.EntryID)
	if entryID == "" {
		entryID = fmt.Sprintf("%s#%d", rec.ConversationID, seq)
	}
	modelID := strings.TrimSpace(rec.Model)
	if modelID == "" && len(rec.MessageModels) > 0 {
		modelID = rec.MessageModels[0]
	}
	entry = logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       entryID,
		Conversation: logschema.Conversation{
			Source:   rec.Source,
			ID:       rec.ConversationID,
			ParentID: strings.TrimSpace(rec.ParentConversationID),
		},
		Sequence:  seq,
		Timestamp: formatTimestampUTC(ts),
		Prompt:    promptRes.Text,
		Model:     DisplayModel(modelID),
	}
	if effort := strings.TrimSpace(rec.ReasoningEffort); effort != "" {
		effRes, rerr := redactionApply(effort, opts.RuleSets)
		if rerr != nil {
			return logschema.Entry{}, false, nil, fmt.Errorf("redaction failed for reasoning effort metadata; entry not stored")
		}
		for typ, n := range effRes.Counts {
			counts[typ] += n
		}
		effText := strings.TrimSpace(effRes.Text)
		if utf8.RuneCountInString(effText) > 64 {
			effText = string([]rune(effText)[:64])
		}
		if effText != "" {
			entry.ReasoningEffort = effText
		}
	}
	if rec.PromptOrigin != "" {
		entry.PromptOrigin = rec.PromptOrigin
	}
	if basis != "" {
		entry.TimestampBasis = basis
	}
	if reasoningTail != "" {
		entry.ReasoningTail = reasoningTail
	}
	if models := modelList(rec.MessageModels); len(models) > 0 {
		entry.MessageModels = models
	}
	if len(filesChanged) > 0 {
		redacted := make([]string, 0, len(filesChanged))
		for _, p := range filesChanged {
			res, rerr := redactionApply(p, opts.RuleSets)
			if rerr != nil {
				return logschema.Entry{}, false, nil, fmt.Errorf("redaction failed for a changed-file path")
			}
			for typ, n := range res.Counts {
				counts[typ] += n
			}
			if strings.TrimSpace(res.Text) == "" {
				continue
			}
			redacted = append(redacted, res.Text)
		}
		if len(redacted) > 0 {
			entry.FilesChanged = redacted
		}
	}
	if rec.Usage != nil {
		u := *rec.Usage
		entry.Usage = &u
	}
	if err := logschema.ValidateEntry(entry); err != nil {
		return logschema.Entry{}, false, nil, fmt.Errorf("captured entry failed schema validation: %w", err)
	}
	return entry, true, counts, nil
}
