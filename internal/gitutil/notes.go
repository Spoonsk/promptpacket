package gitutil

import (
	"errors"
	"fmt"
	"strings"
)

// NotesRefExists reports whether a notes ref exists in this clone.
func (r Repo) NotesRefExists(ref string) (bool, error) {
	_, _, err := r.Run("show-ref", "--verify", "--quiet", ref)
	if err == nil {
		return true, nil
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
	refExists, err := r.NotesRefExists(ref)
	if err != nil {
		return nil, false, err
	}
	if !refExists {
		return nil, false, nil
	}
	out, stderr, err := r.Run("notes", "--ref="+ref, "list", commit)
	if err != nil {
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
	blob, _, err := r.Run("cat-file", "blob", oid)
	if err != nil {
		return nil, false, err
	}
	return blob, true, nil
}

// WriteNote replaces the note for commit under ref with body (via stdin, -F
// -). The note ref is created on first write.
func (r Repo) WriteNote(ref, commit string, body []byte) error {
	if len(body) == 0 {
		return errors.New("refusing to write an empty note body")
	}
	_, stderr, err := r.RunInput(body, "notes", "--ref="+ref, "add", "-f", "-F", "-", commit)
	if err != nil {
		return fmt.Errorf("git notes add failed: %w", err)
	}
	_ = stderr
	return nil
}
