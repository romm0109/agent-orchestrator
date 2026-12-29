package localrun

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// packageManagers maps the file a package manager writes to the command that
// updates what is already installed.
var packageManagers = []struct {
	file, command string
	node          bool
}{
	{"pnpm-lock.yaml", "pnpm install", true},
	{"yarn.lock", "yarn install", true},
	{"bun.lock", "bun install", true},
	{"bun.lockb", "bun install", true},
	{"package-lock.json", "npm install", true},
	{"npm-shrinkwrap.json", "npm install", true},
	{"package.json", "npm install", true},
	{"uv.lock", "uv sync", false},
	{"poetry.lock", "poetry install", false},
	{"Pipfile.lock", "pipenv sync", false},
	{"Gemfile.lock", "bundle install", false},
	{"composer.lock", "composer install", false},
	{"mix.lock", "mix deps.get", false},
	{"requirements.txt", "", false},
}

// Install is how a service's packages are installed.
type Install struct {
	Folder  string
	Command string
	files   []string
	node    bool
}

// Key names the install in the clone's state.
func (i Install) Key() string { return i.Folder + "\x00" + i.Command }

// FindInstall picks the install of a service from the lockfiles between its
// folder and the top of its clone. ok is false when there is nothing to install.
func FindInstall(service domain.LocalServiceConfig, top string) (install Install, ok bool) {
	if service.Install == domain.LocalInstallNever {
		return Install{}, false
	}
	install = Install{Folder: service.Folder, Command: service.InstallCommand}
	manifest := ""
	for dir := service.Folder; ; dir = filepath.Dir(dir) {
		for _, manager := range packageManagers {
			path := filepath.Join(dir, manager.file)
			if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
				continue
			}
			install.files = append(install.files, path)
			// A lockfile further up covers a package.json that has none beside it.
			if manager.file == "package.json" {
				if manifest == "" {
					manifest = dir
				}
				continue
			}
			if command := manager.command; install.Command == "" {
				if manager.file == "requirements.txt" {
					command = pipInstall(dir)
				}
				if command != "" {
					install.Folder, install.Command, install.node = dir, command, manager.node
				}
			}
		}
		if dir == top || dir == filepath.Dir(dir) {
			break
		}
	}
	if install.Command == "" && manifest != "" {
		install.Folder, install.Command, install.node = manifest, "npm install --no-package-lock", true
	}
	return install, install.Command != ""
}

func pipInstall(dir string) string {
	for _, venv := range []string{".venv", "venv"} {
		pip := filepath.Join(venv, "bin", "pip")
		if runtime.GOOS == "windows" {
			pip = filepath.Join(venv, "Scripts", "pip.exe")
		}
		if _, err := os.Stat(filepath.Join(dir, pip)); err == nil {
			return pip + " install -r requirements.txt"
		}
	}
	return ""
}

// Wants identifies the packages the clone's files ask for.
func (i Install) Wants() string {
	hash := sha256.New()
	for _, path := range i.files {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if filepath.Base(path) == "package.json" {
			data = dependencies(data)
		}
		_, _ = hash.Write([]byte(path + "\x00"))
		_, _ = hash.Write(data)
	}
	return hex.EncodeToString(hash.Sum(nil))
}

// dependencies keeps the part of a package.json that decides what is installed,
// so a changed script does not count.
func dependencies(data []byte) []byte {
	var all map[string]json.RawMessage
	if json.Unmarshal(data, &all) != nil {
		return data
	}
	kept := map[string]json.RawMessage{}
	for _, key := range []string{"dependencies", "devDependencies", "optionalDependencies", "peerDependencies", "overrides", "resolutions", "workspaces", "packageManager", "pnpm"} {
		if value, ok := all[key]; ok {
			kept[key] = value
		}
	}
	out, err := json.Marshal(kept)
	if err != nil {
		return data
	}
	return out
}

// Missing reports whether nothing is installed yet, for the package managers
// that install into the clone.
func (i Install) Missing() bool {
	if !i.node {
		return false
	}
	for _, name := range []string{"node_modules", ".pnp.cjs"} {
		if _, err := os.Stat(filepath.Join(i.Folder, name)); err == nil {
			return false
		}
	}
	return true
}

// Run installs the packages. A lockfile the install only rewrote goes back to
// what the clone had, so the next switch does not find unfinished files.
func (i Install) Run(ctx context.Context, owner, top string, settings map[string]string, log *Log) error {
	var clean []string
	for _, file := range i.files {
		if out, err := git(ctx, top, "status", "--porcelain", "--", file); err == nil && out == "" {
			clean = append(clean, file)
		}
	}
	err := RunOnce(ctx, owner, i.Folder, i.Command, settings, log)
	for _, file := range clean {
		after := context.WithoutCancel(ctx)
		if out, statusErr := git(after, top, "status", "--porcelain", "--untracked-files=no", "--", file); statusErr == nil && out != "" {
			_, _ = git(after, top, "checkout", "--quiet", "--", file)
		}
	}
	return err
}
