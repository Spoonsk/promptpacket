package setup

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Spoonsk/promptpacket/internal/skill"
)

// planReviewSkill plans install/update actions for every embedded skill across
// all supported harness layouts (the review and mining skills are the embedded
// skill family installed together under the existing reviewSkill opt-out).
// Unmanaged files and locally modified managed skills are left untouched with
// a warning rather than overwritten.
func planReviewSkill(root, version string) ([]plannedAction, []string, error) {
	var actions []plannedAction
	var warnings []string
	for _, t := range skill.Targets() {
		desired := skill.RenderSkill(t.Skill, version)
		rel := t.RelativePath
		target := filepath.Join(root, filepath.FromSlash(rel))
		content, err := os.ReadFile(target)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, nil, fmt.Errorf("reading skill %s: %w", rel, err)
		}
		if errors.Is(err, os.ErrNotExist) {
			path := target
			body := append([]byte(nil), desired...)
			actionDesc := fmt.Sprintf("install skill %s (version %s) at %s", t.Skill, version, rel)
			actions = append(actions, plannedAction{
				description: actionDesc,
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
			warnings = append(warnings, fmt.Sprintf("existing file %s is not a promptpacket-managed skill; leaving it untouched (remove it to let init install the skill)", rel))
		case !inst.ValidHeader || !inst.BodyMatches:
			warnings = append(warnings, fmt.Sprintf("skill %s has local modifications or an invalid managed header; leaving it untouched (remove or revert it to let init update it)", rel))
		case skill.ContentMatchesSkill(t.Skill, content, version):
			// Up to date: no action.
		default:
			desc := fmt.Sprintf("update skill %s to version %s at %s", t.Skill, version, rel)
			if inst.Version != "" && inst.Version != version {
				desc = fmt.Sprintf("update skill %s (%s -> %s) at %s", t.Skill, inst.Version, version, rel)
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
