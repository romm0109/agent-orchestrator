// Package reviewperm maps reviewer capabilities onto the permission config
// OpenCode and Kilo Code share.
package reviewperm

import (
	"maps"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// Apply opens permission, a deny-by-default config with a "bash" rule map, for
// listed commands and live testing. The last matching rule wins and keys
// encode in sorted order, so the "*" rule always comes first.
func Apply(permission map[string]any, capabilities domain.ReviewerCapabilities) {
	bash, _ := permission["bash"].(map[string]string)
	bash = maps.Clone(bash)
	for _, command := range capabilities.Commands {
		bash[command] = "allow"
	}
	if capabilities.LiveTesting {
		bash["*"] = "allow"
		bash["git push*"] = "deny"
		bash["git commit*"] = "deny"
		permission["edit"] = "allow"
	}
	permission["bash"] = bash
}
