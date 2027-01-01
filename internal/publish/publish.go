// Package publish implements the explicit, user-initiated publication of the
// prompt notes ref (refs/notes/promptpacket) to a configured git remote.
// Preview is the default and performs only read-only inspection of local and
// remote refs; actual publication requires an explicit non-force push. The
// pre-push hook never performs an implicit remote write.
package publish

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
)

// SchemaVersion identifies the value-free JSON report shape.
const SchemaVersion = "promptpacket-publish/0.1"

// Preview bounds keep the preview deterministic and bounded on large notes
// refs. Remainder counts report what is not listed.
const (
	MaxPreviewCommits = 20
	MaxPreviewNotes   = 20
	// MaxPreviewNoteBytes bounds how much of any single pending note blob is
	// read to compute its entry count; larger notes report their size with
	// entriesTruncated=true instead of reading the full body into memory.
	MaxPreviewNoteBytes = 64 * 1024
)

// Internal timeouts bound the networked git commands used by preview and
// --push so a hung remote/helper cannot block forever.
const (
	RemoteQueryTimeout = 30 * time.Second
	PushTimeout        = 2 * time.Minute
)

// Options controls one preview or publication run.
type Options struct {
	Repo   gitutil.Repo
	Remote string
	Push   bool // explicit apply; false means preview only (no remote writes)
}

// NotePreview is one pending note in the bounded preview. It carries no prompt
// text: only the target commit SHA, note blob size and parsed entry count.
type NotePreview struct {
	Action           string `json:"action"`
	Commit           string `json:"commit"`
	ShortCommit      string `json:"shortCommit"`
	Bytes            int    `json:"bytes"`
	Entries          int    `json:"entries"`
	EntriesTruncated bool   `json:"entriesTruncated,omitempty"`
}

// Result is the value-free result of a preview or publication run.
type Result struct {
	Remote                  string        `json:"remote"`
	NotesRef                string        `json:"notesRef"`
	DryRun                  bool          `json:"dryRun"`
	Status                  string        `json:"status"`
	LocalRefPresent         bool          `json:"localRefPresent"`
	RemoteRefPresent        bool          `json:"remoteRefPresent"`
	LocalOID                string        `json:"localOid,omitempty"`
	RemoteOID               string        `json:"remoteOid,omitempty"`
	Pending                 bool          `json:"pending"`
	PendingCommitCount      int           `json:"pendingCommitCount"`
	PendingCommits          []string      `json:"pendingCommits,omitempty"`
	PendingCommitsRemainder int           `json:"pendingCommitsRemainder"`
	PendingNoteCount        int           `json:"pendingNoteCount"`
	PendingNotes            []NotePreview `json:"pendingNotes,omitempty"`
	PendingNotesRemainder   int           `json:"pendingNotesRemainder"`
	Pushed                  bool          `json:"pushed"`
}

// PushNotesRef performs the explicit non-force notes-ref publication push.
// It never forces, never uses a + refspec, never deletes and never echoes the
// remote argument or raw git output (value-free error category only). The push
// is bounded by PushTimeout so a hung network/helper fails rather than blocking
// forever.
func PushNotesRef(ctx context.Context, r gitutil.Repo, remote string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	pushCtx, cancel := context.WithTimeout(ctx, PushTimeout)
	defer cancel()
	_, _, err := r.RunWithEnvContext(
		pushCtx,
		[]string{"GIT_TERMINAL_PROMPT=0"},
		"push", "--no-verify", remote, logschema.NoteRef+":"+logschema.NoteRef,
	)
	if err != nil {
		switch {
		case errors.Is(pushCtx.Err(), context.DeadlineExceeded):
			return fmt.Errorf("git push timed out after %s", PushTimeout)
		case ctx.Err() != nil:
			return errors.New("git push canceled")
		default:
			return fmt.Errorf("git push failed (exit code %d)", gitutil.ExitCode(err))
		}
	}
	return nil
}

// ValidateRemoteName validates the CLI-supplied configured remote name shape
// without echoing the value in errors.
func ValidateRemoteName(remote string) error {
	if remote == "" || strings.HasPrefix(remote, "-") || strings.ContainsAny(remote, " \t\r\n") {
		return errors.New("remote must be a configured git remote name (no whitespace or leading dash)")
	}
	return nil
}

func configuredRemotes(ctx context.Context, r gitutil.Repo) ([]string, error) {
	out, err := r.RunStringContext(ctx, "remote")
	if err != nil {
		return nil, fmt.Errorf("could not list configured git remotes (exit code %d)", gitutil.ExitCode(err))
	}
	return strings.Fields(out), nil
}

func remoteConfigured(ctx context.Context, r gitutil.Repo, remote string) (bool, error) {
	remotes, err := configuredRemotes(ctx, r)
	if err != nil {
		return false, err
	}
	for _, name := range remotes {
		if name == remote {
			return true, nil
		}
	}
	return false, nil
}

// readRemoteNotesRef reads the remote notes ref with a read-only ls-remote
// bounded by RemoteQueryTimeout. It never writes to the remote and never
// fetches into or over local refs.
func readRemoteNotesRef(ctx context.Context, r gitutil.Repo, remote string) (oid string, present bool, err error) {
	queryCtx, cancel := context.WithTimeout(ctx, RemoteQueryTimeout)
	defer cancel()
	stdout, _, runErr := r.RunWithEnvContext(
		queryCtx,
		[]string{"GIT_TERMINAL_PROMPT=0"},
		"ls-remote", "--refs", remote, logschema.NoteRef,
	)
	if runErr != nil {
		switch {
		case errors.Is(queryCtx.Err(), context.DeadlineExceeded):
			return "", false, fmt.Errorf("could not read %s state from the selected remote: git ls-remote timed out after %s", logschema.NoteRef, RemoteQueryTimeout)
		case ctx.Err() != nil:
			return "", false, errors.New("could not read remote notes ref state: git ls-remote canceled")
		default:
			return "", false, fmt.Errorf("could not read %s state from the selected remote: git ls-remote failed (exit code %d)", logschema.NoteRef, gitutil.ExitCode(runErr))
		}
	}
	for _, line := range strings.Split(strings.ReplaceAll(string(stdout), "\r\n", "\n"), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		if fields[1] == logschema.NoteRef && isFullSHA(fields[0]) {
			return strings.ToLower(fields[0]), true, nil
		}
	}
	return "", false, nil
}

func localNotesOID(ctx context.Context, r gitutil.Repo) (string, error) {
	out, err := r.RunStringContext(ctx, "rev-parse", "--verify", logschema.NoteRef)
	if err != nil || out == "" {
		return "", fmt.Errorf("could not resolve local %s ref (exit code %d)", logschema.NoteRef, gitutil.ExitCode(err))
	}
	if !isFullSHA(out) {
		return "", fmt.Errorf("could not resolve local %s ref (unexpected object id)", logschema.NoteRef)
	}
	return strings.ToLower(out), nil
}

func isFullSHA(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') {
			continue
		}
		return false
	}
	return true
}

func commitExistsLocally(ctx context.Context, r gitutil.Repo, oid string) bool {
	if _, _, err := r.RunContext(ctx, "cat-file", "-e", oid+"^{commit}"); err == nil {
		return true
	}
	return false
}

// isAncestor reports whether ancestor is reachable from descendant. Both
// objects must exist in the local object store.
func isAncestor(ctx context.Context, r gitutil.Repo, ancestor, descendant string) (bool, error) {
	_, _, err := r.RunContext(ctx, "merge-base", "--is-ancestor", ancestor, descendant)
	if err == nil {
		return true, nil
	}
	if gitutil.ExitCode(err) == 1 {
		return false, nil
	}
	return false, fmt.Errorf("could not compare notes ref histories (exit code %d)", gitutil.ExitCode(err))
}

func revListCommits(ctx context.Context, r gitutil.Repo, args ...string) ([]string, error) {
	full := append([]string{"rev-list"}, args...)
	out, err := r.RunStringContext(ctx, full...)
	if err != nil {
		return nil, fmt.Errorf("could not list notes ref commits (exit code %d)", gitutil.ExitCode(err))
	}
	return strings.Fields(out), nil
}

type noteCandidate struct {
	action string
	target string
	blob   string
}

func fromLS(treeOutput string) []noteCandidate {
	var out []noteCandidate
	for _, line := range strings.Split(strings.ReplaceAll(treeOutput, "\r\n", "\n"), "\n") {
		meta, path, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 {
			continue
		}
		target := strings.ReplaceAll(strings.TrimSpace(path), "/", "")
		if !isFullSHA(target) {
			continue
		}
		out = append(out, noteCandidate{action: "added", target: strings.ToLower(target), blob: fields[2]})
	}
	return out
}

func fromDiffTree(diffOutput string) []noteCandidate {
	var out []noteCandidate
	for _, line := range strings.Split(strings.ReplaceAll(diffOutput, "\r\n", "\n"), "\n") {
		meta, path, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 5 {
			continue
		}
		target := strings.ReplaceAll(strings.TrimSpace(path), "/", "")
		if !isFullSHA(target) {
			continue
		}
		status := fields[4]
		cand := noteCandidate{target: strings.ToLower(target)}
		switch {
		case strings.HasPrefix(status, "A"):
			cand.action = "added"
			cand.blob = fields[3]
		case strings.HasPrefix(status, "D"):
			cand.action = "deleted"
		default:
			cand.action = "updated"
			cand.blob = fields[3]
		}
		out = append(out, cand)
	}
	return out
}

func blobSize(ctx context.Context, r gitutil.Repo, blob string) (int, error) {
	out, err := r.RunStringContext(ctx, "cat-file", "-s", blob)
	if err != nil {
		return 0, fmt.Errorf("could not read pending note size (exit code %d)", gitutil.ExitCode(err))
	}
	n, perr := strconv.Atoi(strings.TrimSpace(out))
	if perr != nil || n < 0 {
		return 0, errors.New("could not read pending note size (unexpected git output)")
	}
	return n, nil
}

func blobEntryCount(ctx context.Context, r gitutil.Repo, blob string) int {
	body, _, err := r.RunContext(ctx, "cat-file", "blob", blob)
	if err != nil {
		return 0
	}
	entries, perr := logschema.ParseStream(body)
	if perr != nil {
		return 0
	}
	return len(entries)
}

func previewNotes(ctx context.Context, r gitutil.Repo, candidates []noteCandidate) (listed []NotePreview, total int, remainder int, err error) {
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].target != candidates[j].target {
			return candidates[i].target < candidates[j].target
		}
		return candidates[i].action < candidates[j].action
	})
	total = len(candidates)
	limit := total
	if limit > MaxPreviewNotes {
		limit = MaxPreviewNotes
	}
	for _, c := range candidates[:limit] {
		np := NotePreview{
			Action:      c.action,
			Commit:      c.target,
			ShortCommit: c.target,
		}
		if len(np.ShortCommit) > 7 {
			np.ShortCommit = np.ShortCommit[:7]
		}
		if c.action != "deleted" && c.blob != "" {
			size, serr := blobSize(ctx, r, c.blob)
			if serr != nil {
				return nil, total, 0, serr
			}
			np.Bytes = size
			if size > MaxPreviewNoteBytes {
				// Bounded preview: never read an arbitrarily large note blob
				// into memory just to count entries; report the size and mark
				// the entry count truncated.
				np.EntriesTruncated = true
			} else {
				np.Entries = blobEntryCount(ctx, r, c.blob)
			}
		}
		listed = append(listed, np)
	}
	return listed, total, total - limit, nil
}

func previewCommits(commits []string) (listed []string, remainder int) {
	total := len(commits)
	if total > MaxPreviewCommits {
		listed = append(listed, commits[:MaxPreviewCommits]...)
		return listed, total - MaxPreviewCommits
	}
	return append(listed, commits...), 0
}

// Run computes the publication preview and, only when opts.Push is true and
// there is something to publish (or a non-force publish attempt is needed),
// performs the explicit non-force push. Preview never mutates local refs, the
// worktree/index or any remote ref.
func Run(ctx context.Context, opts Options) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	remote := strings.TrimSpace(opts.Remote)
	res := Result{NotesRef: logschema.NoteRef, DryRun: !opts.Push}
	if err := ValidateRemoteName(remote); err != nil {
		return res, err
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	configured, err := remoteConfigured(ctx, opts.Repo, remote)
	if err != nil {
		return res, err
	}
	if !configured {
		return res, errors.New("selected remote not found (must be a configured git remote name; run git remote to list remotes)")
	}
	res.Remote = remote

	localExists, err := opts.Repo.NotesRefExistsContext(ctx, logschema.NoteRef)
	if err != nil {
		return res, fmt.Errorf("could not inspect local %s ref (exit code %d)", logschema.NoteRef, gitutil.ExitCode(err))
	}
	if localExists {
		oid, oerr := localNotesOID(ctx, opts.Repo)
		if oerr != nil {
			return res, oerr
		}
		res.LocalRefPresent = true
		res.LocalOID = oid
	}
	remoteOID, remotePresent, err := readRemoteNotesRef(ctx, opts.Repo, remote)
	if err != nil {
		return res, err
	}
	res.RemoteRefPresent = remotePresent
	res.RemoteOID = remoteOID

	var pendingCommitArgs []string
	var candidates []noteCandidate
	switch {
	case !localExists && !remotePresent:
		res.Status = "no-notes"
	case !localExists && remotePresent:
		res.Status = "no-local-notes"
	case localExists && !remotePresent:
		res.Status = "pending"
		res.Pending = true
		pendingCommitArgs = []string{"--reverse", res.LocalOID}
		treeOut, terr := opts.Repo.RunStringContext(ctx, "ls-tree", "-r", res.LocalOID)
		if terr != nil {
			return res, fmt.Errorf("could not inspect local %s notes tree (exit code %d)", logschema.NoteRef, gitutil.ExitCode(terr))
		}
		candidates = fromLS(treeOut)
	case localExists && remotePresent:
		if res.LocalOID == remoteOID {
			res.Status = "synced"
			break
		}
		if !commitExistsLocally(ctx, opts.Repo, remoteOID) {
			res.Status = "diverged"
			break
		}
		remoteAncestor, aerr := isAncestor(ctx, opts.Repo, remoteOID, res.LocalOID)
		if aerr != nil {
			return res, aerr
		}
		if remoteAncestor {
			res.Status = "pending"
			res.Pending = true
			pendingCommitArgs = []string{"--reverse", remoteOID + ".." + res.LocalOID}
			diffOut, derr := opts.Repo.RunStringContext(ctx, "diff-tree", "-r", "--raw", "--no-commit-id", "--no-renames", "--no-abbrev", remoteOID, res.LocalOID)
			if derr != nil {
				return res, fmt.Errorf("could not inspect pending local notes changes (exit code %d)", gitutil.ExitCode(derr))
			}
			candidates = fromDiffTree(diffOut)
			break
		}
		localAncestor, lerr := isAncestor(ctx, opts.Repo, res.LocalOID, remoteOID)
		if lerr != nil {
			return res, lerr
		}
		if localAncestor {
			res.Status = "remote-ahead"
		} else {
			res.Status = "diverged"
		}
	}

	if res.Pending {
		commits, cerr := revListCommits(ctx, opts.Repo, pendingCommitArgs...)
		if cerr != nil {
			return res, cerr
		}
		res.PendingCommitCount = len(commits)
		res.PendingCommits, res.PendingCommitsRemainder = previewCommits(commits)
		listed, total, remainder, perr := previewNotes(ctx, opts.Repo, candidates)
		if perr != nil {
			return res, perr
		}
		res.PendingNotes = listed
		res.PendingNoteCount = total
		res.PendingNotesRemainder = remainder
	}

	if !opts.Push {
		return res, nil
	}

	switch res.Status {
	case "no-notes", "no-local-notes", "synced":
		// Safe success no-op: nothing to publish, no remote write.
		return res, nil
	case "pending", "remote-ahead", "diverged":
		if err := PushNotesRef(ctx, opts.Repo, remote); err != nil {
			res.Status = "failed"
			res.Pending = false
			return res, fmt.Errorf("could not publish %s to the selected remote: %v; the push was non-force (never forced, never deleted); fetch/integrate remote notes and retry `promptpacket publish --push`", logschema.NoteRef, err)
		}
		res.Pushed = true
		res.Status = "published"
		res.Pending = false
		return res, nil
	default:
		return res, nil
	}
}
