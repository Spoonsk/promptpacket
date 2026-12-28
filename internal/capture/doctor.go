package capture

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/Spoonsk/promptreceipts/internal/gitutil"
)

// DoctorInspectOptions controls read-only capture diagnostics for `doctor`.
type DoctorInspectOptions struct {
	Repo              gitutil.Repo
	CommonGitDir      string
	Now               time.Time
	StaleWindowDays   int
	ProviderLocations map[string][]string
	Providers         []Provider
}

// DoctorInspection is the value-free, read-only capture diagnostic snapshot.
// It never contains prompt, reasoning or tool text. Provider-specific details
// are normalized into ProviderInspection entries; shared doctor loops over
// them without switching on provider ids.
type DoctorInspection struct {
	WatermarkPath          string
	WatermarkExists        bool
	WatermarkInvalid       bool
	WatermarkConversations int
	WatermarkUpdatedAt     string
	WatermarkAge           time.Duration
	WatermarkStale         bool
	WatermarkAhead         bool
	AheadReasons           []string

	Providers []ProviderInspection
	Warnings  []string
	Fixes     []string
}

const recentSessionWindow = 24 * time.Hour

// InspectForDoctor performs read-only capture diagnostics for doctor: shared
// watermark sanity plus each registered provider's value-free discovery and
// cursor checks. It writes nothing and never opens org caches/network.
func InspectForDoctor(ctx context.Context, opts DoctorInspectOptions) DoctorInspection {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Now.IsZero() {
		opts.Now = time.Now().UTC()
	}
	now := opts.Now.UTC()
	common := strings.TrimSpace(opts.CommonGitDir)
	if common == "" {
		common = opts.Repo.CommonGitDirContext(ctx)
	}
	out := DoctorInspection{
		WatermarkPath: WatermarkPath(common),
	}
	rawRepoRoot := strings.TrimSpace(opts.Repo.Root)
	repoRoot := normalizeAbs(rawRepoRoot)

	// Watermark first (also needed for ahead/stale checks).
	wm, exists, wmErr := LoadWatermark(common)
	out.WatermarkExists = exists
	if wmErr != nil {
		out.WatermarkInvalid = true
		out.Warnings = append(out.Warnings, "capture watermark is invalid or unreadable ("+wmErr.Error()+"); capture will reprocess sessions safely on the next commit (at-least-once)")
		out.Fixes = append(out.Fixes, fmt.Sprintf("Remove or repair the invalid capture watermark at %s to reset capture cursors (the next capture reprocesses safely; transport deduplicates); doctor --fix never edits local capture state", out.WatermarkPath))
	} else if wm != nil {
		out.WatermarkConversations = len(wm.Conversations)
	}
	if exists && wm != nil && wmErr == nil {
		updated := wm.UpdatedAt
		if strings.TrimSpace(updated) == "" {
			updated = wm.LastSyncAt
		}
		out.WatermarkUpdatedAt = updated
		if strings.TrimSpace(updated) != "" {
			if ts, err := time.Parse(time.RFC3339Nano, updated); err == nil {
				age := now.Sub(ts.UTC())
				out.WatermarkAge = age
				if age < -5*time.Minute {
					out.WatermarkAhead = true
					out.AheadReasons = append(out.AheadReasons, "capture watermark timestamp is in the future")
				}
				if opts.StaleWindowDays > 0 {
					staleAfter := time.Duration(opts.StaleWindowDays) * 24 * time.Hour
					if age > staleAfter {
						out.WatermarkStale = true
						out.Warnings = append(out.Warnings, "capture watermark is stale (last updated "+updated+"; older than the stale window)")
						out.Fixes = append(out.Fixes, "Make a new commit after an agent prompt to refresh capture; if no prompts are being captured, check the harness session locations in the capture details and the capture hook")
					}
				}
			}
		} else if exists {
			out.Warnings = append(out.Warnings, "capture watermark has no updated timestamp (cannot tell whether capture is stuck)")
			out.Fixes = append(out.Fixes, fmt.Sprintf("Repair or remove the capture watermark at %s so the next capture writes a timestamped cursor (transport deduplicates); doctor --fix never edits local capture state", out.WatermarkPath))
		}
	}

	providers := opts.Providers
	if len(providers) == 0 {
		providers = defaultCaptureProviders()
	}
	for _, provider := range providers {
		if provider == nil {
			continue
		}
		name := strings.TrimSpace(provider.Name())
		if name == "" {
			out.Warnings = append(out.Warnings, "capture doctor skipped a provider with no name")
			continue
		}
		pOpts := ProviderOptions{
			RepoRoot:          repoRoot,
			RawRepoRoot:       rawRepoRoot,
			Repo:              opts.Repo,
			Now:               now,
			StaleWindowDays:   opts.StaleWindowDays,
			ExplicitLocations: append([]string(nil), opts.ProviderLocations[name]...),
			ProviderState:     nil,
			Conversations:     conversationStatesForSource(wm, name),
		}
		if wm != nil {
			pOpts.ProviderState = cloneRawJSON(wm.Providers[name])
		}
		insp, err := provider.Inspect(ctx, pOpts)
		if err != nil {
			msg := name + " capture inspection could not complete"
			if ctx.Err() == nil && err.Error() != "" {
				msg += ": " + err.Error()
			}
			insp = ProviderInspection{
				Source:   name,
				Name:     name,
				Warnings: []string{msg},
				Fixes:    []string{"Check the " + name + " session location and permissions, then rerun doctor"},
			}
		}
		if insp.Source == "" {
			insp.Source = name
		}
		if insp.Name == "" {
			insp.Name = name
		}
		out.Providers = append(out.Providers, insp)
		out.Warnings = append(out.Warnings, insp.Warnings...)
		out.Fixes = append(out.Fixes, insp.Fixes...)
		if len(insp.AheadReasons) > 0 {
			out.WatermarkAhead = true
			out.AheadReasons = append(out.AheadReasons, insp.AheadReasons...)
		}
	}
	if out.WatermarkAhead {
		// Avoid duplicating an identical warning if a future provider already
		// included one.
		joined := strings.Join(out.AheadReasons, "; ")
		if joined != "" && !containsWarning(out.Warnings, "capture watermark is ahead of reality") {
			out.Warnings = append(out.Warnings, "capture watermark is ahead of reality: "+joined)
			out.Fixes = append(out.Fixes, fmt.Sprintf("If the session store was reset/replaced, remove the capture watermark at %s to reset cursors (transport deduplicates); otherwise check the clock and session database", out.WatermarkPath))
		}
	}
	return out
}

func containsWarning(warnings []string, substr string) bool {
	for _, w := range warnings {
		if strings.Contains(w, substr) {
			return true
		}
	}
	return false
}
