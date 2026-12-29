package orchestrator

import (
	"context"

	"github.com/Spoonsk/promptpacket/internal/gitutil"
)

// LoadLocalRulesContext reads the local per-clone exact-session matcher key
// with one bounded `git config --local --get-all` read (mirroring the
// excludeConversation transport read shape, with stricter safe id validation).
// Callers invoke it only while the effective orchestratorPromptCapture setting
// is true. No network, no history scan. Read errors fail open to no local
// rules; the caller surfaces LocalRuleWarnings loudly and never blocks a
// commit.
func LoadLocalRulesContext(ctx context.Context, r gitutil.Repo) LocalRules {
	if ctx == nil {
		ctx = context.Background()
	}
	out := LocalRules{}
	values, err := r.ConfigGetAllContext(ctx, LocalSessionRuleConfigKey)
	if err != nil {
		out.ReadErr = err
		return out
	}
	for _, raw := range values {
		rule, ok := ParseLocalSessionRule(raw)
		if !ok {
			out.Malformed++
			continue
		}
		out.Rules = append(out.Rules, rule)
	}
	return out
}
