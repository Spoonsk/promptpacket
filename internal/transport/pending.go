package transport

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/redaction"
)

// PendingPath is the per-worktree pending spool file. Capture integrations or
// fixtures write already-redacted log containers here; the commit hooks drain
// it after a note is attached successfully. In a normal clone it resolves to
// .git/promptreceipts/pending.json; linked worktrees keep their own spool
// under their per-worktree git dir.
func PendingPath(r gitutil.Repo) string {
	return filepath.Join(r.GitDir, "promptreceipts", "pending.json")
}

// ReadPending reads the pending spool. It accepts one container or several
// whitespace-separated containers (append-friendly), matching the note parser.
func ReadPending(r gitutil.Repo) (entries []logschema.Entry, exists bool, err error) {
	return ReadPendingContext(context.Background(), r)
}

// ReadPendingContext is ReadPending with cancellation checkpoints before and
// after the local file read and JSON parse. The file read itself is a single
// bounded local syscall (spool entries are tens by contract) and is not
// preemptible mid-syscall; the hook wrapper reports the timeout at the next
// checkpoint.
func ReadPendingContext(ctx context.Context, r gitutil.Repo) (entries []logschema.Entry, exists bool, err error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	data, err := os.ReadFile(PendingPath(r))
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		if errors.Is(err, fs.ErrNotExist) {
			return nil, false, nil
		}
		return nil, false, fmt.Errorf("could not read pending spool: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, true, err
	}
	entries, err = logschema.ParseStream(data)
	if err != nil {
		return nil, true, fmt.Errorf("pending spool is not a valid promptreceipts container: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return nil, true, err
	}
	return entries, true, nil
}

// ConsumePending removes the pending spool after a successful attach.
func ConsumePending(r gitutil.Repo) error {
	if err := os.Remove(PendingPath(r)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("could not clear pending spool: %w", err)
	}
	return nil
}

// NormalizeEntries validates each entry against a supported schema version
// (current v0.2 or legacy v0.1), runs the redaction
// engine defensively over prompt/reasoningTail text (entries must already be
// redacted; this guarantees unredacted text is never stored even if a capture
// bug slips through), deduplicates on the (conversation.source,
// conversation.id, entryId) triple and returns the entries plus a value-free
// redaction summary when the defensive pass replaced anything. Built-in rules
// only; use NormalizeEntriesWithRules to add custom rule layers.
func NormalizeEntries(raw []logschema.Entry) (entries []logschema.Entry, redactionSummary string, err error) {
	return NormalizeEntriesWithRules(raw)
}

// NormalizeEntriesWithRules is NormalizeEntries with additive custom rule sets
// (repo/org/local layers) applied alongside the built-in rules. Built-ins
// always run and win overlaps; custom rules only add redaction.
func NormalizeEntriesWithRules(raw []logschema.Entry, sets ...*redaction.RuleSet) (entries []logschema.Entry, redactionSummary string, err error) {
	return NormalizeEntriesWithRulesContext(context.Background(), raw, sets...)
}

// NormalizeEntriesWithRulesContext is NormalizeEntriesWithRules with
// per-entry cancellation checkpoints for the commit-path hook timeout. Each
// redaction call is a bounded regex pass over prompt kilobytes and is not
// preemptible mid-call, but cancellation is observed before/after every entry
// and after prompt/reasoning-tail redaction.
func NormalizeEntriesWithRulesContext(ctx context.Context, raw []logschema.Entry, sets ...*redaction.RuleSet) (entries []logschema.Entry, redactionSummary string, err error) {
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	out := make([]logschema.Entry, 0, len(raw))
	seen := make(map[string]bool, len(raw))
	totals := map[redaction.Type]int{}
	redact := func(input string) (redaction.Result, error) {
		if len(sets) == 0 {
			return redaction.Redact(input)
		}
		return redaction.RedactWithRules(input, sets...)
	}
	for i, e := range raw {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if err := logschema.ValidateEntry(e); err != nil {
			return nil, "", fmt.Errorf("entry %d: %w", i+1, err)
		}
		res, rerr := redact(e.Prompt)
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if rerr != nil {
			return nil, "", fmt.Errorf("entry %d: redaction failed; entry not attached", i+1)
		}
		e.Prompt = res.Text
		for typ, n := range res.Counts {
			totals[typ] += n
		}
		if e.ReasoningTail != "" {
			rt, rerr := redact(e.ReasoningTail)
			if err := ctx.Err(); err != nil {
				return nil, "", err
			}
			if rerr != nil {
				return nil, "", fmt.Errorf("entry %d: redaction failed; entry not attached", i+1)
			}
			e.ReasoningTail = rt.Text
			for typ, n := range rt.Counts {
				totals[typ] += n
			}
		}
		key := e.Conversation.Source + "\x00" + e.Conversation.ID + "\x00" + e.EntryID
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, e)
	}
	if err := ctx.Err(); err != nil {
		return nil, "", err
	}
	return out, summarizeCounts(totals), nil
}

func summarizeCounts(totals map[redaction.Type]int) string {
	return redaction.Result{Counts: totals}.Summary()
}
