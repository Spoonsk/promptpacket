package publish

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
)

// MaxPushAttempts bounds reconciliation + non-force push attempts. Each
// attempt re-reads the remote notes ref, re-merges local and remote notes and
// retries the push after a collision or failed verification.
const MaxPushAttempts = 3

// FetchTimeout bounds fetching the remote notes ref/objects so a hung remote
// or helper fails value-free rather than blocking forever.
const FetchTimeout = 2 * time.Minute

// TempRefPrefix namespaces the temporary internal ref used to fetch the remote
// notes ref during publication. It is never refs/notes/promptpacket and is
// deleted after the operation; the local prompt notes ref is never force-fetched.
// Stale refs left by an interrupted/crashed run under this exact internal
// prefix are swept on later runs (never user refs or note refs).
const TempRefPrefix = "refs/promptpacket/publish-remote-"

// staleTempRefAge is how old an internal temp publish ref must be before a
// later run sweeps it, so a concurrently active publication in the same clone
// is not disturbed.
const staleTempRefAge = 5 * time.Minute

var tempRefCounter uint64

const zeroOID = "0000000000000000000000000000000000000000"

// notesPushArgs is the single non-force notes-ref push invocation used by the
// shared publication path. It is deliberately constructed here so tests can
// assert it never contains --force, a + refspec, delete or lease bypass.
func notesPushArgs(remote string) []string {
	return []string{"push", "--no-verify", remote, logschema.NoteRef + ":" + logschema.NoteRef}
}

func newTempRef() string {
	n := atomic.AddUint64(&tempRefCounter, 1)
	return fmt.Sprintf("%s%d-%d", TempRefPrefix, os.Getpid(), n)
}

type treeEntry struct {
	mode string
	oid  string
	path string
}

// mergedEntry describes the reconciled result for one path in a notes tree.
type mergedEntry struct {
	entry      treeEntry
	local      *treeEntry
	remote     *treeEntry
	mergedBody []byte
	synthetic  bool
	unbounded  bool
}

// readLocalNotesState resolves the local prompt notes ref without mutating it.
func readLocalNotesState(ctx context.Context, r gitutil.Repo) (oid string, present bool, err error) {
	exists, err := r.NotesRefExistsContext(ctx, logschema.NoteRef)
	if err != nil {
		return "", false, fmt.Errorf("could not inspect local %s ref (exit code %d)", logschema.NoteRef, gitutil.ExitCode(err))
	}
	if !exists {
		return "", false, nil
	}
	oid, err = localNotesOID(ctx, r)
	if err != nil {
		return "", false, err
	}
	return oid, true, nil
}

// fetchRemoteObjectsForPreview fetches the remote notes ref into a temporary
// internal ref (never over refs/notes/promptpacket, even when init's forced
// fetch refspec is configured) and removes that temporary ref before
// returning. It updates no persistent ref and does not write FETCH_HEAD, so
// preview leaves the local prompt notes ref, worktree and index untouched.
func fetchRemoteObjectsForPreview(ctx context.Context, r gitutil.Repo, remote string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	tempRef := newTempRef()
	_, _, _ = r.RunContext(ctx, "update-ref", "-d", tempRef)
	fetchCtx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	_, _, err := r.RunWithEnvContext(
		fetchCtx,
		[]string{"GIT_TERMINAL_PROMPT=0"},
		"fetch", "--no-tags", "--no-write-fetch-head", "--refmap=", remote, logschema.NoteRef+":"+tempRef,
	)
	cleanupTempRef(r, tempRef)
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(fetchCtx.Err(), context.DeadlineExceeded):
		return fmt.Errorf("could not read remote %s notes for preview: git fetch timed out after %s", logschema.NoteRef, FetchTimeout)
	case ctx.Err() != nil:
		return errors.New("could not read remote notes ref state for preview: git fetch canceled")
	default:
		return fmt.Errorf("could not read remote %s notes for preview: git fetch failed (exit code %d)", logschema.NoteRef, gitutil.ExitCode(err))
	}
}

// fetchRemoteRefToTempRef fetches the remote notes ref into a fresh temporary
// internal ref (never into or over refs/notes/promptpacket) and returns that
// ref name and its commit OID. The caller must clean the temp ref up.
func fetchRemoteRefToTempRef(ctx context.Context, r gitutil.Repo, remote string) (tempRef, oid string, err error) {
	if ctx == nil {
		ctx = context.Background()
	}
	tempRef = newTempRef()
	// Ensure the temp ref starts absent so a non-force fetch creates it.
	_, _, _ = r.RunContext(ctx, "update-ref", "-d", tempRef)
	fetchCtx, cancel := context.WithTimeout(ctx, FetchTimeout)
	defer cancel()
	_, _, runErr := r.RunWithEnvContext(
		fetchCtx,
		[]string{"GIT_TERMINAL_PROMPT=0"},
		"fetch", "--no-tags", "--no-write-fetch-head", "--refmap=", remote,
		logschema.NoteRef+":"+tempRef,
	)
	if runErr != nil {
		cleanupTempRef(r, tempRef)
		switch {
		case errors.Is(fetchCtx.Err(), context.DeadlineExceeded):
			return "", "", fmt.Errorf("could not fetch %s from the selected remote: git fetch timed out after %s", logschema.NoteRef, FetchTimeout)
		case ctx.Err() != nil:
			return "", "", errors.New("could not fetch remote notes ref: git fetch canceled")
		default:
			return "", "", fmt.Errorf("could not fetch %s from the selected remote: git fetch failed (exit code %d)", logschema.NoteRef, gitutil.ExitCode(runErr))
		}
	}
	out, rerr := r.RunStringContext(ctx, "rev-parse", "--verify", tempRef)
	if rerr != nil || !isFullSHA(out) {
		cleanupTempRef(r, tempRef)
		return "", "", fmt.Errorf("could not resolve fetched remote %s state (exit code %d)", logschema.NoteRef, gitutil.ExitCode(rerr))
	}
	return tempRef, strings.ToLower(out), nil
}

func cleanupTempRef(r gitutil.Repo, tempRef string) {
	if tempRef == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _, _ = r.RunContext(ctx, "update-ref", "-d", tempRef)
}

// sweepStaleTempRefs removes only stale internal publish temp refs under
// TempRefPrefix left by an interrupted/crashed run. It never touches
// refs/notes/promptpacket, other refs under refs/promptpacket/, or temp refs
// younger than staleTempRefAge (possibly an active publication in this clone).
// Best-effort: failures are ignored and never fail a preview or publication.
func sweepStaleTempRefs(ctx context.Context, r gitutil.Repo) {
	if ctx == nil {
		ctx = context.Background()
	}
	out, err := r.RunStringContext(ctx, "for-each-ref", "--format=%(refname)", "refs/promptpacket/")
	if err != nil {
		return
	}
	common := r.CommonGitDirContext(ctx)
	for _, ref := range strings.Fields(out) {
		if !strings.HasPrefix(ref, TempRefPrefix) || ref == TempRefPrefix {
			continue
		}
		refPath := filepath.Join(common, filepath.FromSlash(ref))
		info, statErr := os.Stat(refPath)
		if statErr == nil {
			if time.Since(info.ModTime()) < staleTempRefAge {
				continue
			}
		} else if !os.IsNotExist(statErr) {
			continue
		}
		// Loose ref old enough, or a packed/missing loose ref under our exact
		// temp prefix: remove it. Objects stay in the object store.
		_, _, _ = r.RunContext(ctx, "update-ref", "-d", ref)
	}
}

func isNotePath(path string) bool {
	cleaned := strings.ReplaceAll(path, "/", "")
	return len(cleaned) == 40 && isFullSHA(cleaned)
}

func noteTarget(path string) string {
	return strings.ToLower(strings.ReplaceAll(path, "/", ""))
}

// listTreeWithContext reads a full tree as path -> entry.
func listTreeWithContext(ctx context.Context, r gitutil.Repo, oid string) (map[string]treeEntry, error) {
	stdout, _, err := r.RunContext(ctx, "ls-tree", "-r", "-z", oid)
	if err != nil {
		return nil, fmt.Errorf("could not list notes tree (exit code %d)", gitutil.ExitCode(err))
	}
	out := make(map[string]treeEntry)
	for _, token := range bytes.Split(stdout, []byte{0}) {
		if len(token) == 0 {
			continue
		}
		meta, path, ok := strings.Cut(string(token), "\t")
		if !ok || path == "" {
			continue
		}
		fields := strings.Fields(meta)
		if len(fields) < 3 || !isFullSHA(fields[2]) {
			continue
		}
		out[path] = treeEntry{mode: fields[0], oid: strings.ToLower(fields[2]), path: path}
	}
	return out, nil
}

func readBlobBytes(ctx context.Context, r gitutil.Repo, blob string) ([]byte, error) {
	body, _, err := r.RunContext(ctx, "cat-file", "blob", blob)
	if err != nil {
		return nil, fmt.Errorf("could not read notes blob (exit code %d)", gitutil.ExitCode(err))
	}
	return body, nil
}

func hashObject(ctx context.Context, r gitutil.Repo, body []byte, write bool) (string, error) {
	args := []string{"hash-object"}
	if write {
		args = append(args, "-w")
	}
	args = append(args, "--stdin")
	out, _, err := r.RunInputContext(ctx, body, args...)
	if err != nil {
		return "", fmt.Errorf("could not hash reconciled notes blob (exit code %d)", gitutil.ExitCode(err))
	}
	oid := strings.TrimSpace(string(out))
	if !isFullSHA(oid) {
		return "", errors.New("could not hash reconciled notes blob (unexpected object id)")
	}
	return strings.ToLower(oid), nil
}

// splitContainers splits a note body into its top-level JSON objects when the
// body is a valid stream of prompt-log containers. It returns ok=false when
// any part is not a valid container so callers can fall back to a raw
// deterministic concatenation that preserves both note bodies verbatim.
func splitContainers(body []byte) (parts [][]byte, ok bool) {
	if len(bytes.TrimSpace(body)) == 0 {
		return nil, false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	for {
		var raw json.RawMessage
		err := dec.Decode(&raw)
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, false
		}
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || trimmed[0] != '{' {
			return nil, false
		}
		if _, perr := logschema.ParseStream(trimmed); perr != nil {
			return nil, false
		}
		parts = append(parts, trimmed)
	}
	if len(parts) == 0 {
		return nil, false
	}
	return parts, true
}

// mergeNoteBodies reconciles two different note payloads for the same target
// commit without dropping either author's content. Valid prompt-log container
// streams are merged by exact-container union (deduplicated and ordered
// deterministically) separated like native git notes concatenation so every
// reader (extract/history/review-table/backfill) parses all containers. Any
// non-container note falls back to a deterministic blank-line concatenation
// that preserves both bodies verbatim.
func mergeNoteBodies(a, b []byte) []byte {
	if bytes.Equal(a, b) {
		return a
	}
	if len(bytes.TrimSpace(a)) == 0 {
		return b
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return a
	}
	if bytes.Compare(a, b) > 0 {
		a, b = b, a
	}
	ca, oka := splitContainers(a)
	cb, okb := splitContainers(b)
	if oka && okb {
		seen := make(map[string]bool)
		parts := make([][]byte, 0, len(ca)+len(cb))
		add := func(chunks [][]byte) {
			for _, ch := range chunks {
				key := string(bytes.TrimSpace(ch))
				if key == "" || seen[key] {
					continue
				}
				seen[key] = true
				parts = append(parts, []byte(key))
			}
		}
		add(ca)
		add(cb)
		sort.Slice(parts, func(i, j int) bool { return bytes.Compare(parts[i], parts[j]) < 0 })
		var buf bytes.Buffer
		for i, p := range parts {
			if i > 0 {
				buf.WriteString("\n\n")
			}
			buf.Write(p)
		}
		buf.WriteByte('\n')
		return buf.Bytes()
	}
	ta := bytes.TrimRight(a, "\n")
	tb := bytes.TrimRight(b, "\n")
	var buf bytes.Buffer
	buf.Write(ta)
	buf.WriteString("\n\n")
	buf.Write(tb)
	buf.WriteByte('\n')
	return buf.Bytes()
}

func chooseMode(local *treeEntry, remote *treeEntry) string {
	if local != nil && local.mode != "" {
		return local.mode
	}
	if remote != nil && remote.mode != "" {
		return remote.mode
	}
	return "100644"
}

// planMerge builds the deterministic reconciled notes tree from local and
// remote trees. Every path from either side is kept. Notes present on only one
// side are kept verbatim; notes for the same target commit with different
// payloads keep both payloads via mergeNoteBodies. Notes are keyed by target
// commit (not raw tree path), so mixed notes-tree layouts (flat <40hex> vs
// fanout ab/<38hex>) for the same target merge as one note instead of producing
// duplicate tree entries; when both layouts exist the lexicographically
// smallest existing path is chosen deterministically. In write mode new blobs
// are written to the object database; in preview mode nothing is written and
// conflicts larger than MaxPreviewNoteBytes are classified conservatively as
// differing from both sides.
func planMerge(ctx context.Context, r gitutil.Repo, localTree, remoteTree map[string]treeEntry, write bool) (map[string]treeEntry, map[string]mergedEntry, error) {
	type targetSide struct {
		entry *treeEntry
		path  string
	}
	type targetPair struct {
		local  targetSide
		remote targetSide
	}
	nonNotePaths := make(map[string]bool, len(localTree)+len(remoteTree))
	targets := make(map[string]*targetPair, len(localTree)+len(remoteTree))
	getTarget := func(target string) *targetPair {
		tp, ok := targets[target]
		if !ok {
			tp = &targetPair{}
			targets[target] = tp
		}
		return tp
	}
	for p, e := range localTree {
		if !isNotePath(p) {
			nonNotePaths[p] = true
			continue
		}
		v := e
		tp := getTarget(noteTarget(p))
		tp.local = targetSide{entry: &v, path: p}
	}
	for p, e := range remoteTree {
		if !isNotePath(p) {
			nonNotePaths[p] = true
			continue
		}
		v := e
		tp := getTarget(noteTarget(p))
		tp.remote = targetSide{entry: &v, path: p}
	}

	mergedTree := make(map[string]treeEntry, len(localTree)+len(remoteTree))
	noteEntries := make(map[string]mergedEntry)

	nonNoteSorted := make([]string, 0, len(nonNotePaths))
	for p := range nonNotePaths {
		nonNoteSorted = append(nonNoteSorted, p)
	}
	sort.Strings(nonNoteSorted)
	for _, path := range nonNoteSorted {
		lp, lok := localTree[path]
		rp, rok := remoteTree[path]
		// Preserve non-note tree entries: union; if both differ keep the local
		// entry deterministically (prompt notes are the only merged content
		// contract).
		switch {
		case lok:
			mergedTree[path] = lp
		case rok:
			mergedTree[path] = rp
		}
	}
	// Re-check: a path deemed non-note cannot also be a note path by key; the
	// note-target pass below only writes normalized note paths.

	targetList := make([]string, 0, len(targets))
	for t := range targets {
		targetList = append(targetList, t)
	}
	sort.Strings(targetList)
	for _, target := range targetList {
		tp := targets[target]
		var lp, rp treeEntry
		lok := tp.local.entry != nil
		rok := tp.remote.entry != nil
		if lok {
			lp = *tp.local.entry
		}
		if rok {
			rp = *tp.remote.entry
		}
		// Normalize the merged path for this target: keep the common path, or
		// pick one existing path deterministically when layouts differ.
		path := ""
		switch {
		case lok && rok:
			path = tp.local.path
			if tp.remote.path != tp.local.path {
				if tp.remote.path < tp.local.path {
					path = tp.remote.path
				} else {
					path = tp.local.path
				}
			}
		case lok:
			path = tp.local.path
		case rok:
			path = tp.remote.path
		}
		me := mergedEntry{}
		if lok {
			me.local = tp.local.entry
		}
		if rok {
			me.remote = tp.remote.entry
		}
		switch {
		case lok && !rok:
			me.entry = lp
		case !lok && rok:
			me.entry = rp
		case lok && rok:
			if lp.oid == rp.oid {
				me.entry = treeEntry{mode: chooseMode(me.local, me.remote), oid: lp.oid, path: path}
			} else {
				me.synthetic = true
				me.entry = treeEntry{mode: chooseMode(me.local, me.remote), path: path}
				if write {
					lb, err := readBlobBytes(ctx, r, lp.oid)
					if err != nil {
						return nil, nil, err
					}
					rb, err := readBlobBytes(ctx, r, rp.oid)
					if err != nil {
						return nil, nil, err
					}
					body := mergeNoteBodies(lb, rb)
					oid, err := hashObject(ctx, r, body, true)
					if err != nil {
						return nil, nil, err
					}
					me.entry.oid = oid
					if len(body) <= MaxPreviewNoteBytes {
						me.mergedBody = body
					}
				} else {
					lsize, lerr := blobSize(ctx, r, lp.oid)
					rsize, rerr := blobSize(ctx, r, rp.oid)
					if lerr == nil && rerr == nil && lsize <= MaxPreviewNoteBytes && rsize <= MaxPreviewNoteBytes {
						lb, err := readBlobBytes(ctx, r, lp.oid)
						if err != nil {
							return nil, nil, err
						}
						rb, err := readBlobBytes(ctx, r, rp.oid)
						if err != nil {
							return nil, nil, err
						}
						body := mergeNoteBodies(lb, rb)
						oid, err := hashObject(ctx, r, body, false)
						if err != nil {
							return nil, nil, err
						}
						me.entry.oid = oid
						if len(body) <= MaxPreviewNoteBytes {
							me.mergedBody = body
						}
					} else {
						// Conservative bounded preview: a conflict involving a
						// note larger than the preview bound differs from both
						// sides; entry oid stays empty (sentinel "differs").
						me.unbounded = true
					}
				}
			}
		}
		me.entry.path = path
		noteEntries[path] = me
		mergedTree[path] = me.entry
	}
	return mergedTree, noteEntries, nil
}

func treesEqual(a, b map[string]treeEntry) bool {
	if len(a) != len(b) {
		return false
	}
	for p, ae := range a {
		be, ok := b[p]
		if !ok || ae.mode != be.mode || ae.oid != be.oid {
			return false
		}
	}
	return true
}

// createNotesCommit writes a merged notes tree and merge commit object (no
// ref update) with the given parents and returns the commit OID.
func createNotesCommit(ctx context.Context, r gitutil.Repo, mergedTree map[string]treeEntry, parents []string) (string, error) {
	common := r.CommonGitDirContext(ctx)
	dir := filepath.Join(common, "promptpacket")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", errors.New("could not create temporary notes merge index directory")
	}
	tmp, err := os.CreateTemp(dir, "publish-index-*")
	if err != nil {
		return "", errors.New("could not create temporary notes merge index")
	}
	indexPath := tmp.Name()
	_ = tmp.Close()
	_ = os.Remove(indexPath)
	defer func() {
		_ = os.Remove(indexPath)
		_ = os.Remove(indexPath + ".lock")
	}()
	env := []string{"GIT_INDEX_FILE=" + filepath.ToSlash(indexPath)}
	if _, _, err := r.RunWithEnvContext(ctx, env, "read-tree", "--empty"); err != nil {
		return "", fmt.Errorf("could not build reconciled notes tree (exit code %d)", gitutil.ExitCode(err))
	}
	paths := make([]string, 0, len(mergedTree))
	for p := range mergedTree {
		paths = append(paths, p)
	}
	sort.Strings(paths)
	for _, p := range paths {
		e := mergedTree[p]
		if e.oid == "" {
			continue
		}
		mode := e.mode
		if mode == "" {
			mode = "100644"
		}
		_, _, err := r.RunWithEnvContext(ctx, env, "update-index", "--add", "--cacheinfo", mode+","+e.oid+","+p)
		if err != nil {
			return "", fmt.Errorf("could not index reconciled notes tree (exit code %d)", gitutil.ExitCode(err))
		}
	}
	treeOut, _, err := r.RunWithEnvContext(ctx, env, "write-tree")
	if err != nil {
		return "", fmt.Errorf("could not write reconciled notes tree (exit code %d)", gitutil.ExitCode(err))
	}
	treeOID := strings.TrimSpace(string(treeOut))
	if !isFullSHA(treeOID) {
		return "", errors.New("could not write reconciled notes tree (unexpected tree id)")
	}
	args := []string{"commit-tree", treeOID}
	for _, p := range parents {
		args = append(args, "-p", p)
	}
	args = append(args, "-m", "PromptPacket notes reconciliation merge")
	commitOut, _, err := r.RunWithEnvContext(ctx, env, args...)
	if err != nil {
		return "", fmt.Errorf("could not create reconciled notes commit (exit code %d)", gitutil.ExitCode(err))
	}
	commitOID := strings.TrimSpace(string(commitOut))
	if !isFullSHA(commitOID) {
		return "", errors.New("could not create reconciled notes commit (unexpected object id)")
	}
	return strings.ToLower(commitOID), nil
}

// updateLocalNotesRef atomically moves refs/notes/promptpacket from oldOID
// (zero/absent when empty) to newOID, refusing to overwrite concurrent local
// note attaches. A failure means the local ref changed concurrently.
func updateLocalNotesRef(ctx context.Context, r gitutil.Repo, newOID, oldOID string) error {
	expected := oldOID
	if expected == "" {
		expected = zeroOID
	}
	_, _, err := r.RunContext(ctx, "update-ref", logschema.NoteRef, newOID, expected)
	if err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("could not update local %s ref: canceled", logschema.NoteRef)
		}
		return fmt.Errorf("could not update local %s ref atomically (exit code %d)", logschema.NoteRef, gitutil.ExitCode(err))
	}
	return nil
}
