// Package capture implements the internal capture interface and the built-in
// harness providers (OpenCode, VS Code/Copilot and Claude Code). It reads
// persisted local session data at hook time, normalizes it into an in-memory
// session contract, applies our own capture-time redaction, maps entries to the
// promptpacket-log/0.2 schema, and appends newly captured entries to the
// per-worktree pending spool. Raw prompts exist only in memory; nothing in this
// package writes raw prompt, reasoning or tool output to disk, logs or tests.
package capture

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/orchestrator"
	"github.com/Spoonsk/promptpacket/internal/redaction"
)

// Conversation source identifiers written into logschema.Conversation.Source
// by the built-in providers. New providers own their own source id; shared
// sync/watermark/doctor code never switches on these values.
const (
	SourceOpenCode   = "opencode"
	SourceCopilot    = "copilot"
	SourceClaudeCode = "claudecode"
)

// CopilotUserDataDirConfigKey is the local per-clone git config key
// (multivalue) naming VS Code user-data directories (the parent of the User
// directory) to search for workspaceStorage. It is intended for Remote-SSH and
// dev-container mounts where default OS discovery cannot see the host IDE
// storage. Values may optionally be prefixed with "copilotide:" (matching the
// SpecStory --user-data-dir convention). It is local config, like
// promptpacket.excludeConversation, and never committed.
const CopilotUserDataDirConfigKey = "promptpacket.copilotideUserDataDir"

// PromptOrigin values exposed by the source or inferred from the harness's
// conversation model. Top-level prompts are human by default; direct-child
// session prompts are structurally classified orchestrator and are captured
// only when the opt-in orchestrator matcher selects the direct child (ADR 0016).
const (
	PromptOriginHuman        = "human"
	PromptOriginOrchestrator = "orchestrator"
)

// Provider is the internal capture seam (ADR 0002's one-replacement seam). One
// implementation owns one harness: session discovery/reading, normalization,
// value-free diagnostics, and the serialization of its own cursor and
// provider-level identity state. Shared sync, watermark, doctor and CLI code
// treat that state as opaque JSON, so adding or replacing a provider only
// requires implementing this interface and registering it in
// defaultCaptureProviders (or supplying Options.Providers/DoctorInspectOptions.
// Providers in tests).
//
// Contract:
//   - Capture and Inspect are read-only with respect to harness storage, make
//     no network calls, write no raw prompt/reasoning/tool output and reject
//     non-local UNC/device paths on Windows.
//   - Capture honours ctx at checkpoints and bounds file reads; returned
//     PromptRecord text/reasoning/paths are raw only in memory (shared Sync
//     redacts before any pending write).
//   - Returned Warnings/Info/ProviderInspection Details/Fixes are value-free
//     (paths/counts only, never prompt/secret values).
//   - Sessions carry opaque Cursor JSON; ProviderResult.State carries opaque
//     provider-level identity (for example a read-only database file
//     identity). Shared Sync persists them only after a durable pending write.
type Provider interface {
	Name() string
	Capture(ctx context.Context, opts ProviderOptions) (ProviderResult, error)
	Inspect(ctx context.Context, opts ProviderOptions) (ProviderInspection, error)
}

// ProviderOptions is the shared input to one Provider Capture or Inspect call.
// Provider-specific discovery settings, parsing and cursor formats stay inside
// the provider implementation.
type ProviderOptions struct {
	// RepoRoot is the canonical repository root; RawRepoRoot is the root as
	// reported by git before canonicalization (needed for Windows short/long
	// path prefiltering).
	RepoRoot    string
	RawRepoRoot string
	Repo        gitutil.Repo
	Now         time.Time

	// StaleWindowDays is used by Inspect only.
	StaleWindowDays int

	// ExplicitLocations are caller-supplied discovery paths for this provider
	// (Options.ProviderLocations[Name()]); empty uses the provider's normal
	// environment/local-config/OS-default discovery. Provider interprets them.
	ExplicitLocations []string

	// ProviderState is this provider's opaque persisted identity JSON from the
	// watermark, if any.
	ProviderState json.RawMessage
	// Conversations maps conversation id to the persisted shared state for
	// conversations owned by this provider (the provider decodes Cursor).
	Conversations map[string]ConversationState

	// OrchestratorMatcher is the effective opt-in matcher for direct-child
	// orchestrator prompts (ADR 0016). The zero value is inactive: providers
	// must not read child sessions by default. When active, providers may read
	// direct child sessions structurally (a child session has ParentID set) and
	// use Matcher.MayMatchSession to avoid reading obviously unmatched child
	// history; shared Sync applies the exact per-prompt match.
	OrchestratorMatcher orchestrator.Matcher
}

// ProviderInspection is a provider's value-free, read-only doctor snapshot.
// Shared doctor combines these fields generically without switching on
// provider source ids.
type ProviderInspection struct {
	Source       string   `json:"source"`
	Name         string   `json:"name,omitempty"` // user-facing provider label
	Present      bool     `json:"present"`        // session storage location found
	Locations    []string `json:"locations,omitempty"`
	VisibleCount int      `json:"visibleCount,omitempty"`
	RecentCount  int      `json:"recentCount,omitempty"`
	// Details are ready-to-render value-free lines for this provider (paths,
	// counts and fixed diagnostic wording only).
	Details []string `json:"details,omitempty"`
	// Warnings are value-free issues; Fixes are matching value-free repair
	// suggestions (shared doctor lists them without provider-specific logic).
	Warnings     []string `json:"warnings,omitempty"`
	Fixes        []string `json:"fixes,omitempty"`
	AheadReasons []string `json:"aheadReasons,omitempty"`
}

// Options controls one capture sync run.
type Options struct {
	Repo         gitutil.Repo
	CommonGitDir string
	// PendingPath is the per-worktree pending spool path (transport.PendingPath).
	// Capture never assumes it: the transport passes the canonical path so the
	// spool layout stays owned by the transport package.
	PendingPath string
	// RuleSets are the additive repo/org/local custom rule layers already loaded
	// by the caller (built-ins always run). Capture never loads org caches or
	// touches the network itself.
	RuleSets []*redaction.RuleSet
	// ReasoningTailLength is the effective reasoningTailLength setting
	// (redact-then-truncate at a word boundary; <= 0 keeps the whole redacted
	// text; built-in capture default 2000).
	ReasoningTailLength int
	// OmitReasoningTail, when true, omits the optional reasoning tail entirely
	// (no reasoning redaction/truncation). Zero value keeps existing capture
	// behavior; hooks/CLI set it from the reasoningTailCapture setting.
	OmitReasoningTail bool
	// OrchestratorMatcher is the effective opt-in matcher for direct-child
	// orchestrator prompts (ADR 0016): setting enabled plus committed repo rules
	// plus local per-clone exact-session rules. The zero value keeps the
	// human-first default (orchestrator prompts excluded).
	OrchestratorMatcher orchestrator.Matcher
	// Now is the capture clock (tests inject a fixed UTC time).
	Now time.Time

	// ProviderLocations maps provider source ids to explicit local discovery
	// locations (tests/controlled setups). Empty uses each provider's normal
	// OPENCODE_DB/local-config/OS-default discovery.
	ProviderLocations map[string][]string
	// Providers overrides the default provider registry (tests/seam). Nil uses
	// the built-in providers.
	Providers []Provider

	// DryRun performs the read, redaction and mapping work but writes neither the
	// pending spool nor the watermark (manual CLI preview/tests).
	DryRun bool

	// onBeforePendingWrite is an internal test hook.
	onBeforePendingWrite func() error
}

// PromptRecord is one normalized prompt in memory. Prompt and Reasoning hold
// raw text and must never be marshaled, logged or written before redaction.
type PromptRecord struct {
	Source               string
	ConversationID       string
	ParentConversationID string
	EntryID              string
	Sequence             int
	Timestamp            time.Time
	Prompt               string
	Model                string
	MessageModels        []string
	Reasoning            string
	ReasoningEffort      string
	Agent                string   // responding agent name in memory for matcher (never stored)
	FilesChanged         []string // paths written/edited in response to the prompt
	PathHints            []string // all path evidence (reads/searches/writes/shell)
	Usage                *logschema.Usage
	PromptOrigin         string // human | orchestrator
	// OrchestratorOptIn is set only by shared Sync after an active
	// OrchestratorMatcher matched this direct-child orchestrator prompt.
	// Providers and other record builders never set it; mapPromptEntry drops
	// orchestrator records unless it is true (defense in depth).
	OrchestratorOptIn bool
	TimestampBasis    string // prompt | exchange | checkpoint (empty = prompt)
}

// CapturedSession is a provider's incremental result for one conversation.
type CapturedSession struct {
	Source          string
	ConversationID  string
	ParentID        string
	Title           string // session title metadata for matcher (never stored)
	WorkspaceRoots  []string
	Direct          bool // session workspace is the repo root (or inside it)
	Prompts         []PromptRecord
	ExcludedPrompts int // classified/excluded records (count only)
	ExcludedReasons []string
	// Cursor is the provider's opaque per-conversation cursor JSON. Shared Sync
	// stores it without interpreting it.
	Cursor json.RawMessage
}

// ProviderResult is what one provider returns for a sync run.
type ProviderResult struct {
	Sessions []CapturedSession
	// Warnings are value-free provider diagnostics (paths/counts only, never
	// prompt, reasoning, tool output or secret values).
	Warnings []string
	// Info carries value-free normalized facts for capture --json.
	Info ProviderInfo
	// State is the provider's opaque identity state to persist after a durable
	// pending write (nil leaves any existing state untouched).
	State json.RawMessage
}

// ProviderInfo is the normalized, value-free provider discovery summary included
// in `capture --json`. Provider-specific details stay in Notes.
type ProviderInfo struct {
	Source       string   `json:"source"`
	Present      bool     `json:"present,omitempty"`
	Locations    []string `json:"locations,omitempty"`
	VisibleCount int      `json:"visibleCount,omitempty"`
	ScannedCount int      `json:"scannedCount,omitempty"`
	CachedSkip   bool     `json:"cachedSkip,omitempty"`
	Notes        []string `json:"notes,omitempty"`
}

// Result is the value-free outcome of one capture sync.
type Result struct {
	CapturedEntries   int // new redacted entries mapped in this run
	PendingEntries    int // total entries in pending spool after this run
	PendingExisting   int // entries already present before this run
	PendingWritten    bool
	WatermarkUpdated  bool
	ExcludedCount     int // classified/filtered/target-elsewhere records (count only)
	Warnings          []string
	Providers         []ProviderInfo
	WatermarkPath     string
	WatermarkLoaded   bool
	WatermarkInvalid  bool
	PendingParseError bool
}
