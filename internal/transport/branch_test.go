package transport

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/logschema"
)

func syntheticOID(digit string) string {
	return strings.Repeat(digit, 40)
}

func syntheticReflogLine(oldDigit, newDigit string, sec int64, action string) string {
	line := fmt.Sprintf("%s %s Test <test@example.invalid> %d +0000", syntheticOID(oldDigit), syntheticOID(newDigit), sec)
	if action != "" {
		line += "\t" + action
	}
	return line
}

func syntheticReflog(events ...string) []byte {
	return []byte(strings.Join(events, "\n") + "\n")
}

func branchSet(names ...string) map[string]bool {
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

func entryAtEpoch(id string, sec int64) logschema.Entry {
	return entryAt(id, time.Unix(sec, 0).UTC().Format(time.RFC3339Nano))
}

func entryAt(id, ts string) logschema.Entry {
	return logschema.Entry{
		SchemaVersion: logschema.SchemaVersion,
		EntryID:       id,
		Conversation:  logschema.Conversation{Source: "opencode", ID: "ses_branch_unit"},
		Sequence:      1,
		Timestamp:     ts,
		Prompt:        "Synthetic branch attribution unit prompt",
		Model:         logschema.Model{Name: "Claude Sonnet", Version: "4.5", RawID: "claude-sonnet-4-5"},
	}
}

func TestAttachTimeAttributionAttributesBranchSwitchPerEntry(t *testing.T) {
	raw := syntheticReflog(
		syntheticReflogLine("0", "1", 1700000000, "commit (initial): init"),
		syntheticReflogLine("1", "2", 1700000100, "checkout: moving from main to feature/x"),
		syntheticReflogLine("2", "3", 1700000200, "commit: feature work"),
	)
	events, ok := parseHeadReflog(raw)
	if !ok {
		t.Fatal("synthetic reflog did not parse")
	}
	entries := []logschema.Entry{
		entryAt("main-before-switch", "2023-11-14T22:14:10.500Z"), // 1700000050.500Z
		entryAt("same-second-as-switch", "2023-11-14T22:15:00.250Z"),
		entryAt("feature-after-switch", "2023-11-14T22:15:50Z"),
		entryAt("same-second-as-commit", "2023-11-14T22:16:40.750Z"),
		entryAt("feature-after-commit", "2023-11-14T22:18:20Z"),
		entryAt("before-oldest-record", "2023-11-14T22:12:30Z"),
	}
	legacy := entryAt("legacy-v01", "2023-11-14T22:15:50Z")
	legacy.SchemaVersion = logschema.LegacySchemaVersion
	capture := entryAt("capture-stamped", "2023-11-14T22:15:50Z")
	capture.Branch = "capture/branch"
	capture.BranchBasis = logschema.BranchBasisCapture
	capture.SchemaVersion = logschema.LegacySchemaVersion
	explicitUnknown := entryAt("explicit-unknown", "2023-11-14T22:15:50Z")
	explicitUnknown.BranchBasis = logschema.BranchBasisUnknown
	entries = append(entries, legacy, capture, explicitUnknown)

	out := attributeEntriesFromReflog(entries, events, true, "feature/x", branchSet("main", "feature/x"))
	byID := map[string]logschema.Entry{}
	for _, e := range out {
		byID[e.EntryID] = e
		if e.SchemaVersion != logschema.SchemaVersion {
			t.Errorf("entry %s schemaVersion = %q, want stamped %q", e.EntryID, e.SchemaVersion, logschema.SchemaVersion)
		}
	}
	expect := map[string]struct {
		branch string
		basis  string
	}{
		"main-before-switch":    {"main", logschema.BranchBasisReflog},
		"same-second-as-switch": {"", logschema.BranchBasisUnknown},
		"feature-after-switch":  {"feature/x", logschema.BranchBasisReflog},
		"same-second-as-commit": {"feature/x", logschema.BranchBasisReflog},
		"feature-after-commit":  {"feature/x", logschema.BranchBasisReflog},
		"before-oldest-record":  {"", logschema.BranchBasisUnknown},
		"legacy-v01":            {"feature/x", logschema.BranchBasisReflog},
		"capture-stamped":       {"capture/branch", logschema.BranchBasisCapture},
		"explicit-unknown":      {"", logschema.BranchBasisUnknown},
	}
	for id, want := range expect {
		got := byID[id]
		if got.Branch != want.branch || got.BranchBasis != want.basis {
			t.Errorf("%s = branch %q basis %q, want branch %q basis %q", id, got.Branch, got.BranchBasis, want.branch, want.basis)
		}
	}
	// Entries attributed to the feature branch are not all assigned the commit
	// branch: the pre-switch entry stays on main.
	if byID["main-before-switch"].Branch == "feature/x" {
		t.Errorf("pre-switch entry attributed to commit branch")
	}
	body, err := logschema.EncodeContainer(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "null") {
		t.Errorf("attributed entries encoded null: %s", body)
	}
	for _, e := range out {
		if e.BranchBasis == logschema.BranchBasisUnknown && strings.Contains(string(body), `"entryId":"`+e.EntryID+`"`) {
			fragStart := strings.Index(string(body), `"entryId":"`+e.EntryID+`"`)
			fragEnd := strings.Index(string(body)[fragStart:], "}")
			if fragEnd > 0 {
				frag := string(body)[fragStart : fragStart+fragEnd]
				if strings.Contains(frag, `"branch":`) {
					t.Errorf("unknown entry %s emitted a branch field: %s", e.EntryID, frag)
				}
			}
		}
	}
}

func TestDetachedHeadAndAmbiguousCheckoutsResolveUnknown(t *testing.T) {
	// Detached at a commit hash: the entry after the checkout is unknown.
	rawDetached := syntheticReflog(
		syntheticReflogLine("0", "1", 1700000000, "commit (initial): init"),
		syntheticReflogLine("1", "2", 1700000100, "checkout: moving from main to "+syntheticOID("2")),
		syntheticReflogLine("2", "3", 1700000200, "commit: detached work"),
	)
	events, ok := parseHeadReflog(rawDetached)
	if !ok {
		t.Fatal("detached synthetic reflog did not parse")
	}
	out := attributeEntriesFromReflog([]logschema.Entry{
		entryAt("on-main", "2023-11-14T22:14:10Z"),
		entryAt("detached", "2023-11-14T22:15:50Z"),
	}, events, true, "", branchSet("main"))
	if out[0].Branch != "main" || out[0].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("entry before detached checkout = %q/%q, want main/reflog", out[0].Branch, out[0].BranchBasis)
	}
	if out[1].Branch != "" || out[1].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("detached interval entry = %q/%q, want unknown", out[1].Branch, out[1].BranchBasis)
	}

	// Detached then back on main: the detached interval is still unknown, the
	// interval after returning is known main.
	rawBack := syntheticReflog(
		syntheticReflogLine("0", "1", 1700000000, "commit (initial): init"),
		syntheticReflogLine("1", "2", 1700000100, "checkout: moving from main to "+syntheticOID("2")),
		syntheticReflogLine("2", "1", 1700000300, "checkout: moving from "+syntheticOID("2")+" to main"),
	)
	eventsBack, ok := parseHeadReflog(rawBack)
	if !ok {
		t.Fatal("detached-and-back synthetic reflog did not parse")
	}
	back := attributeEntriesFromReflog([]logschema.Entry{
		entryAt("detached-interval", "2023-11-14T22:15:50Z"),
		entryAt("back-on-main", "2023-11-14T22:19:00Z"),
	}, eventsBack, true, "main", branchSet("main"))
	if back[0].Branch != "" || back[0].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("detached interval = %q/%q, want unknown", back[0].Branch, back[0].BranchBasis)
	}
	if back[1].Branch != "main" || back[1].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("returned interval = %q/%q, want main/reflog", back[1].Branch, back[1].BranchBasis)
	}

	// Ambiguous `checkout --detach <current-branch>` reflog line (from main to
	// main) with a detached current state is unknown after the event.
	rawAmbiguous := syntheticReflog(
		syntheticReflogLine("0", "1", 1700000000, "commit (initial): init"),
		syntheticReflogLine("1", "1", 1700000100, "checkout: moving from main to main"),
	)
	eventsAmbiguous, ok := parseHeadReflog(rawAmbiguous)
	if !ok {
		t.Fatal("ambiguous synthetic reflog did not parse")
	}
	ambOut := attributeEntriesFromReflog([]logschema.Entry{
		entryAt("before", "2023-11-14T22:14:10Z"),
		entryAt("after", "2023-11-14T22:15:50Z"),
	}, eventsAmbiguous, true, "", branchSet("main"))
	if ambOut[0].Branch != "main" {
		t.Errorf("entry before ambiguous checkout = %q, want main", ambOut[0].Branch)
	}
	if ambOut[1].Branch != "" || ambOut[1].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("entry after detached ambiguous checkout = %q/%q, want unknown", ambOut[1].Branch, ambOut[1].BranchBasis)
	}
	// The same message with an attached current state resolves to the branch.
	attachedOut := attributeEntriesFromReflog([]logschema.Entry{
		entryAt("after-attached", "2023-11-14T22:15:50Z"),
	}, eventsAmbiguous, true, "main", branchSet("main"))
	if attachedOut[0].Branch != "main" {
		t.Errorf("entry after attached no-op checkout = %q, want main", attachedOut[0].Branch)
	}
}

func TestDropTrailingCommitReflogEventMakesPostCommitDeterministic(t *testing.T) {
	// Simulate a commit event whose timestamp is earlier than the prior event
	// (clock skew): commit-msg saw only the prior event; post-commit drops its
	// own new HEAD event before parsing/validation so it sees the same state.
	commitOID := syntheticOID("9")
	raw := syntheticReflog(
		syntheticReflogLine("0", "1", 1700000200, "commit (initial): init"),
		syntheticReflogLine("1", "9", 1700000100, "commit: after clock skew"),
	)
	kept, droppedOrphan := dropTrailingReflogEventForCommit(raw, commitOID)
	if droppedOrphan {
		t.Errorf("skewed normal commit event misidentified as orphan start")
	}
	events, ok := parseHeadReflog(kept)
	if !ok {
		t.Fatalf("reflog after dropping trailing commit event did not parse")
	}
	if len(events) != 1 || events[0].newOID != syntheticOID("1") {
		t.Fatalf("events after dropping trailing commit = %+v", events)
	}
	// A non-matching trailing event is left untouched.
	untouched, orphan := dropTrailingReflogEventForCommit(raw, syntheticOID("8"))
	if string(untouched) != string(raw) || orphan {
		t.Errorf("unrelated trailing event dropped: %q orphan=%v", untouched, orphan)
	}
	// Dropping the only event leaves an empty reflog (all unknown).
	single, orphan := dropTrailingReflogEventForCommit(syntheticReflog(syntheticReflogLine("0", "9", 1700000000, "commit (initial): orphan")), commitOID)
	if len(single) != 0 || !orphan {
		t.Errorf("single trailing orphan commit event not fully dropped/recognized: %q orphan=%v", single, orphan)
	}
}

func TestUnsupportedReflogTransitionsAreUnknownAndRebaseFinishReturnsToBranch(t *testing.T) {
	raw := syntheticReflog(
		syntheticReflogLine("0", "1", 1700000000, "commit (initial): init"),
		syntheticReflogLine("1", "1", 1700000100, "rebase (start): checkout main"),
		syntheticReflogLine("1", "2", 1700000200, "rebase (pick): work"),
		syntheticReflogLine("2", "2", 1700000300, "rebase (finish): returning to refs/heads/topic"),
		syntheticReflogLine("2", "3", 1700000400, "commit: after rebase"),
	)
	events, ok := parseHeadReflog(raw)
	if !ok {
		t.Fatal("rebase synthetic reflog did not parse")
	}
	out := attributeEntriesFromReflog([]logschema.Entry{
		entryAt("during-rebase-start", "2023-11-14T22:15:50Z"),
		entryAt("during-rebase-pick", "2023-11-14T22:16:50Z"),
		entryAt("after-rebase-finish", "2023-11-14T22:19:00Z"),
		entryAt("after-later-commit", "2023-11-14T22:21:00Z"),
	}, events, true, "topic", branchSet("topic"))
	if out[0].Branch != "" || out[0].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("rebase start interval = %q/%q, want unknown", out[0].Branch, out[0].BranchBasis)
	}
	if out[1].Branch != "" || out[1].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("rebase pick interval = %q/%q, want unknown", out[1].Branch, out[1].BranchBasis)
	}
	if out[2].Branch != "topic" || out[2].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("after rebase finish = %q/%q, want topic/reflog", out[2].Branch, out[2].BranchBasis)
	}
	if out[3].Branch != "topic" || out[3].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("after later commit = %q/%q, want topic/reflog", out[3].Branch, out[3].BranchBasis)
	}

	// Unrecognized actions are barriers and yield unknown.
	rawUnknown := syntheticReflog(
		syntheticReflogLine("0", "1", 1700000000, "commit (initial): init"),
		syntheticReflogLine("1", "2", 1700000100, "filter-branch: rewrite"),
	)
	eventsUnknown, ok := parseHeadReflog(rawUnknown)
	if !ok {
		t.Fatal("unknown-action synthetic reflog did not parse")
	}
	unknownOut := attributeEntriesFromReflog([]logschema.Entry{
		entryAt("after-unknown-action", "2023-11-14T22:15:50Z"),
	}, eventsUnknown, true, "main", branchSet("main"))
	if unknownOut[0].Branch != "" || unknownOut[0].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("after unknown action = %q/%q, want unknown", unknownOut[0].Branch, unknownOut[0].BranchBasis)
	}
}

func TestMissingMalformedAndExpiredReflogResolveUnknown(t *testing.T) {
	entries := []logschema.Entry{entryAt("e1", "2023-11-14T22:15:50Z"), entryAt("e2", "2023-11-14T22:16:50Z")}
	for _, out := range [][]logschema.Entry{
		attributeEntriesFromReflog(entries, nil, false, "main", nil),
		attributeEntriesFromReflog(entries, nil, true, "main", nil),
	} {
		for _, e := range out {
			if e.Branch != "" || e.BranchBasis != logschema.BranchBasisUnknown {
				t.Errorf("unavailable reflog entry = %q/%q, want unknown", e.Branch, e.BranchBasis)
			}
			if e.SchemaVersion != logschema.SchemaVersion {
				t.Errorf("unavailable reflog entry not stamped current version: %q", e.SchemaVersion)
			}
		}
	}

	// Entry timestamp before the oldest retained record (trimmed/expired
	// reflog) is unknown even if a later record would name a branch.
	trimmed := syntheticReflog(
		syntheticReflogLine("1", "2", 1700000200, "commit: newer retained record"),
	)
	events, ok := parseHeadReflog(trimmed)
	if !ok {
		t.Fatal("trimmed synthetic reflog did not parse")
	}
	trimOut := attributeEntriesFromReflog([]logschema.Entry{
		entryAt("older-than-oldest-retained", "2023-11-14T22:15:50Z"),
	}, events, true, "main", nil)
	if trimOut[0].Branch != "" || trimOut[0].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("entry before oldest retained record = %q/%q, want unknown", trimOut[0].Branch, trimOut[0].BranchBasis)
	}

	badReflogs := map[string][]byte{
		"not-a-reflog":     []byte("this is not a reflog line\n"),
		"bad-oid":          syntheticReflog("zzzz 1111 Test <t@e.invalid> 1700000000 +0000\tcommit: x"),
		"bad-timestamp":    []byte(strings.Replace(syntheticReflogLine("0", "1", 1700000000, "commit: x"), "1700000000", "not-a-time", 1)),
		"bad-timezone":     []byte(strings.Replace(syntheticReflogLine("0", "1", 1700000000, "commit: x"), "+0000", "UTC", 1)),
		"non-monotonic":    syntheticReflog(syntheticReflogLine("0", "1", 1700000200, "commit: a"), syntheticReflogLine("1", "2", 1700000100, "commit: b")),
		"truncated-fields": []byte("0000000000000000000000000000000000000000\n"),
	}
	for name, raw := range badReflogs {
		if _, ok := parseHeadReflog(raw); ok {
			t.Errorf("malformed reflog %q accepted", name)
		}
	}
}

func TestBranchRenameActionTransitionsWithoutStateNowFallback(t *testing.T) {
	raw := syntheticReflog(
		syntheticReflogLine("0", "1", 1700000000, "commit (initial): base"),
		syntheticReflogLine("1", "0", 1700000100, "Branch: renamed refs/heads/main to refs/heads/topic"),
		syntheticReflogLine("0", "1", 1700000200, "Branch: renamed refs/heads/main to refs/heads/topic"),
	)
	events, ok := parseHeadReflog(raw)
	if !ok || len(events) != 3 {
		t.Fatalf("rename synthetic reflog parse = %+v ok=%v", events, ok)
	}
	if events[1].kind != reflogRename || events[1].fromBranch != "main" || events[1].afterBranch != "topic" {
		t.Fatalf("rename event 1 = %+v", events[1])
	}
	if events[2].kind != reflogRename || events[2].afterBranch != "topic" {
		t.Fatalf("rename event 2 = %+v", events[2])
	}
	// main no longer exists as a local ref after the rename; the action itself
	// confirms the old branch, so pre-rename entries must stay on main and must
	// never fall back to the current branch topic.
	out := attributeEntriesFromReflog([]logschema.Entry{
		entryAtEpoch("before-rename", 1700000050),
		entryAtEpoch("between-rename-lines", 1700000150),
		entryAtEpoch("after-rename", 1700000250),
	}, events, true, "topic", branchSet("topic"))
	if out[0].Branch != "main" || out[0].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("pre-rename entry = %q/%q, want main/reflog", out[0].Branch, out[0].BranchBasis)
	}
	if out[1].Branch != "" || out[1].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("interval between two rename lines = %q/%q, want unknown", out[1].Branch, out[1].BranchBasis)
	}
	if out[2].Branch != "topic" || out[2].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("post-rename entry = %q/%q, want topic/reflog", out[2].Branch, out[2].BranchBasis)
	}
}

func TestOrphanStartCommitForcesPreOrphanIntervalUnknown(t *testing.T) {
	raw := syntheticReflog(
		syntheticReflogLine("0", "1", 1700000000, "commit (initial): base"),
		syntheticReflogLine("0", "2", 1700000200, "commit (initial): orphan"),
		syntheticReflogLine("2", "3", 1700000300, "commit: later"),
	)
	events, ok := parseHeadReflog(raw)
	if !ok || len(events) != 3 {
		t.Fatalf("orphan synthetic reflog parse = %+v ok=%v", events, ok)
	}
	if events[1].kind != reflogOrphanStart {
		t.Fatalf("orphan initial commit kind = %v, want orphanStart", events[1].kind)
	}
	out := attributeEntriesFromReflog([]logschema.Entry{
		entryAtEpoch("pre-orphan", 1700000100),
		entryAtEpoch("after-orphan", 1700000250),
		entryAtEpoch("after-later-commit", 1700000350),
	}, events, true, "docs", branchSet("main", "docs"))
	if out[0].Branch != "" || out[0].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("pre-orphan entry = %q/%q, want unknown (wrap: never current branch docs)", out[0].Branch, out[0].BranchBasis)
	}
	if out[0].Branch == "docs" {
		t.Errorf("pre-orphan entry wrongly attributed to orphan current branch docs")
	}
	if out[1].Branch != "docs" || out[1].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("after-orphan entry = %q/%q, want docs/reflog", out[1].Branch, out[1].BranchBasis)
	}
	if out[2].Branch != "docs" || out[2].BranchBasis != logschema.BranchBasisReflog {
		t.Errorf("after-later-commit entry = %q/%q, want docs/reflog", out[2].Branch, out[2].BranchBasis)
	}

	// Direct-from-main unborn/current-HEAD-unknown during commit-msg: without an
	// orphan event yet, the previous segment must be unknown, not the prior
	// branch guessed from an unlogged orphan switch.
	preCommit := attributeEntriesFromReflog([]logschema.Entry{
		entryAtEpoch("pre-orphan-commit-msg", 1700000100),
	}, events[:1], true, "", branchSet("main"))
	if preCommit[0].Branch != "" || preCommit[0].BranchBasis != logschema.BranchBasisUnknown {
		t.Errorf("pre-orphan commit-msg view = %q/%q, want unknown", preCommit[0].Branch, preCommit[0].BranchBasis)
	}
}

func TestRebaseAbortAndQuitReturnRecognizedLikeFinish(t *testing.T) {
	for _, verb := range []string{"finish", "abort", "quit"} {
		t.Run(verb, func(t *testing.T) {
			raw := syntheticReflog(
				syntheticReflogLine("0", "1", 1700000000, "commit (initial): base"),
				syntheticReflogLine("1", "1", 1700000100, "rebase (start): checkout main"),
				syntheticReflogLine("1", "2", 1700000200, "rebase (pick): work"),
				syntheticReflogLine("2", "2", 1700000300, "rebase ("+verb+"): returning to refs/heads/topic"),
				syntheticReflogLine("2", "3", 1700000400, "commit: after"),
			)
			events, ok := parseHeadReflog(raw)
			if !ok || len(events) != 5 {
				t.Fatalf("rebase %s synthetic reflog parse = %+v ok=%v", verb, events, ok)
			}
			if events[3].kind != reflogSetBranch || events[3].afterBranch != "topic" {
				t.Fatalf("rebase %s return event = %+v, want setBranch topic", verb, events[3])
			}
			out := attributeEntriesFromReflog([]logschema.Entry{
				entryAtEpoch("during-start", 1700000150),
				entryAtEpoch("during-pick", 1700000250),
				entryAtEpoch("after-return", 1700000350),
				entryAtEpoch("after-commit", 1700000450),
			}, events, true, "topic", branchSet("topic"))
			for i := 0; i < 2; i++ {
				if out[i].Branch != "" || out[i].BranchBasis != logschema.BranchBasisUnknown {
					t.Errorf("during-rebase entry %d = %q/%q, want unknown", i, out[i].Branch, out[i].BranchBasis)
				}
			}
			for i := 2; i < 4; i++ {
				if out[i].Branch != "topic" || out[i].BranchBasis != logschema.BranchBasisReflog {
					t.Errorf("post-rebase-%s entry %d = %q/%q, want topic/reflog", verb, i, out[i].Branch, out[i].BranchBasis)
				}
			}
		})
	}
}

func TestResolveBranchDescriptorHandlesValidGitNamesAndDetachedOIDs(t *testing.T) {
	local := branchSet("cafe", "deadbeef", "@", "refs/heads/foo", "foo")
	cases := []struct {
		raw  string
		want string
	}{
		{"cafe", "cafe"},
		{"deadbeef", "deadbeef"},
		{"@", "@"},
		{"refs/heads/foo", "refs/heads/foo"}, // literal branch short name exists
		{"refs/heads/cafe", "cafe"},          // refs/heads/<name> parses to branch
		{"refs/heads/missing", "missing"},
		{"refs/tags/v1", ""},
		{"refs/remotes/origin/main", ""},
		{"HEAD", ""},
		{syntheticOID("1"), ""},
		{syntheticOID("a"), ""},
	}
	for _, tt := range cases {
		if got := resolveBranchDescriptor(tt.raw, local); got != tt.want {
			t.Errorf("resolveBranchDescriptor(%q) = %q, want %q", tt.raw, got, tt.want)
		}
	}
}

func TestBranchAttributionWarningIsWarnOnlyValueFreeAndConditioned(t *testing.T) {
	makeEntry := func(id, branch string, basis string, prompt string) logschema.Entry {
		e := entryAt(id, "2023-11-14T22:15:50Z")
		e.Branch = branch
		e.BranchBasis = basis
		e.Prompt = prompt
		return e
	}
	const promptSentinel = "SYNTHETIC-WARNING-PROMPT-VALUE"
	const branchSentinel = "SENTINEL-branch-name"

	spanEntries := []logschema.Entry{
		makeEntry("a", "main", logschema.BranchBasisReflog, promptSentinel),
		makeEntry("b", branchSentinel, logschema.BranchBasisReflog, promptSentinel),
		makeEntry("c", "", logschema.BranchBasisUnknown, promptSentinel),
	}
	msg := branchAttributionWarning(spanEntries, branchSentinel)
	if msg == "" {
		t.Fatal("spanning-switch warning missing")
	}
	for _, want := range []string{"span a branch switch", "include entries attributed to a different branch", "attributed individually", "unknown", "1 of 3 entries unknown", "no prompts are dropped"} {
		if !strings.Contains(msg, want) {
			t.Errorf("warning missing %q: %s", want, msg)
		}
	}
	if strings.Contains(msg, promptSentinel) || strings.Contains(msg, branchSentinel) || strings.Contains(msg, "main") {
		t.Errorf("warning echoes prompt or branch values: %s", msg)
	}

	offBranch := branchAttributionWarning([]logschema.Entry{
		makeEntry("a", "main", logschema.BranchBasisReflog, promptSentinel),
	}, "feature/login")
	if !strings.Contains(offBranch, "different branch") || strings.Contains(offBranch, "span a branch switch") {
		t.Errorf("off-branch warning wrong: %q", offBranch)
	}

	sameBranch := branchAttributionWarning([]logschema.Entry{
		makeEntry("a", "main", logschema.BranchBasisReflog, promptSentinel),
		makeEntry("b", "main", logschema.BranchBasisReflog, promptSentinel),
	}, "main")
	if sameBranch != "" {
		t.Errorf("same-branch entries warned: %q", sameBranch)
	}
	unknownOnly := branchAttributionWarning([]logschema.Entry{
		makeEntry("a", "", logschema.BranchBasisUnknown, promptSentinel),
	}, "main")
	if unknownOnly != "" {
		t.Errorf("unknown-only entries warned: %q", unknownOnly)
	}
	samePlusUnknown := branchAttributionWarning([]logschema.Entry{
		makeEntry("a", "main", logschema.BranchBasisReflog, promptSentinel),
		makeEntry("b", "", logschema.BranchBasisUnknown, promptSentinel),
	}, "main")
	if samePlusUnknown != "" {
		t.Errorf("same-branch plus unknown warned: %q", samePlusUnknown)
	}
	detachedSpan := branchAttributionWarning([]logschema.Entry{
		makeEntry("a", "main", logschema.BranchBasisReflog, promptSentinel),
		makeEntry("b", "feature", logschema.BranchBasisReflog, promptSentinel),
	}, "")
	if !strings.Contains(detachedSpan, "span a branch switch") {
		t.Errorf("detached commit spanning known branches did not warn: %q", detachedSpan)
	}
}
