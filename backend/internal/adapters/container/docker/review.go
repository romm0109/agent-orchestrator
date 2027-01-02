package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/box"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/ports"
	"github.com/aoagents/agent-orchestrator/backend/internal/skillassets"
)

// The same version as the desktop app's.
const agentBrowserVersion = "0.45.0"

const browserPackages = "chromium fonts-liberation"

type reviewContainer struct {
	Browser bool     `json:"browser,omitempty"`
	Folders []string `json:"folders,omitempty"`
}

func reviewFile(root string) string { return filepath.Join(box.DockerState(root), "review.json") }

func reviewGitConfig(root string) string { return filepath.Join(runDir(root), "gitconfig") }

// BeginReview records what a reviewer's container gets, before Prepare makes it.
func (e *Engine) BeginReview(session domain.SessionID, harness domain.AgentHarness, spec ports.DockerReviewSpec) error {
	if err := box.MarkDocker(e.opts.DataDir, string(session), string(harness)); err != nil {
		return err
	}
	if !spec.RunsCode {
		if err := box.MarkNoSetup(e.opts.DataDir, string(session)); err != nil {
			return err
		}
	}
	data, err := json.Marshal(reviewContainer{Browser: spec.Browser, Folders: spec.Folders})
	if err != nil {
		return errors.Errorf("record the reviewer's container: %w", err)
	}
	return writePrivate(reviewFile(e.sessionRoot(string(session))), data)
}

func (e *Engine) reviewContainer(session string) reviewContainer {
	var saved reviewContainer
	if data, err := os.ReadFile(reviewFile(e.sessionRoot(session))); err == nil {
		_ = json.Unmarshal(data, &saved)
	}
	return saved
}

func (e *Engine) wantsBrowser(session string) bool {
	return box.DockerReview(session) && e.reviewContainer(session).Browser
}

// WarmReview builds the images of a reviewer's container, which can take minutes.
func (e *Engine) WarmReview(ctx context.Context, project domain.ProjectID, harness domain.AgentHarness, spec ports.DockerReviewSpec) error {
	if err := e.Check(ctx); err != nil {
		return err
	}
	if err := e.checkDisk(ctx); err != nil {
		return err
	}
	image, err := e.ensureImage(ctx, harness)
	if err != nil {
		return err
	}
	if spec.RunsCode {
		setup, err := e.Setup(ctx, project)
		if err != nil {
			return err
		}
		if image, err = e.ensureSetupImage(ctx, "", image, setup); err != nil {
			return err
		}
	}
	if spec.Browser {
		_, err = e.ensureBrowserImage(ctx, image)
	}
	return err
}

// browserStep does nothing in an image that has the browser, such as one from a package.
func browserStep() string {
	return fmt.Sprintf(`RUN %s if [ ! -x /usr/bin/chromium ] || ! command -v agent-browser >/dev/null; then \
	%sapt-get update && apt-get install -y --no-install-recommends %s && rm -rf /var/lib/apt/lists/* \
	&& npm install -g --no-fund --no-audit agent-browser@%s; fi`,
		networkMounts, strings.ReplaceAll(useNetwork, "\n", "; "), browserPackages, agentBrowserVersion)
}

func (e *Engine) ensureBrowserImage(ctx context.Context, base string) (string, error) {
	file := fmt.Sprintf("FROM %s\nUSER 0:0\n%s\nENV AGENT_BROWSER_EXECUTABLE_PATH=/usr/bin/chromium AGENT_BROWSER_ARGS=--no-sandbox,--disable-dev-shm-usage\nUSER %d:%d\n",
		base, browserStep(), os.Getuid(), os.Getgid())
	image := "ao-browser:" + digest(e.dataKey(), file)
	if err := e.ensureBuilt(ctx, image, file, "--label", dataLabel+"="+e.dataKey()); err != nil {
		return "", errors.Errorf("install the live tester's browser: %w", err)
	}
	return image, nil
}

// A reviewer gets none of the worker's files, only its own.
func (e *Engine) reviewMounts(root, session string, harness domain.AgentHarness) []mount {
	data := e.opts.DataDir
	prompts := filepath.Join(data, "prompts", session)
	mounts := []mount{
		{path: root}, {path: box.DockerRepos(root)},
		{path: runDir(root), readOnly: true}, {path: prompts, readOnly: true},
		{path: skillassets.Dir(data), readOnly: true},
	}
	if harness == domain.HarnessPi {
		mounts = append(mounts, mount{path: filepath.Join(prompts, "reviewer", "pi-sessions")})
	}
	for _, folder := range e.reviewContainer(session).Folders {
		mounts = append(mounts, mount{path: folder})
	}
	return mounts
}

func (*Engine) writeReviewGitConfig(root string) error {
	return writePrivate(reviewGitConfig(root), []byte(`[safe]
	directory = *
[url "https://github.com/"]
	insteadOf = git@github.com:
	insteadOf = ssh://git@github.com/
`))
}

// blockGitHub makes gh hand a reviewer's one allowed command, posting its
// review, to Orchestrator.
func (e *Engine) blockGitHub(ctx context.Context, container string) error {
	const script = `printf '#!/bin/sh\nexec /usr/local/bin/ao review gh -- "$@"\n' >/usr/local/bin/gh.new
chmod 0755 /usr/local/bin/gh.new && mv -f /usr/local/bin/gh.new /usr/local/bin/gh`
	if _, err := e.docker(ctx, "exec", "-u", "0", container, "sh", "-c", script); err != nil {
		return errors.Errorf("set up %s: %w", container, err)
	}
	return nil
}
