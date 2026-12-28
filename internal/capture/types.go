// Package capture implements the internal capture interface and the two
// borrow-backed harness providers (OpenCode and VS Code/Copilot). It reads
// persisted local session data at hook time, normalizes it into an in-memory
// session contract, applies our own capture-time redaction, maps entries to the
// promptreceipts-log/0.2 schema, and appends newly captured entries to the
// per-worktree pending spool. Raw prompts exist only in memory; nothing in this
// package writes raw prompt, reasoning or tool output to disk, logs or tests.
package capture

import (
	"time"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
	"github.com/Spoonsk/promptreceipts/internal/logschema"
	"github.com/Spoonsk/promptreceipts/internal/redaction"
)

// Conversation source identifiers written into logschema.Conversation.Source.
const (
	SourceOpenCode = "opencode"
	SourceCopilot  = "copilot"
)

// CopilotUserDataDirConfigKey is the local per-clone git config key
// (multivalue) naming VS Code user-data directories (the parent of the User
// directory) to search for workspaceStorage. It is intended for Remote-SSH and
// dev-container mounts where default OS discovery cannot see the host IDE
// storage. Values may optionally be prefixed with "copilotide:" (matching the
// SpecStory --user-data-dir convention). It is local config, like
// promptreceipts.excludeConversation, and never committed.
const CopilotUserDataDirConfigKey = "promptreceipts.copilotideUserDataDir"

// PromptOrigin values exposed by the source or inferred from the harness's
// conversation model. Capture emits human prompts by default; orchestrator
// (child/subagent) prompts are classified and excluded from emission.
const (
	PromptOriginHuman        = "human"
	PromptOriginOrchestrator = "orchestrator"
)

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
	// (redact-then-truncate; <= 0 keeps the whole redacted text).
	ReasoningTailLength int
	// Now is the capture clock (tests inject a fixed UTC time).
	Now time.Time

	// OpenCodeDBPath overrides OpenCode's database path for tests and doctor
	// inspection. Empty resolves OPENCODE_DB / XDG_DATA_HOME / home default.
	OpenCodeDBPath string
	// CopilotUserDataDirs are additional VS Code user-data directory overrides
	// (parent of User). Sync also reads CopilotUserDataDirConfigKey from local
	// git config. Empty falls back to OS default discovery.
	CopilotUserDataDirs []string
	// DryRun performs the read, redaction and mapping work but writes neither the
	// pending spool nor the watermark (manual CLI preview/tests).
	DryRun bool

	// openCodePausePrepared is an internal test hook.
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
	FilesChanged         []string // paths written/edited in response to the prompt
	PathHints            []string // all path evidence (reads/searches/writes/shell)
	Usage                *logschema.Usage
	PromptOrigin         string // human | orchestrator
	TimestampBasis       string // prompt | exchange | checkpoint (empty = prompt)
}

// CapturedSession is a provider's incremental result for one conversation.
type CapturedSession struct {
	Source          string
	ConversationID  string
	ParentID        string
	WorkspaceRoots  []string
	Direct          bool // session workspace is the repo root (or inside it)
	Prompts         []PromptRecord
	ExcludedPrompts int // classified/excluded records (count only)
	ExcludedReasons []string
	Cursor          ConversationState
}

// ProviderResult is what one provider returns for a sync run.
type ProviderResult struct {
	Sessions []CapturedSession
	// Warnings are value-free provider diagnostics (paths/counts only, never
	// prompt, reasoning, tool output or secret values).
	Warnings []string
	// Info carries value-free location/count facts for doctor/CLI.
	Info ProviderInfo
}

// ProviderInfo carries value-free discovery facts for diagnostics.
type ProviderInfo struct {
	Source                    string
	DBPath                    string
	DBFound                   bool
	DBIdentity                *FileIdentity `json:"-"`
	CachedSkip                bool
	SessionsVisible           int
	SessionsScanned           int
	StorageRoots              []string
	WorkspacesMatched         int
	SessionFilesVisible       int
	SessionFilesParsed        int
	MissingOverridePaths      []string
	StorageUnavailableReasons []string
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

// ProvidersOptions is shared by the provider implementations and tests.
type ProvidersOptions struct {
	RepoRoot            string
	OpenCodeDBPath      string
	CopilotUserDataDirs []string
	Watermark           *Watermark
	Now                 time.Time
	// onOpenCodeQuery is a test-only counter hook (table name).
	onOpenCodeQuery func(table string)
	// onCopilotRead is a test-only hook invoked when a session file is parsed.
	onCopilotRead func(path string)
}
