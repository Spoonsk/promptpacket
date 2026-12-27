package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Spoonsk/promptreceipts/internal/skill"
)

// planReviewSkill plans install/update actions for the embedded review skill
// across all supported harness layouts. Unmanaged files and locally modified
// managed skills are left untouched with a warning rather than overwritten.
func planReviewSkill(root, version string) ([]plannedAction, []string, error) {
	desired := skill.Render(version)
	var actions []plannedAction
	var warnings []string
	for _, h := range skill.Harnesses {
		rel := h.RelativePath
		target := filepath.Join(root, filepath.FromSlash(rel))
		content, err := os.ReadFile(target)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("reading review skill %s: %w", rel, err)
		}
		if errors.Is(err, os.ErrNotExist) {
			path := target
			body := append([]byte(nil), desired...)
			actions = append(actions, plannedAction{
				description: fmt.Sprintf("install review skill (version %s) at %s", version, rel),
				apply: func() error {
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						return err
					}
					return os.WriteFile(path, body, 0o644)
				},
			})
			continue
		}
		inst := skill.Inspect(content)
		switch {
		case !inst.Managed:
			warnings = append(warnings, fmt.Sprintf("existing file %s is not a promptreceipts-managed review skill; leaving it untouched (remove it to let init install the skill)", rel))
		case !inst.ValidHeader || !inst.BodyMatches:
			warnings = append(warnings, fmt.Sprintf("review skill %s has local modifications or an invalid managed header; leaving it untouched (remove or revert it to let init update it)", rel))
		case skill.ContentMatches(content, version):
			// Up to date: no action.
		default:
			desc := fmt.Sprintf("update review skill to version %s at %s", version, rel)
			if inst.Version != "" && inst.Version != version {
				desc = fmt.Sprintf("update review skill (%s -> %s) at %s", inst.Version, version, rel)
			}
			path := target
			body := append([]byte(nil), desired...)
			actions = append(actions, plannedAction{
				description: desc,
				apply: func() error {
					if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
						return err
					}
					return os.WriteFile(path, body, 0o644)
				},
			})
		}
	}
	return actions, warnings, nil
}
