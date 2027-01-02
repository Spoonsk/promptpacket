// Package publish implements the explicit, user-initiated publication of the
// prompt notes ref (refs/notes/promptpacket) to a configured git remote.
// Preview is the default and performs only read-only inspection of local and
// remote refs (plus a no-ref object fetch when remote notes must be merged in
// the preview); actual publication requires an explicit non-force push and
// reconciles both authors' notes without force-pushing or dropping notes. The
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

	"github.com/Spoonsk/promptpacket/internal/config"
	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/rulelayers"
)

// SchemaVersion identifies the value-free JSON report shape.
const SchemaVersion = "promptpacket-publish/0.1"

// Preview bounds keep the preview deterministic and bounded on large notes
// refs. Remainder counts report what is not listed.
const (
	MaxPreviewCommits = 20
	MaxPreviewNotes   = 20
	// MaxPreviewNoteBytes bounds how much of any single note blob is read to
	// compute its entry count; larger notes report their size with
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

	// Unexported test seams (nil/zero in production) used by real-git tests to
	// deterministically interleave a concurrent remote update between fetch and
	// push without faking the git push failure itself.
	beforePush func(attempt int) error
	now        func() time.Time
}

func (o Options) nowTime() time.Time {
	if o.now != nil {
		return o.now().UTC()
	}
	return time.Now().UTC()
}

// NotePreview is one note in a bounded preview list. It carries no prompt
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
	Remote                        string        `json:"remote"`
	NotesRef                      string        `json:"notesRef"`
	DryRun                        bool          `json:"dryRun"`
	Status                        string        `json:"status"`
	PublicationStatus             string        `json:"publicationStatus"`
	Synced                        bool          `json:"synced"`
	Recovery                      string        `json:"recovery,omitempty"`
	LastFailure                   *FailureInfo  `json:"lastFailure,omitempty"`
	LocalRefPresent               bool          `json:"localRefPresent"`
	RemoteRefPresent              bool          `json:"remoteRefPresent"`
	LocalOID                      string        `json:"localOid,omitempty"`
	RemoteOID                     string        `json:"remoteOid,omitempty"`
	Pending                       bool          `json:"pending"`
	PendingCommitCount            int           `json:"pendingCommitCount"`
	PendingCommits                []string      `json:"pendingCommits,omitempty"`
	PendingCommitsRemainder       int           `json:"pendingCommitsRemainder"`
	PendingNoteCount              int           `json:"pendingNoteCount"`
	PendingNotes                  []NotePreview `json:"pendingNotes,omitempty"`
	PendingNotesRemainder         int           `json:"pendingNotesRemainder"`
	Reconcile                     bool          `json:"reconcile"`
	MergeFromRemoteNoteCount      int           `json:"mergeFromRemoteNoteCount"`
	MergeFromRemoteNotes          []NotePreview `json:"mergeFromRemoteNotes,omitempty"`
	MergeFromRemoteNotesRemainder int           `json:"mergeFromRemoteNotesRemainder"`
	Pushed                        bool          `json:"pushed"`
	PushAttempts                  int           `json:"pushAttempts,omitempty"`
	MergedFromRemote              bool          `json:"mergedFromRemote,omitempty"`
	Reconciled                    bool          `json:"reconciled,omitempty"`
	PushedOID                     string        `json:"pushedOid,omitempty"`
	// Withheld marks a refusal by the required-privacy/configuration gate. It
	// is intentionally excluded from the JSON report shape (json:"-") and is
	// only used to render accurate value-free human status wording.
	Withheld bool `json:"-"`
}

// RecoveryCommand is the value-free recovery hint surfaced when publication
// fails. The remote is a validated configured remote name (never a URL).
func RecoveryCommand(remote string) string {
	return fmt.Sprintf("promptpacket publish --push --remote %s", remote)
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
		notesPushArgs(remote)...,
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

func previewCommits(commits []string) (listed []string, remainder int) {
	total := len(commits)
	if total > MaxPreviewCommits {
		listed = append(listed, commits[:MaxPreviewCommits]...)
		return listed, total - MaxPreviewCommits
	}
	return append(listed, commits...), 0
}

type previewItem struct {
	action       string
	target       string
	blob         string
	body         []byte
	hasBody      bool
	fallbackBlob string
}

type mergeAnalysis struct {
	localPresent  bool
	remotePresent bool
	localOID      string
	remoteOID     string
	noteEntries   map[string]mergedEntry
}

func noteDiffersFrom(me mergedEntry, side *treeEntry) bool {
	if side == nil || me.unbounded {
		return true
	}
	if me.entry.oid == "" {
		return true
	}
	return me.entry.oid != side.oid
}

func makePreviewItem(me mergedEntry, action string) previewItem {
	item := previewItem{action: action, target: noteTarget(me.entry.path)}
	if me.mergedBody != nil {
		item.body = me.mergedBody
		item.hasBody = true
		return item
	}
	if me.unbounded || me.entry.oid == "" {
		if me.local != nil {
			item.fallbackBlob = me.local.oid
		} else if me.remote != nil {
			item.fallbackBlob = me.remote.oid
		}
		return item
	}
	item.blob = me.entry.oid
	return item
}

func buildPreviews(ctx context.Context, r gitutil.Repo, items []previewItem) (listed []NotePreview, total int, remainder int, err error) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].target != items[j].target {
			return items[i].target < items[j].target
		}
		return items[i].action < items[j].action
	})
	total = len(items)
	limit := total
	if limit > MaxPreviewNotes {
		limit = MaxPreviewNotes
	}
	for _, it := range items[:limit] {
		np := NotePreview{Action: it.action, Commit: it.target, ShortCommit: it.target}
		if len(np.ShortCommit) > 7 {
			np.ShortCommit = np.ShortCommit[:7]
		}
		switch {
		case it.hasBody:
			np.Bytes = len(it.body)
			if len(it.body) > MaxPreviewNoteBytes {
				np.EntriesTruncated = true
			} else if entries, perr := logschema.ParseStream(it.body); perr == nil {
				np.Entries = len(entries)
			} else {
				np.EntriesTruncated = true
			}
		case it.blob != "":
			size, serr := blobSize(ctx, r, it.blob)
			if serr != nil {
				return nil, total, 0, serr
			}
			np.Bytes = size
			if size > MaxPreviewNoteBytes {
				np.EntriesTruncated = true
			} else {
				np.Entries = blobEntryCount(ctx, r, it.blob)
			}
		case it.fallbackBlob != "":
			size, serr := blobSize(ctx, r, it.fallbackBlob)
			if serr != nil {
				return nil, total, 0, serr
			}
			np.Bytes = size
			np.EntriesTruncated = true
		}
		listed = append(listed, np)
	}
	return listed, total, total - limit, nil
}

func detailedPreviewStatus(a mergeAnalysis, synced bool, pendingCount, mergeCount int) string {
	switch {
	case !a.localPresent && !a.remotePresent:
		return "no-notes"
	case !a.localPresent && a.remotePresent:
		return "no-local-notes"
	case synced:
		return "synced"
	case pendingCount > 0 && mergeCount > 0:
		return "diverged"
	case pendingCount > 0:
		return "pending"
	case mergeCount > 0:
		return "remote-ahead"
	default:
		return "synced"
	}
}

// populateResultFromMerge fills the preview/publication fields from the
// reconciled note plan without writing anything.
func populateResultFromMerge(ctx context.Context, r gitutil.Repo, res *Result, a mergeAnalysis) error {
	paths := make([]string, 0, len(a.noteEntries))
	for p := range a.noteEntries {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	var pendingItems, mergeItems []previewItem
	for _, p := range paths {
		me := a.noteEntries[p]
		if noteDiffersFrom(me, me.remote) {
			action := "added"
			if me.remote != nil {
				action = "updated"
			}
			pendingItems = append(pendingItems, makePreviewItem(me, action))
		}
		if noteDiffersFrom(me, me.local) {
			action := "added"
			if me.local != nil {
				action = "updated"
			}
			mergeItems = append(mergeItems, makePreviewItem(me, action))
		}
	}
	pendingListed, pendingTotal, pendingRem, err := buildPreviews(ctx, r, pendingItems)
	if err != nil {
		return err
	}
	mergeListed, mergeTotal, mergeRem, err := buildPreviews(ctx, r, mergeItems)
	if err != nil {
		return err
	}
	res.PendingNoteCount = pendingTotal
	res.PendingNotes = pendingListed
	res.PendingNotesRemainder = pendingRem
	res.MergeFromRemoteNoteCount = mergeTotal
	res.MergeFromRemoteNotes = mergeListed
	res.MergeFromRemoteNotesRemainder = mergeRem
	res.Reconcile = mergeTotal > 0
	res.Pending = pendingTotal > 0
	res.Synced = pendingTotal == 0 && mergeTotal == 0
	// Pending commit list = distinct target commits with note content to
	// publish, bounded like pendingNotes.
	targetSet := map[string]bool{}
	for _, it := range pendingItems {
		targetSet[it.target] = true
	}
	targets := make([]string, 0, len(targetSet))
	for t := range targetSet {
		targets = append(targets, t)
	}
	sort.Strings(targets)
	res.PendingCommitCount = len(targets)
	res.PendingCommits, res.PendingCommitsRemainder = previewCommits(targets)
	res.Status = detailedPreviewStatus(a, res.Synced, pendingTotal, mergeTotal)
	if res.Synced {
		res.PublicationStatus = "synced"
	} else {
		res.PublicationStatus = "pending"
	}
	return nil
}

func applyRecordedFailure(res *Result, commonGitDir, remote, defaultRecovery string) {
	if res.PublicationStatus == "synced" {
		return
	}
	sf := LoadStatusFile(commonGitDir)
	st, ok := sf.Remotes[remote]
	if !ok || st.Status != "failed" {
		return
	}
	res.PublicationStatus = "failed"
	res.Synced = false
	res.Recovery = st.Recovery
	if res.Recovery == "" {
		res.Recovery = defaultRecovery
	}
	res.LastFailure = &FailureInfo{
		Error:    st.LastError,
		Attempts: st.Attempts,
		At:       st.LastFailureAt,
		Recovery: res.Recovery,
	}
}

// Run computes the publication preview and, only when opts.Push is true,
// performs the explicit non-force publication with reconciliation and bounded
// retry. Preview never mutates local refs, the worktree/index or any remote
// ref; it fetches remote note objects without updating refs only when the
// remote notes head is not already present locally and must be inspected for
// an accurate reconciliation preview.
func Run(ctx context.Context, opts Options) (Result, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	remote := strings.TrimSpace(opts.Remote)
	res := Result{NotesRef: logschema.NoteRef, DryRun: !opts.Push, PublicationStatus: "pending"}
	if err := ValidateRemoteName(remote); err != nil {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, err
	}
	if err := ctx.Err(); err != nil {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, err
	}
	configured, err := remoteConfigured(ctx, opts.Repo, remote)
	if err != nil {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, err
	}
	if !configured {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, errors.New("selected remote not found (must be a configured git remote name; run git remote to list remotes)")
	}
	res.Remote = remote

	if !opts.Push {
		return runPreview(ctx, opts, remote, res)
	}
	// Explicit publication is gated on configured required privacy layers being
	// in force. This runs before any temp ref creation, local notes
	// reconciliation or remote write; refusal is value-free and leaves both
	// the remote and local notes refs unchanged.
	commonGitDir := opts.Repo.CommonGitDirContext(ctx)
	eff := config.Load(config.LoadOptions{RepoRoot: opts.Repo.Root, CommonGitDir: commonGitDir})
	loaded := rulelayers.Load(opts.Repo.Root, commonGitDir)
	if ctx.Err() != nil {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, ctx.Err()
	}
	if eff.HardError() != nil || eff.PrivacyLayerUnavailable(loaded) {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		res.Withheld = true
		res.Recovery = "restore connectivity and re-pull the configured policy/rules with promptpacket init, inspect promptpacket config and promptpacket doctor, then retry promptpacket publish --push (no remote write or local notes reconciliation was attempted)"
		return res, errors.New("publication withheld: configuration or configured repository/org privacy layer is not in force; no remote write or local notes reconciliation attempted")
	}
	return runPublish(ctx, opts, remote, res)
}

func runPreview(ctx context.Context, opts Options, remote string, res Result) (Result, error) {
	sweepStaleTempRefs(ctx, opts.Repo)
	localOID, localPresent, err := readLocalNotesState(ctx, opts.Repo)
	if err != nil {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, err
	}
	res.LocalRefPresent = localPresent
	res.LocalOID = localOID
	remoteOID, remotePresent, err := readRemoteNotesRef(ctx, opts.Repo, remote)
	if err != nil {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, err
	}
	res.RemoteRefPresent = remotePresent
	res.RemoteOID = remoteOID

	if remotePresent && !commitExistsLocally(ctx, opts.Repo, remoteOID) {
		if ferr := fetchRemoteObjectsForPreview(ctx, opts.Repo, remote); ferr != nil {
			res.Status = "failed"
			res.PublicationStatus = "failed"
			return res, ferr
		}
	}
	for attempt := 0; remotePresent && !commitExistsLocally(ctx, opts.Repo, remoteOID) && attempt < 2; attempt++ {
		oid, present, rerr := readRemoteNotesRef(ctx, opts.Repo, remote)
		if rerr != nil {
			res.Status = "failed"
			res.PublicationStatus = "failed"
			return res, rerr
		}
		remotePresent = present
		if !present {
			remoteOID = ""
			res.RemoteRefPresent = false
			res.RemoteOID = ""
			break
		}
		remoteOID = oid
		res.RemoteOID = oid
		if !commitExistsLocally(ctx, opts.Repo, oid) {
			if ferr := fetchRemoteObjectsForPreview(ctx, opts.Repo, remote); ferr != nil {
				res.Status = "failed"
				res.PublicationStatus = "failed"
				return res, ferr
			}
		}
	}
	if remotePresent && !commitExistsLocally(ctx, opts.Repo, remoteOID) {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, fmt.Errorf("could not read remote %s notes state for preview (remote changed during preview; rerun)", logschema.NoteRef)
	}

	localTree := map[string]treeEntry{}
	if localPresent {
		localTree, err = listTreeWithContext(ctx, opts.Repo, localOID)
		if err != nil {
			res.Status = "failed"
			res.PublicationStatus = "failed"
			return res, err
		}
	}
	remoteTree := map[string]treeEntry{}
	if remotePresent {
		remoteTree, err = listTreeWithContext(ctx, opts.Repo, remoteOID)
		if err != nil {
			res.Status = "failed"
			res.PublicationStatus = "failed"
			return res, err
		}
	}
	_, noteEntries, err := planMerge(ctx, opts.Repo, localTree, remoteTree, false)
	if err != nil {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, err
	}
	analysis := mergeAnalysis{
		localPresent:  localPresent,
		remotePresent: remotePresent,
		localOID:      localOID,
		remoteOID:     remoteOID,
		noteEntries:   noteEntries,
	}
	if err := populateResultFromMerge(ctx, opts.Repo, &res, analysis); err != nil {
		res.Status = "failed"
		res.PublicationStatus = "failed"
		return res, err
	}
	commonGitDir := opts.Repo.CommonGitDirContext(ctx)
	applyRecordedFailure(&res, commonGitDir, remote, RecoveryCommand(remote))
	return res, nil
}

// publishFailureCause classifies the last error so the ultimate failure
// message is precise (a rejected push differs from an accepted push that
// failed post-push verification or whose local head moved during publication).
type publishFailureCause int

const (
	causePrePush publishFailureCause = iota
	causePushRejected
	causeRemoteUnverified
	causeLocalAdvanced
)

func runPublish(ctx context.Context, opts Options, remote string, res Result) (Result, error) {
	commonGitDir := opts.Repo.CommonGitDirContext(ctx)
	sweepStaleTempRefs(ctx, opts.Repo)
	recovery := RecoveryCommand(remote)
	pushAttempts := 0
	var lastErr error
	lastCause := causePrePush
	haveAnalysis := false
	var lastLocalPresent bool
	var lastLocalOID string
	var lastRemotePresent bool
	var lastRemoteOID string
	fail := func() (Result, error) {
		if lastErr == nil {
			lastErr = errors.New("publication could not complete")
		}
		reason := lastErr.Error()
		res.Status = "failed"
		res.PublicationStatus = "failed"
		res.Synced = false
		if haveAnalysis {
			res.Pending = res.PendingNoteCount > 0
			if res.PendingNoteCount == 0 && lastLocalPresent && (!lastRemotePresent || lastRemoteOID != lastLocalOID) {
				res.Pending = true
			}
		} else if lastLocalPresent && (!lastRemotePresent || lastRemoteOID != lastLocalOID) {
			res.Pending = true
		}
		res.PushAttempts = pushAttempts
		res.Pushed = false
		now := opts.nowTime()
		at := now.Format(time.RFC3339)
		res.Recovery = recovery
		res.LastFailure = &FailureInfo{Error: reason, Attempts: pushAttempts, At: at, Recovery: recovery}
		recordFailure(commonGitDir, remote, lastLocalOID, lastRemoteOID, reason, recovery, pushAttempts, now)
		switch {
		case lastCause == causePushRejected && pushAttempts > 0:
			return res, fmt.Errorf("could not publish %s to the selected remote: non-force push failed and retries exhausted after %d attempt(s) (%v); the push was never forced and never deleted; local reconciled notes were retained and the remote notes ref was left at its last valid state; resolve the cause and rerun %s", logschema.NoteRef, pushAttempts, lastErr, recovery)
		case lastCause == causeRemoteUnverified && pushAttempts > 0:
			return res, fmt.Errorf("could not publish %s to the selected remote: post-push verification failed and retries exhausted after %d push attempt(s) (%v); the published notes head was not verified on the remote notes ref, so publication is not reported as success; local notes were retained; inspect the remote notes ref and rerun %s", logschema.NoteRef, pushAttempts, lastErr, recovery)
		case lastCause == causeLocalAdvanced && pushAttempts > 0:
			return res, fmt.Errorf("could not publish %s to the selected remote: local notes head advanced during publication and retries exhausted after %d push attempt(s) (%v); newest local notes are not yet published; local notes were retained; rerun %s", logschema.NoteRef, pushAttempts, lastErr, recovery)
		case pushAttempts > 0:
			return res, fmt.Errorf("could not publish %s to the selected remote: publication did not complete after %d attempt(s) (%v); the push is always non-force (never forced, never deleted); local notes were retained; resolve the cause and rerun %s", logschema.NoteRef, pushAttempts, lastErr, recovery)
		default:
			return res, fmt.Errorf("could not publish %s to the selected remote: publication failed before any push attempt (%v); the push is always non-force (never forced, never deleted); local notes were retained; resolve the cause and rerun %s", logschema.NoteRef, lastErr, recovery)
		}
	}

	for iter := 1; iter <= MaxPushAttempts; iter++ {
		if err := ctx.Err(); err != nil {
			lastErr = errors.New("publication canceled")
			lastCause = causePrePush
			return fail()
		}
		localOID, localPresent, err := readLocalNotesState(ctx, opts.Repo)
		if err != nil {
			lastErr = err
			lastCause = causePrePush
			return fail()
		}
		remoteOID, remotePresent, err := readRemoteNotesRef(ctx, opts.Repo, remote)
		if err != nil {
			lastErr = err
			lastCause = causePrePush
			return fail()
		}
		lastLocalPresent, lastLocalOID = localPresent, localOID
		if iter == 1 {
			res.LocalRefPresent = localPresent
			res.LocalOID = localOID
			res.RemoteRefPresent = remotePresent
			res.RemoteOID = remoteOID
		}

		remoteTree := map[string]treeEntry{}
		if remotePresent {
			tempRef, fetchedOID, ferr := fetchRemoteRefToTempRef(ctx, opts.Repo, remote)
			if ferr != nil {
				lastErr = ferr
				lastCause = causePrePush
				lastRemotePresent, lastRemoteOID = remotePresent, remoteOID
				continue
			}
			remoteOID = fetchedOID
			if iter == 1 {
				res.RemoteOID = fetchedOID
			}
			if remoteTree, err = listTreeWithContext(ctx, opts.Repo, remoteOID); err != nil {
				cleanupTempRef(opts.Repo, tempRef)
				lastErr = err
				lastCause = causePrePush
				lastRemotePresent, lastRemoteOID = true, remoteOID
				continue
			}
			cleanupTempRef(opts.Repo, tempRef)
		}
		lastRemotePresent, lastRemoteOID = remotePresent, remoteOID

		localTree := map[string]treeEntry{}
		if localPresent {
			localTree, err = listTreeWithContext(ctx, opts.Repo, localOID)
			if err != nil {
				lastErr = err
				lastCause = causePrePush
				return fail()
			}
		}

		if !localPresent && !remotePresent {
			res.Status = "no-notes"
			res.PublicationStatus = "synced"
			res.Synced = true
			res.Pending = false
			res.PendingNoteCount = 0
			res.PendingCommitCount = 0
			res.PendingNotes = nil
			res.PendingCommits = nil
			res.MergeFromRemoteNoteCount = 0
			res.MergeFromRemoteNotes = nil
			res.Reconcile = false
			res.PushAttempts = pushAttempts
			res.Pushed = false
			res.Recovery = ""
			res.LastFailure = nil
			recordSuccess(commonGitDir, remote, "", "", pushAttempts, opts.nowTime())
			return res, nil
		}

		mergedTree, noteEntries, err := planMerge(ctx, opts.Repo, localTree, remoteTree, true)
		if err != nil {
			lastErr = err
			lastCause = causePrePush
			return fail()
		}
		analysis := mergeAnalysis{
			localPresent:  localPresent,
			remotePresent: remotePresent,
			localOID:      localOID,
			remoteOID:     remoteOID,
			noteEntries:   noteEntries,
		}
		if err := populateResultFromMerge(ctx, opts.Repo, &res, analysis); err != nil {
			lastErr = err
			lastCause = causePrePush
			return fail()
		}
		haveAnalysis = true

		mergedEqualsRemote := remotePresent && treesEqual(mergedTree, remoteTree)
		mergedEqualsLocal := localPresent && treesEqual(mergedTree, localTree)

		if mergedEqualsRemote {
			// The remote already contains every note the merged result would
			// have. Integrate remote notes into local (never discarding
			// local notes, since the merged tree equals remote) and finish
			// synced without a remote write.
			if !localPresent || localOID != remoteOID {
				if err := updateLocalNotesRef(ctx, opts.Repo, remoteOID, localOID); err != nil {
					lastErr = err
					lastCause = causePrePush
					continue
				}
			}
			res.Status = "synced"
			res.PublicationStatus = "synced"
			res.Synced = true
			res.Pending = false
			res.MergedFromRemote = res.Reconcile || !localPresent || localOID != remoteOID
			res.Reconciled = res.Reconcile
			res.Recovery = ""
			res.LastFailure = nil
			res.PushAttempts = pushAttempts
			res.Pushed = false
			recordSuccess(commonGitDir, remote, remoteOID, remoteOID, pushAttempts, opts.nowTime())
			return res, nil
		}

		mergedOID := ""
		var mergeErr error
		switch {
		case !remotePresent:
			// Remote notes ref absent: publish local notes head directly.
			mergedOID = localOID
			if !mergedEqualsLocal && localPresent {
				mergedOID, mergeErr = createNotesCommit(ctx, opts.Repo, mergedTree, []string{localOID})
				if mergeErr != nil {
					lastErr = mergeErr
					lastCause = causePrePush
					return fail()
				}
				if err := updateLocalNotesRef(ctx, opts.Repo, mergedOID, localOID); err != nil {
					lastErr = err
					lastCause = causePrePush
					continue
				}
			}
		case mergedEqualsLocal && localPresent:
			remoteAncestor, aerr := isAncestor(ctx, opts.Repo, remoteOID, localOID)
			if aerr != nil {
				lastErr = aerr
				lastCause = causePrePush
				return fail()
			}
			if remoteAncestor {
				mergedOID = localOID
			} else {
				mergedOID, mergeErr = createNotesCommit(ctx, opts.Repo, mergedTree, []string{localOID, remoteOID})
				if mergeErr != nil {
					lastErr = mergeErr
					lastCause = causePrePush
					return fail()
				}
				if err := updateLocalNotesRef(ctx, opts.Repo, mergedOID, localOID); err != nil {
					lastErr = err
					lastCause = causePrePush
					continue
				}
			}
		default:
			parents := make([]string, 0, 2)
			if localPresent {
				parents = append(parents, localOID)
			}
			parents = append(parents, remoteOID)
			mergedOID, mergeErr = createNotesCommit(ctx, opts.Repo, mergedTree, parents)
			if mergeErr != nil {
				lastErr = mergeErr
				lastCause = causePrePush
				return fail()
			}
			if !localPresent || mergedOID != localOID {
				if err := updateLocalNotesRef(ctx, opts.Repo, mergedOID, localOID); err != nil {
					lastErr = err
					lastCause = causePrePush
					continue
				}
			}
		}
		lastLocalPresent, lastLocalOID = true, mergedOID
		if opts.beforePush != nil {
			if err := opts.beforePush(pushAttempts + 1); err != nil {
				lastErr = err
				lastCause = causePrePush
				return fail()
			}
		}
		pushAttempts++
		if err := PushNotesRef(ctx, opts.Repo, remote); err != nil {
			lastErr = err
			lastCause = causePushRejected
			continue
		}
		postOID, postPresent, verr := readRemoteNotesRef(ctx, opts.Repo, remote)
		if verr != nil {
			lastErr = fmt.Errorf("could not verify remote %s state after push: %v", logschema.NoteRef, verr)
			lastCause = causeRemoteUnverified
			continue
		}
		if !postPresent || postOID != mergedOID {
			lastErr = errors.New("remote notes ref did not match the published notes head after push; publication not verified")
			lastCause = causeRemoteUnverified
			continue
		}
		curLocal, curPresent, lerr := readLocalNotesState(ctx, opts.Repo)
		if lerr != nil {
			lastErr = lerr
			lastCause = causeLocalAdvanced
			continue
		}
		if !curPresent || curLocal != mergedOID {
			lastErr = errors.New("local notes ref advanced during publication; newest local notes are not yet published")
			lastCause = causeLocalAdvanced
			continue
		}
		res.Pushed = true
		res.PushedOID = mergedOID
		res.PushAttempts = pushAttempts
		res.Status = "published"
		res.PublicationStatus = "synced"
		res.Synced = true
		res.Pending = false
		res.Reconciled = res.Reconcile
		res.MergedFromRemote = res.Reconcile
		res.Recovery = ""
		res.LastFailure = nil
		recordSuccess(commonGitDir, remote, mergedOID, mergedOID, pushAttempts, opts.nowTime())
		return res, nil
	}
	return fail()
}
