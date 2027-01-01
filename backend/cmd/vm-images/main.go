// Command vm-images builds the container images that deploy/vm puts in the
// package for a Linux server with no internet, and prints their names.
//
//	go run ./cmd/vm-images opencode-v2=2.7.0 claude-code=2.1.358
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/adapters/container/docker"
	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

func main() {
	if err := run(context.Background(), os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, agents []string) error {
	folder, err := os.MkdirTemp("", "vm-images-")
	if err != nil {
		return err
	}
	defer func() { _ = os.RemoveAll(folder) }()
	engine := docker.New(ctx, docker.Options{DataDir: folder, Log: slog.New(slog.NewTextHandler(os.Stderr, nil))})
	for _, agent := range agents {
		name, version, _ := strings.Cut(agent, "=")
		images, err := engine.PackageImages(ctx, domain.AgentHarness(name), version)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		fmt.Println(strings.Join(images, "\n"))
	}
	return nil
}
