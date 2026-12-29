package gitutil

import (
	"context"
	"errors"
	"fmt"
	"strings"
)

// NotesRefExists reports whether a notes ref exists in this clone.
func (r Repo) NotesRefExists(ref string) (bool, error) {
	return r.NotesRefExistsContext(context.Background(), ref)
}

// NotesRefExistsContext is NotesRefExists with cancellation.
func (r Repo) NotesRefExistsContext(ctx context.Context, ref string) (bool, error) {
	_, _, err := r.RunContext(ctx, "show-ref", "--verify", "--quiet", ref)
	if err == nil {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	if ExitCode(err) == 1 {
		return false, nil
	}
	return false, err
}

// ReadNote returns the exact note bytes for a commit under ref. exists is
// false when the notes ref is absent or the commit has no note. A note body
// is returned verbatim (git notes stores a trailing newline).
func (r Repo) ReadNote(ref, commit string) (body []byte, exists bool, err error) {
	return r.ReadNoteContext(context.Background(), ref, commit)
}

// ReadNoteContext is ReadNote with cancellation.
func (r Repo) ReadNoteContext(ctx context.Context, ref, commit string) (body []byte, exists bool, err error) {
	refExists, err := r.NotesRefExistsContext(ctx, ref)
	if err != nil {
		return nil, false, err
	}
	if !refExists {
		return nil, false, nil
	}
	out, stderr, err := r.RunContext(ctx, "notes", "--ref="+ref, "list", commit)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		msg := strings.ToLower(string(stderr))
		if ExitCode(err) == 1 && (strings.Contains(msg, "no note found") || strings.Contains(msg, "no note")) {
			return nil, false, nil
		}
		return nil, false, err
	}
	oid := strings.TrimSpace(string(out))
	if fields := strings.Fields(oid); len(fields) > 0 {
		oid = fields[0]
	}
	if oid == "" {
		return nil, false, nil
	}
	blob, _, err := r.RunContext(ctx, "cat-file", "blob", oid)
	if err != nil {
		if ctx.Err() != nil {
			return nil, false, ctx.Err()
		}
		return nil, false, err
	}
	return blob, true, nil
}

// WriteNote replaces the note for commit under ref with body (via stdin, -F
// -). The note ref is created on first write.
func (r Repo) WriteNote(ref, commit string, body []byte) error {
	return r.WriteNoteContext(context.Background(), ref, commit, body)
}

// WriteNoteContext is WriteNote with cancellation. It replaces any existing
// note (git notes add -f) for the transport's concatenate-on-attach path.
func (r Repo) WriteNoteContext(ctx context.Context, ref, commit string, body []byte) error {
	if len(body) == 0 {
		return errors.New("refusing to write an empty note body")
	}
	_, stderr, err := r.RunInputContext(ctx, body, "notes", "--ref="+ref, "add", "-f", "-F", "-", commit)
	if err != nil {
		return fmt.Errorf("git notes add failed: %w", err)
	}
	_ = stderr
	return nil
}

// AddNoteContext adds a note for commit under ref without -f, so an existing
// note is never overwritten. Callers that need preserve-existing semantics
// (backfill) use this instead of WriteNoteContext; a note that appeared
// between a prior read and this write makes git refuse the add.
func (r Repo) AddNoteContext(ctx context.Context, ref, commit string, body []byte) error {
	if len(body) == 0 {
		return errors.New("refusing to write an empty note body")
	}
	_, stderr, err := r.RunInputContext(ctx, body, "notes", "--ref="+ref, "add", "-F", "-", commit)
	if err != nil {
		return fmt.Errorf("git notes add failed: %w", err)
	}
	_ = stderr
	return nil
}

// IsNoteExistsError reports whether a git notes add failure was caused by an
// existing note (non-force add refused rather than the note being replaced).
func IsNoteExistsError(err error) bool {
	var ce *CommandError
	if !errors.As(err, &ce) {
		return false
	}
	msg := strings.ToLower(ce.Stderr)
	return strings.Contains(msg, "existing notes") || strings.Contains(msg, "already exists")
}
