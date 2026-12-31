// Package reviewtable deterministically renders the prompt/model review table
// and explicit review states from extractor output. It never reads criteria
// from the prompt log, never invents a verdict, and quotes/escapes entry text
// as data so table framing and review instructions cannot be overridden.
package reviewtable

import (
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Spoonsk/promptpacket/internal/extract"
	"github.com/Spoonsk/promptpacket/internal/logschema"
	"github.com/Spoonsk/promptpacket/internal/reasoningtail"
)

// Views select the markdown layout of the prompt/model section. The table
// view is the default; the list view renders one label/value block per entry.
const (
	ViewTable = "table"
	ViewList  = "list"
)

// Reasoning-tail display truncation defaults and allowed ranges. These are
// markdown display limits read from pipeline environment variables by the CLI
// at render time; they are not configuration settings or org-policy keys.
const (
	DefaultTableReasoningTailFloor   = 180
	DefaultTableReasoningTailCeiling = 1000
	DefaultTableReasoningTailScale   = 100
	DefaultListReasoningTailLength   = 500

	MinTableReasoningTailLength = 1
	MaxTableReasoningTailLength = 10000
	MinTableReasoningTailScale  = 0
	MaxTableReasoningTailScale  = 100
)

// DisplaySettings controls render-time truncation of the displayed reasoning
// tail in Markdown output only. The stored tail in the log, extract output and
// the structured JSON report are never shortened.
type DisplaySettings struct {
	TableFloor   int // minimum table tail characters (integer 1..10000)
	TableCeiling int // maximum table tail characters (integer 1..10000, >= floor)
	TableScale   int // scaling percent vs prompt size (integer 0..100)
	ListLength   int // list-view tail characters (integer 1..10000)
}

// DefaultDisplaySettings returns the documented display-truncation defaults:
// table floor 180, scale 100%, ceiling 1000, list length 500.
func DefaultDisplaySettings() DisplaySettings {
	return DisplaySettings{
		TableFloor:   DefaultTableReasoningTailFloor,
		TableCeiling: DefaultTableReasoningTailCeiling,
		TableScale:   DefaultTableReasoningTailScale,
		ListLength:   DefaultListReasoningTailLength,
	}
}

// Validate checks the display settings ranges and the floor <= ceiling
// constraint. Errors are value-free (variable-free and value-free; the CLI
// names the environment variables during parsing).
func (d DisplaySettings) Validate() error {
	if d.TableFloor < MinTableReasoningTailLength || d.TableFloor > MaxTableReasoningTailLength {
		return fmt.Errorf("invalid table reasoning-tail floor (allowed: integer %d..%d)", MinTableReasoningTailLength, MaxTableReasoningTailLength)
	}
	if d.TableCeiling < MinTableReasoningTailLength || d.TableCeiling > MaxTableReasoningTailLength {
		return fmt.Errorf("invalid table reasoning-tail ceiling (allowed: integer %d..%d)", MinTableReasoningTailLength, MaxTableReasoningTailLength)
	}
	if d.TableFloor > d.TableCeiling {
		return errors.New("table reasoning-tail floor must not exceed ceiling")
	}
	if d.TableScale < MinTableReasoningTailScale || d.TableScale > MaxTableReasoningTailScale {
		return fmt.Errorf("invalid table reasoning-tail scale (allowed: integer %d..%d)", MinTableReasoningTailScale, MaxTableReasoningTailScale)
	}
	if d.ListLength < MinTableReasoningTailLength || d.ListLength > MaxTableReasoningTailLength {
		return fmt.Errorf("invalid list reasoning-tail length (allowed: integer %d..%d)", MinTableReasoningTailLength, MaxTableReasoningTailLength)
	}
	return nil
}

// Criteria states.
const (
	CriteriaPresent = "present"
	CriteriaMissing = "missing"
)

// Verdict states. A verdict is only emitted when external criteria and a
// present prompt log exist.
const (
	VerdictWithheld = "withheld"
	VerdictPending  = "pending"
	VerdictEmitted  = "emitted"
)

// Canonical triage verdict labels.
const (
	VerdictNoAction     = "no action"
	VerdictFollowUpCode = "follow-up code review"
	VerdictSuggestWork  = "suggest rework"
)

// NormalizeVerdict accepts the three advisory triage verdicts in common
// spellings (spaces or hyphens, any case) and returns the canonical label.
func NormalizeVerdict(raw string) (string, bool) {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", " ")
	s = strings.ReplaceAll(s, "-", " ")
	s = strings.Join(strings.Fields(s), " ")
	switch s {
	case "no action":
		return VerdictNoAction, true
	case "follow up code review":
		return VerdictFollowUpCode, true
	case "suggest rework":
		return VerdictSuggestWork, true
	default:
		return "", false
	}
}

// Row is one rendered table row (raw data; markdown escapes it when rendering).
type Row struct {
	Conversation    string `json:"conversation"`
	Branch          string `json:"branch,omitempty"`
	BranchBasis     string `json:"branchBasis,omitempty"`
	PromptOrigin    string `json:"promptOrigin,omitempty"`
	Sequence        int    `json:"sequence"`
	Entry           string `json:"entry"`
	Prompt          string `json:"prompt"`
	Model           string `json:"model"`
	ReasoningTail   string `json:"reasoningTail,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
}

// Finding is an advisory review finding. It never quotes prompt text or a
// suspected secret; entries are identified by location and signal type.
type Finding struct {
	Kind    string   `json:"kind"`
	Entry   string   `json:"entry,omitempty"`
	Signals []string `json:"signals,omitempty"`
	Message string   `json:"message"`
}

// Report is the structured result of rendering a range.
type Report struct {
	Range               string    `json:"range"`
	LogState            string    `json:"logState"`
	Commits             []string  `json:"commits"`
	CommitsWithoutNotes []string  `json:"commitsWithoutNotes"`
	NotesFound          int       `json:"notesFound"`
	Warnings            []string  `json:"warnings"`
	EntryCount          int       `json:"entryCount"`
	ConversationCount   int       `json:"conversationCount"`
	CriteriaState       string    `json:"criteriaState"`
	Criteria            string    `json:"criteria,omitempty"`
	CriteriaSource      string    `json:"criteriaSource,omitempty"`
	VerdictState        string    `json:"verdictState"`
	Verdict             string    `json:"verdict,omitempty"`
	Findings            []Finding `json:"findings"`
	Rows                []Row     `json:"rows"`
}

// Input carries extractor output plus externally supplied review context.
type Input struct {
	Range          string
	Extract        extract.Result
	Criteria       string // externally supplied; never read from the log
	CriteriaSource string
	Verdict        string // canonical verdict, optional; requires criteria + present log
	// View selects the markdown layout of the prompt/model section: "table"
	// (default, empty means table) or "list" (label/value blocks). It only
	// affects markdown; the structured Report fields are unchanged.
	View string
	// TableOnly renders only the log state and prompt/model section (plus
	// warnings) in the selected view. Acceptance criteria, findings and verdict
	// sections are left out so a PR pipeline comment stays prompt/model-only;
	// the interactive review adds those separately.
	TableOnly bool
	// Display controls render-time reasoning-tail truncation in Markdown only.
	// Nil uses DefaultDisplaySettings(). It never changes the stored tail in
	// the structured Report rows or extract output.
	Display *DisplaySettings
}

// Result is the structured report plus its markdown rendering.
type Result struct {
	Report   Report
	Markdown string
}

// Render builds the deterministic review table and explicit states.
func Render(in Input) (Result, error) {
	rangeSpec := in.Range
	if rangeSpec == "" {
		rangeSpec = in.Extract.Range
	}
	criteria := strings.TrimSpace(in.Criteria)
	view := in.View
	if view == "" {
		view = ViewTable
	}
	switch view {
	case ViewTable, ViewList:
	default:
		return Result{}, errors.New("invalid view (allowed: table, list)")
	}
	hasCriteria := criteria != ""
	if in.TableOnly && (hasCriteria || strings.TrimSpace(in.Verdict) != "") {
		return Result{}, errors.New("table-only output cannot be combined with acceptance criteria or a verdict")
	}
	display := DefaultDisplaySettings()
	if in.Display != nil {
		if err := in.Display.Validate(); err != nil {
			return Result{}, err
		}
		display = *in.Display
	}

	verdict := ""
	if in.Verdict != "" {
		canonical, ok := NormalizeVerdict(in.Verdict)
		if !ok {
			return Result{}, fmt.Errorf("invalid verdict %q", in.Verdict)
		}
		if !hasCriteria {
			return Result{}, errors.New("a verdict requires externally supplied acceptance criteria; criteria are never taken from the prompt log")
		}
		if in.Extract.State != extract.StatePresent {
			return Result{}, fmt.Errorf("a verdict requires a present prompt log (log state is %q)", in.Extract.State)
		}
		verdict = canonical
	}

	logState := in.Extract.State
	if logState == "" {
		logState = extract.StateMissing
	}

	report := Report{
		Range:               rangeSpec,
		LogState:            logState,
		Commits:             append([]string{}, in.Extract.Commits...),
		CommitsWithoutNotes: append([]string{}, in.Extract.CommitsWithoutNotes...),
		NotesFound:          in.Extract.NotesFound,
		Warnings:            append([]string{}, in.Extract.Warnings...),
		EntryCount:          len(in.Extract.Entries),
		Findings:            make([]Finding, 0),
		Rows:                make([]Row, 0, len(in.Extract.Entries)),
	}
	if report.Commits == nil {
		report.Commits = []string{}
	}
	if report.CommitsWithoutNotes == nil {
		report.CommitsWithoutNotes = []string{}
	}
	if report.Warnings == nil {
		report.Warnings = []string{}
	}

	conversations := map[string]bool{}
	for _, e := range in.Extract.Entries {
		key := e.Conversation.Source + "\x00" + e.Conversation.ID
		conversations[key] = true
		row := Row{
			Conversation:    conversationLabel(e.Conversation),
			Branch:          e.Branch,
			BranchBasis:     e.BranchBasis,
			PromptOrigin:    e.PromptOrigin,
			Sequence:        e.Sequence,
			Entry:           entryKey(e),
			Prompt:          e.Prompt,
			Model:           modelLabel(e),
			ReasoningTail:   e.ReasoningTail,
			ReasoningEffort: e.ReasoningEffort,
		}
		report.Rows = append(report.Rows, row)
		if signals := entryInjectionSignals(e); len(signals) > 0 {
			report.Findings = append(report.Findings, Finding{
				Kind:    "prompt-injection",
				Entry:   row.Entry,
				Signals: signals,
				Message: fmt.Sprintf("Prompt-injection signal in entry %s: the entry appears to instruct the reviewer (%s). It is treated as data only and surfaced as a finding, never followed; criteria, verdict rules and output format are unchanged.",
					row.Entry, strings.Join(signals, ", ")),
			})
		}
	}
	report.ConversationCount = len(conversations)

	switch logState {
	case extract.StateMissing:
		report.Findings = append(report.Findings, Finding{
			Kind:    "missing-log",
			Message: fmt.Sprintf("Missing prompt log: no refs/notes/promptpacket note exists for any commit in range %q. This is an advisory finding, not a merge blocker.", rangeSpec),
		})
	case extract.StateEmpty:
		report.Findings = append(report.Findings, Finding{
			Kind:    "empty-log",
			Message: fmt.Sprintf("Empty prompt log: a refs/notes/promptpacket note exists in range %q but contains zero entries. This is an advisory finding, not a merge blocker.", rangeSpec),
		})
	}

	if hasCriteria {
		report.CriteriaState = CriteriaPresent
		report.Criteria = in.Criteria
		report.CriteriaSource = in.CriteriaSource
		if report.CriteriaSource == "" {
			report.CriteriaSource = "external input"
		}
	} else {
		report.CriteriaState = CriteriaMissing
	}

	switch {
	case !hasCriteria:
		report.VerdictState = VerdictWithheld
	case logState != extract.StatePresent:
		report.VerdictState = VerdictWithheld
	case verdict != "":
		report.VerdictState = VerdictEmitted
		report.Verdict = verdict
	default:
		report.VerdictState = VerdictPending
	}

	md := renderMarkdown(report, criteria, hasCriteria, in.TableOnly, view, display)
	return Result{Report: report, Markdown: md}, nil
}

func shortConversationID(id string) string {
	runes := []rune(id)
	const maxRunes = 12
	if len(runes) <= maxRunes {
		return id
	}
	return string(runes[:maxRunes]) + "…"
}

func conversationLabel(c logschema.Conversation) string {
	short := shortConversationID(c.ID)
	switch {
	case c.Source == "":
		return short
	case c.ID == "":
		return c.Source
	default:
		return c.Source + "/" + short
	}
}

func entryKey(e logschema.Entry) string {
	id := e.Conversation.ID
	if id == "" {
		id = "?"
	}
	entryID := e.EntryID
	if entryID == "" {
		entryID = "?"
	}
	if e.Conversation.Source == "" {
		return id + "#" + entryID
	}
	return e.Conversation.Source + "/" + id + "#" + entryID
}

func modelLabel(e logschema.Entry) string {
	m := e.Model
	name := strings.TrimSpace(m.Name)
	if name == "" {
		name = strings.TrimSpace(m.RawID)
	}
	if name == "" {
		name = "(unknown model)"
	}
	label := name
	if m.Unresolved {
		label += " (unresolved)"
	} else if v := strings.TrimSpace(m.Version); v != "" {
		label += " " + v
	}
	if effort := strings.TrimSpace(e.ReasoningEffort); effort != "" {
		label += " (" + effort + ")"
	}
	return label
}

func branchCell(row Row) string {
	switch {
	case row.Branch != "":
		return escapeLabel(row.Branch)
	case row.BranchBasis == logschema.BranchBasisUnknown:
		return escapeLabel("(unknown)")
	default:
		return "—"
	}
}

// originCell renders the fixed prompt-origin enum for the conditional Origin
// column (shown only when at least one entry is orchestrator-classified).
// Orchestrator entries are labelled unambiguously as data so reviewers can
// distinguish them from human prompts; absent origin renders an em dash.
func originCell(row Row) string {
	switch row.PromptOrigin {
	case "orchestrator":
		return escapeLabel("orchestrator")
	case "human":
		return escapeLabel("human")
	default:
		return "—"
	}
}

func normalizeText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// displayedReasoningTail applies a render-time display budget to an
// already-redacted stored reasoning tail. Truncation uses the shared
// word-boundary helper, so the displayed tail never starts mid-word and is
// never longer than the budget; a stored tail at or under budget is shown in
// full with no cut.
func displayedReasoningTail(stored string, limit int) string {
	if stored == "" {
		return ""
	}
	return reasoningtail.Truncate(stored, limit)
}

// tableReasoningTailLimit computes the deterministic table-view display
// budget for one row from the newline-normalized prompt rune count (a
// renderer-independent proxy for rendered prompt height). The floor acts as
// the cushion so the tail never dominates the prompt cell:
//
//	promptSize = rune count of newline-normalized prompt text
//	budgetBase = max(0, promptSize - floor)
//	target     = clamp((budgetBase * scale) / 100, floor, ceiling)
//
// using integer floor division. Scale 0 gives the floor; floor == ceiling
// gives absolute fixed-length display mode.
func tableReasoningTailLimit(prompt string, display DisplaySettings) int {
	promptSize := utf8.RuneCountInString(normalizeText(prompt))
	budgetBase := promptSize - display.TableFloor
	if budgetBase < 0 {
		budgetBase = 0
	}
	target := (budgetBase * display.TableScale) / 100
	if target < display.TableFloor {
		target = display.TableFloor
	}
	if target > display.TableCeiling {
		target = display.TableCeiling
	}
	return target
}

// escapeCell makes untrusted prompt/tail text safe inside a markdown table
// cell (and in other markdown inline/bullet lines): markdown/HTML punctuation
// is escaped, pipes stay inside the cell, and newlines become a
// renderer-emitted <br> line break after normalizing CRLF/lone CR to LF.
// Tabs become a single space so tab-separated text does not render as a
// literal escape or run together. Prompt-supplied '<' and '&' are
// entity-encoded too, so literal prompt text such as <br> renders as
// &lt;br&gt; and can never inject markup.
func escapeCell(s string) string {
	s = normalizeText(s)
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '&':
			b.WriteString(`&amp;`)
		case '<':
			b.WriteString(`&lt;`)
		case '>':
			b.WriteString(`&gt;`)
		case '|':
			b.WriteString(`\|`)
		case '`':
			b.WriteString("\\`")
		case '*', '_', '[', ']', '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString("<br>")
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteByte(' ')
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// escapeLabel is the structural subset used for schema labels (conversation
// ids, model labels) and generated finding text: it keeps underscores and
// parentheses readable while still preventing cell/framing breakout and HTML.
func escapeLabel(s string) string {
	s = normalizeText(s)
	var b strings.Builder
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '&':
			b.WriteString(`&amp;`)
		case '<':
			b.WriteString(`&lt;`)
		case '>':
			b.WriteString(`&gt;`)
		case '|':
			b.WriteString(`\|`)
		case '`':
			b.WriteString("\\`")
		case '*', '[', ']', '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	return b.String()
}

// quoteData renders text as a quoted, escaped data cell so it is visibly data.
func quoteData(s string) string {
	return `"` + escapeCell(s) + `"`
}

func shortSHAs(shas []string) string {
	out := make([]string, 0, len(shas))
	for _, sha := range shas {
		if len(sha) > 7 {
			sha = sha[:7]
		}
		out = append(out, sha)
	}
	return strings.Join(out, ", ")
}

// renderListView renders the prompt/model section as one label/value block
// per entry (PowerShell Format-List style), in extractor order. Every entry is
// separated by a single-line markdown horizontal rule "---" with one blank
// line before and after (between entries only; no trailing separator). Labels
// match the table headers and values reuse the same escaping helpers, so
// prompt/tail text stays quoted data and cannot become labels, separators or
// markdown structure.
func renderListView(b *strings.Builder, rows []Row, hasBranch, hasOrchestratorOrigin, hasTail bool, display DisplaySettings) {
	for i, row := range rows {
		if i > 0 {
			b.WriteString("\n---\n\n")
		}
		fields := []string{"**Conversation (short):** " + escapeLabel(row.Conversation)}
		if hasBranch {
			fields = append(fields, "**Branch:** "+branchCell(row))
		}
		if hasOrchestratorOrigin {
			fields = append(fields, "**Origin:** "+originCell(row))
		}
		fields = append(fields,
			"**Prompt (redacted, quoted data):** "+quoteData(row.Prompt),
			"**Model:** "+escapeLabel(row.Model),
		)
		if hasTail {
			tail := "—"
			if row.ReasoningTail != "" {
				tail = quoteData(displayedReasoningTail(row.ReasoningTail, display.ListLength))
			}
			fields = append(fields, "**Reasoning tail:** "+tail)
		}
		for j, field := range fields {
			b.WriteString(field + "\n")
			if j < len(fields)-1 {
				b.WriteString("\n")
			}
		}
	}
}

func renderMarkdown(report Report, criteria string, hasCriteria bool, tableOnly bool, view string, display DisplaySettings) string {
	var b strings.Builder
	b.WriteString("# promptpacket review table\n\n")
	fmt.Fprintf(&b, "Range: %s\n", quoteData(report.Range))
	sectionKind := "table"
	if view == ViewList {
		sectionKind = "list"
	}
	switch report.LogState {
	case extract.StatePresent:
		fmt.Fprintf(&b, "Log state: **present** — %d entries across %d conversation(s); notes found: %d.\n",
			report.EntryCount, report.ConversationCount, report.NotesFound)
		if len(report.CommitsWithoutNotes) > 0 {
			fmt.Fprintf(&b, "Commits without notes: %s\n", escapeCell(shortSHAs(report.CommitsWithoutNotes)))
		}
		fmt.Fprintf(&b, "\n## Prompt/model %s\n\n", sectionKind)
		hasTail := false
		hasBranch := false
		hasOrchestratorOrigin := false
		for _, row := range report.Rows {
			if row.ReasoningTail != "" {
				hasTail = true
			}
			if row.Branch != "" || row.BranchBasis != "" {
				hasBranch = true
			}
			if row.PromptOrigin == "orchestrator" {
				hasOrchestratorOrigin = true
			}
		}
		if view == ViewList {
			renderListView(&b, report.Rows, hasBranch, hasOrchestratorOrigin, hasTail, display)
			break
		}
		headerCells := []string{"Conversation (short)"}
		if hasBranch {
			headerCells = append(headerCells, "Branch")
		}
		if hasOrchestratorOrigin {
			headerCells = append(headerCells, "Origin")
		}
		headerCells = append(headerCells, "Prompt (redacted, quoted data)", "Model")
		if hasTail {
			headerCells = append(headerCells, "Reasoning tail")
		}
		b.WriteString("| " + strings.Join(headerCells, " | ") + " |\n")
		separatorCells := make([]string, len(headerCells))
		for i := range separatorCells {
			separatorCells[i] = "---"
		}
		b.WriteString("| " + strings.Join(separatorCells, " | ") + " |\n")
		for _, row := range report.Rows {
			cells := []string{escapeLabel(row.Conversation)}
			if hasBranch {
				cells = append(cells, branchCell(row))
			}
			if hasOrchestratorOrigin {
				cells = append(cells, originCell(row))
			}
			cells = append(cells, quoteData(row.Prompt), escapeLabel(row.Model))
			if hasTail {
				tail := "—"
				if row.ReasoningTail != "" {
					tail = quoteData(displayedReasoningTail(row.ReasoningTail, tableReasoningTailLimit(row.Prompt, display)))
				}
				cells = append(cells, tail)
			}
			b.WriteString("| " + strings.Join(cells, " | ") + " |\n")
		}
	case extract.StateEmpty:
		b.WriteString("Log state: **empty** — a refs/notes/promptpacket note exists in the range but contains zero entries.\n")
		fmt.Fprintf(&b, "No prompt/model %s: the prompt log is empty.\n", sectionKind)
		if len(report.CommitsWithoutNotes) > 0 {
			fmt.Fprintf(&b, "Commits without notes: %s\n", escapeCell(shortSHAs(report.CommitsWithoutNotes)))
		}
	default:
		b.WriteString("Log state: **missing** — no refs/notes/promptpacket note exists for any commit in the range.\n")
		fmt.Fprintf(&b, "No prompt/model %s: missing prompt log (advisory finding, not a merge blocker).\n", sectionKind)
		if len(report.CommitsWithoutNotes) > 0 {
			fmt.Fprintf(&b, "Commits without notes: %s\n", escapeCell(shortSHAs(report.CommitsWithoutNotes)))
		}
	}

	if len(report.Warnings) > 0 {
		b.WriteString("\n## Warnings\n\n")
		for _, w := range report.Warnings {
			b.WriteString("- " + escapeCell(w) + "\n")
		}
	}
	if tableOnly {
		return b.String()
	}

	b.WriteString("\n## Acceptance criteria\n\n")
	if hasCriteria {
		fmt.Fprintf(&b, "Acceptance criteria: **present** (source: %s).\n\n", quoteData(report.CriteriaSource))
		lines := strings.Split(normalizeText(criteria), "\n")
		for _, line := range lines {
			if line == "" {
				b.WriteString(">\n")
			} else {
				b.WriteString("> " + line + "\n")
			}
		}
	} else {
		b.WriteString("Acceptance criteria: **missing** — no externally supplied criteria were provided. No verdict; prompt review never invents criteria from the prompt log or PR description.\n")
	}

	b.WriteString("\n## Findings\n\n")
	if len(report.Findings) == 0 {
		b.WriteString("- None.\n")
	} else {
		for _, f := range report.Findings {
			b.WriteString("- " + escapeLabel(f.Message) + "\n")
		}
	}

	b.WriteString("\n## Verdict\n\n")
	switch report.VerdictState {
	case VerdictEmitted:
		fmt.Fprintf(&b, "Verdict: **%s** (advisory triage only; never blocks a PR and never replaces code review).\n", report.Verdict)
	case VerdictPending:
		b.WriteString("Verdict: **pending evaluation** — criteria present; apply the advisory triage rules to reach one of: no action, follow-up code review, suggest rework. Advisory only; never blocks a PR and never replaces code review.\n")
	default:
		if !hasCriteria {
			b.WriteString("No verdict — acceptance criteria missing. Prompt review never invents criteria.\n")
		} else {
			fmt.Fprintf(&b, "No verdict — prompt log is %s; there is no prompt content to evaluate against the criteria.\n", report.LogState)
		}
	}
	b.WriteString("\nAdvisory only: prompt review never blocks a PR and never replaces code review.\n")
	return b.String()
}
