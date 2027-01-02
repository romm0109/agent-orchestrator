package daemon

import (
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/config"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/controllers"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/opencodeconfig"
	"github.com/aoagents/agent-orchestrator/backend/internal/service/serverconnections"
)

// serverConnections works only in the server image: its start script reads the
// saved file, and its container starts again when the daemon stops.
func serverConnections(cfg config.Config, openCode *opencodeconfig.Service) controllers.ServerConnectionsService {
	if os.Getenv("PULLCREW_RUN_DIR") == "" {
		return nil
	}
	return serverconnections.New(filepath.Join(cfg.StateDir, "connections.json"), openCode.LiteLLMModel, func() {
		time.AfterFunc(500*time.Millisecond, func() {
			if self, err := os.FindProcess(os.Getpid()); err == nil {
				_ = self.Signal(syscall.SIGTERM)
			}
		})
	})
}
