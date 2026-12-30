// Package skill embeds the PromptPacket skill family payloads, renders each
// skill stamped with the product version, and inspects installed copies so
// `init` can install, update, or preserve locally modified files safely.
package skill

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"strings"
)

// Name is the installed review skill name (directory name and frontmatter name).
const Name = "promptpacket-review"

// SkillMinerName is the installed Skill Miner skill name.
const SkillMinerName = "promptpacket-skill-miner"

// DecisionMinerName is the installed Decision Miner skill name.
const DecisionMinerName = "promptpacket-decision-miner"

// FrictionMapName is the installed Friction Map skill name.
const FrictionMapName = "promptpacket-friction-map"

// OnboardingTourName is the installed Onboarding Tour skill name.
const OnboardingTourName = "promptpacket-onboarding-tour"

// Embedded management lines. The body hash covers the skill content without
// these stamp lines, so local edits (including frontmatter edits) are detected.
const (
	ManagedMarker   = "<!-- promptpacket-skill: installed by `promptpacket init`; managed. Do not edit. -->"
	versionPrefix   = "<!-- promptpacket-skill-version: "
	bodyHashPrefix  = "<!-- promptpacket-skill-body-sha256: "
	stampLineSuffix = " -->"

	// sharedPlaceholderPrefix opens an include placeholder that embeds a shared
	// fragment into a skill template at render time. A placeholder must appear
	// on its own line as <!-- promptpacket-shared: <name> -->.
	sharedPlaceholderPrefix = "<!-- promptpacket-shared:"
	sharedPlaceholderSuffix = "-->"
	sharedPlaceholderNeedle = "<!-- promptpacket-shared"
)

//go:embed promptpacket-review/SKILL.md promptpacket-skill-miner/SKILL.md promptpacket-decision-miner/SKILL.md promptpacket-friction-map/SKILL.md promptpacket-onboarding-tour/SKILL.md
var skillFS embed.FS

//go:embed shared/mining-conventions.md
var sharedFS embed.FS

// Skill describes one embedded skill template.
type Skill struct {
	Name         string
	TemplatePath string
}

// Skills is the embedded skill family registry. Every embedded skill is
// rendered, version-stamped, installed, updated, inspected and uninstalled
// together under the existing reviewSkill opt-out.
var Skills = []Skill{
	{Name: Name, TemplatePath: "promptpacket-review/SKILL.md"},
	{Name: SkillMinerName, TemplatePath: "promptpacket-skill-miner/SKILL.md"},
	{Name: DecisionMinerName, TemplatePath: "promptpacket-decision-miner/SKILL.md"},
	{Name: FrictionMapName, TemplatePath: "promptpacket-friction-map/SKILL.md"},
	{Name: OnboardingTourName, TemplatePath: "promptpacket-onboarding-tour/SKILL.md"},
}

// sharedFragments maps include placeholder names to embedded fragment paths.
// Mining skills include these fragments instead of duplicating conventions.
var sharedFragments = map[string]string{
	"mining-conventions": "shared/mining-conventions.md",
}

// Harness describes one supported harness skill installation root.
type Harness struct {
	Name      string
	SkillRoot string
	// RelativePath is the review-skill repo-relative path. It is kept for
	// backward compatibility; use Targets for every embedded skill.
	RelativePath string
}

// Path returns the repo-relative SKILL.md path for skillName on this harness.
func (h Harness) Path(skillName string) string {
	return h.SkillRoot + "/" + skillName + "/SKILL.md"
}

// Harnesses lists the supported harness skill roots, with repository-relative
// slash paths. The installed files are committed and upgraded through review.
var Harnesses = []Harness{
	{Name: "opencode", SkillRoot: ".opencode/skills", RelativePath: ".opencode/skills/" + Name + "/SKILL.md"},
	{Name: "claude-code", SkillRoot: ".claude/skills", RelativePath: ".claude/skills/" + Name + "/SKILL.md"},
	{Name: "copilot", SkillRoot: ".github/skills", RelativePath: ".github/skills/" + Name + "/SKILL.md"},
}

// Target is one concrete embedded skill installation target: a skill on one
// harness, with its repository-relative slash path.
type Target struct {
	Skill        string
	Harness      string
	RelativePath string
}

// Targets returns every embedded skill × supported harness target in
// deterministic skill-major order (all harnesses for promptpacket-review, then
// all harnesses for promptpacket-skill-miner, then promptpacket-decision-miner,
// then promptpacket-friction-map, then promptpacket-onboarding-tour, and so on).
func Targets() []Target {
	out := make([]Target, 0, len(Skills)*len(Harnesses))
	for _, s := range Skills {
		for _, h := range Harnesses {
			out = append(out, Target{
				Skill:        s.Name,
				Harness:      h.Name,
				RelativePath: h.Path(s.Name),
			})
		}
	}
	return out
}

// TargetPaths returns only the repo-relative paths of every embedded skill
// target, in Targets order.
func TargetPaths() []string {
	targets := Targets()
	out := make([]string, 0, len(targets))
	for _, t := range targets {
		out = append(out, t.RelativePath)
	}
	return out
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func templatePathFor(name string) (string, bool) {
	for _, s := range Skills {
		if s.Name == name {
			return s.TemplatePath, true
		}
	}
	return "", false
}

// TemplateFor returns the normalized raw skill template shipped in this repo
// for name (without expanded shared fragments or version stamp lines).
func TemplateFor(name string) string {
	path, ok := templatePathFor(name)
	if !ok {
		panic("skill: unknown embedded skill: " + name)
	}
	data, err := skillFS.ReadFile(path)
	if err != nil {
		// The file is embedded at build time; a miss is a programming error.
		panic("skill: embedded skill missing: " + err.Error())
	}
	return normalizeNewlines(string(data))
}

// Template returns the normalized review skill content shipped in this repo
// (without expanded shared fragments or version stamp lines).
func Template() string {
	return TemplateFor(Name)
}

func splitFrontmatter(normalized string) (front, body string, ok bool) {
	lines := strings.Split(normalized, "\n")
	if len(lines) < 3 || lines[0] != "---" {
		return "", "", false
	}
	for i := 1; i < len(lines); i++ {
		if lines[i] == "---" {
			return strings.Join(lines[:i+1], "\n") + "\n", strings.Join(lines[i+1:], "\n"), true
		}
	}
	return "", "", false
}

func contentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// normalizeSharedFragment normalizes line endings and trims surrounding blank
// lines so the fragment has no leading blank line and ends with exactly one
// trailing newline.
func normalizeSharedFragment(content string) string {
	content = normalizeNewlines(content)
	content = strings.Trim(content, "\n")
	return content + "\n"
}

// sharedFragment returns the normalized embedded shared fragment for name.
func sharedFragment(name string) (string, error) {
	path, ok := sharedFragments[name]
	if !ok {
		return "", fmt.Errorf("unknown shared fragment %q", name)
	}
	data, err := sharedFS.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("embedded shared fragment %q missing: %w", name, err)
	}
	fragment := normalizeSharedFragment(string(data))
	if strings.TrimSpace(fragment) == "" {
		return "", fmt.Errorf("embedded shared fragment %q is empty", name)
	}
	return fragment, nil
}

// parseSharedPlaceholder parses one line that must be a shared include
// placeholder on its own. It returns ok=false for malformed placeholders.
func parseSharedPlaceholder(line string) (name string, ok bool) {
	trimmed := strings.TrimSpace(line)
	if !strings.HasPrefix(trimmed, sharedPlaceholderPrefix) || !strings.HasSuffix(trimmed, sharedPlaceholderSuffix) {
		return "", false
	}
	name = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(trimmed, sharedPlaceholderPrefix), sharedPlaceholderSuffix))
	if name == "" {
		return "", false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return "", false
		}
	}
	return name, true
}

// expandShared replaces every shared include placeholder line with the
// normalized embedded fragment. Unknown or malformed placeholders return an
// error so template defects never silently leak markers into installed files.
func expandShared(template string) (string, error) {
	normalized := normalizeNewlines(template)
	lines := strings.Split(normalized, "\n")
	out := make([]string, 0, len(lines))
	for i, line := range lines {
		if !strings.Contains(line, sharedPlaceholderNeedle) {
			out = append(out, line)
			continue
		}
		name, ok := parseSharedPlaceholder(line)
		if !ok {
			return "", fmt.Errorf("line %d: malformed shared placeholder %q (expected <!-- promptpacket-shared: <name> --> on its own line)", i+1, line)
		}
		fragment, err := sharedFragment(name)
		if err != nil {
			return "", err
		}
		out = append(out, strings.Split(strings.TrimSuffix(fragment, "\n"), "\n")...)
	}
	return strings.Join(out, "\n"), nil
}

// renderTemplate expands shared placeholders in a skill template, requires
// frontmatter to stay first so harness discovery recognizes the skill, and
// stamps version and body hash. The body hash covers the expanded content so
// Inspect detects edits against the installed file.
func renderTemplate(template, version string) []byte {
	expanded, err := expandShared(template)
	if err != nil {
		// Templates are embedded and controlled by tests; keep failure explicit.
		panic("skill: " + err.Error())
	}
	front, body, ok := splitFrontmatter(expanded)
	if !ok {
		// Template is embedded and controlled by tests; keep failure explicit.
		panic("skill: skill template is missing frontmatter")
	}
	hash := contentHash(expanded)
	var b strings.Builder
	b.WriteString(front)
	b.WriteString(ManagedMarker + "\n")
	b.WriteString(versionPrefix + version + stampLineSuffix + "\n")
	b.WriteString(bodyHashPrefix + hash + stampLineSuffix + "\n")
	b.WriteString(body)
	return []byte(b.String())
}

// RenderSkill returns the installed content for embedded skill name, stamped
// with version. Shared placeholders are expanded before hashing. The
// frontmatter stays first so harness skill discovery recognizes the skill.
func RenderSkill(name, version string) []byte {
	return renderTemplate(TemplateFor(name), version)
}

// Render returns the installed review skill file content stamped with version.
// Shared placeholders are expanded before hashing. The frontmatter stays first
// so harness skill discovery recognizes the skill.
func Render(version string) []byte {
	return RenderSkill(Name, version)
}

// Installation describes an inspected skill file. Managed is true only when
// the managed marker is present; BodyMatches is true when the content minus
// stamp lines still hashes to the recorded body hash (no local modifications).
type Installation struct {
	Managed      bool
	ValidHeader  bool
	Version      string
	RecordedHash string
	ComputedHash string
	BodyMatches  bool
}

// Inspect examines an installed file (or candidate content) for the managed
// stamp header and checks whether the content is unmodified since installation.
func Inspect(content []byte) Installation {
	normalized := normalizeNewlines(string(content))
	lines := strings.Split(normalized, "\n")
	markerIdx := -1
	for i, line := range lines {
		if strings.TrimSpace(line) == ManagedMarker {
			markerIdx = i
			break
		}
	}
	if markerIdx < 0 {
		return Installation{}
	}
	inst := Installation{Managed: true}
	if markerIdx+3 > len(lines)-1 {
		return inst
	}
	versionLine := lines[markerIdx+1]
	hashLine := lines[markerIdx+2]
	if !strings.HasPrefix(versionLine, versionPrefix) || !strings.HasSuffix(versionLine, stampLineSuffix) {
		return inst
	}
	if !strings.HasPrefix(hashLine, bodyHashPrefix) || !strings.HasSuffix(hashLine, stampLineSuffix) {
		return inst
	}
	version := strings.TrimSuffix(strings.TrimPrefix(versionLine, versionPrefix), stampLineSuffix)
	recorded := strings.TrimSuffix(strings.TrimPrefix(hashLine, bodyHashPrefix), stampLineSuffix)
	if len(recorded) != sha256.Size*2 {
		return inst
	}
	if _, err := hex.DecodeString(recorded); err != nil {
		return inst
	}
	inst.ValidHeader = true
	inst.Version = version
	inst.RecordedHash = recorded
	noStampLines := make([]string, 0, len(lines)-3)
	noStampLines = append(noStampLines, lines[:markerIdx]...)
	noStampLines = append(noStampLines, lines[markerIdx+3:]...)
	computed := contentHash(strings.Join(noStampLines, "\n"))
	inst.ComputedHash = computed
	inst.BodyMatches = computed == recorded
	return inst
}

// ContentMatchesSkill reports whether content, ignoring line-ending
// differences, exactly equals the rendered skill name for version (including
// stamp lines).
func ContentMatchesSkill(name string, content []byte, version string) bool {
	return contentMatchesTemplate(content, TemplateFor(name), version)
}

// ContentMatches reports whether content, ignoring line-ending differences,
// exactly equals the rendered review skill for version (including stamp lines).
func ContentMatches(content []byte, version string) bool {
	return ContentMatchesSkill(Name, content, version)
}

// contentMatchesTemplate compares content against a rendered template. Shared
// placeholders in the template are expanded before comparison.
func contentMatchesTemplate(content []byte, template, version string) bool {
	return normalizeNewlines(string(content)) == string(renderTemplate(template, version))
}
