// Package skill embeds the promptreceipts review skill payload, renders it
// stamped with the product version, and inspects installed copies so `init`
// can install, update, or preserve locally modified files safely.
package skill

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"strings"
)

// Name is the installed review skill name (directory name and frontmatter name).
const Name = "promptreceipts-review"

// Embedded management lines. The body hash covers the skill content without
// these stamp lines, so local edits (including frontmatter edits) are detected.
const (
	ManagedMarker     = "<!-- promptreceipts-skill: installed by `promptreceipts init`; managed. Do not edit. -->"
	versionPrefix     = "<!-- promptreceipts-skill-version: "
	bodyHashPrefix    = "<!-- promptreceipts-skill-body-sha256: "
	stampLineSuffix   = " -->"
	skillTemplatePath = "promptreceipts-review/SKILL.md"
)

//go:embed promptreceipts-review/SKILL.md
var skillFS embed.FS

// Harness describes one supported harness skill installation target.
type Harness struct {
	Name         string
	RelativePath string
}

// Harnesses lists the supported harness installations, with repository-relative
// slash paths. The installed files are committed and upgraded through review.
var Harnesses = []Harness{
	{Name: "opencode", RelativePath: ".opencode/skills/" + Name + "/SKILL.md"},
	{Name: "claude-code", RelativePath: ".claude/skills/" + Name + "/SKILL.md"},
	{Name: "copilot", RelativePath: ".github/skills/" + Name + "/SKILL.md"},
}

func normalizeNewlines(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

// Template returns the normalized skill content shipped in this repo (without
// version stamp lines).
func Template() string {
	data, err := skillFS.ReadFile(skillTemplatePath)
	if err != nil {
		// The file is embedded at build time; a miss is a programming error.
		panic("skill: embedded review skill missing: " + err.Error())
	}
	return normalizeNewlines(string(data))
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

// Render returns the installed skill file content stamped with version. The
// frontmatter stays first so harness skill discovery recognizes the skill.
func Render(version string) []byte {
	template := Template()
	front, body, ok := splitFrontmatter(template)
	if !ok {
		// Template is embedded and controlled by tests; keep failure explicit.
		panic("skill: review skill template is missing frontmatter")
	}
	hash := contentHash(template)
	var b strings.Builder
	b.WriteString(front)
	b.WriteString(ManagedMarker + "\n")
	b.WriteString(versionPrefix + version + stampLineSuffix + "\n")
	b.WriteString(bodyHashPrefix + hash + stampLineSuffix + "\n")
	b.WriteString(body)
	return []byte(b.String())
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

// ContentMatches reports whether content, ignoring line-ending differences,
// exactly equals the rendered skill for version (including stamp lines).
func ContentMatches(content []byte, version string) bool {
	return normalizeNewlines(string(content)) == string(Render(version))
}
