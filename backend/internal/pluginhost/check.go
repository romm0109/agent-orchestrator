package pluginhost

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

const checkTimeout = 30 * time.Second

var (
	listensTo  = regexp.MustCompile("\\bao\\.on\\(\\s*[\"'`]([^\"'`]+)[\"'`]")
	addsNear   = regexp.MustCompile("\\bnear:\\s*[\"'`]([^\"'`]+)[\"'`]")
	addsWhole  = regexp.MustCompile(`\bao\.ui\.(page|panel|settings|floating)\(`)
	replaces   = regexp.MustCompile("\\bao\\.replace\\(\\s*[\"'`]([^\"'`]+)[\"'`]")
	styles     = regexp.MustCompile(`\bao\.(style)\(`)
	addsBeside = regexp.MustCompile(`\b(nearElement):`)
)

// Check finds mistakes in a plugin without running it. dir is where the
// folder's files are.
func Check(ctx context.Context, node, hostDir, dir string, folder Folder) ([]Problem, error) {
	problems := slices.Clone(folder.Problems)
	uses := folder.Manifest.Uses
	code := make([]string, 0, len(folder.Files))
	for _, file := range folder.Files {
		switch extension := path.Ext(file.Name); {
		case strings.HasSuffix(file.Name, ".d.ts"):
			continue
		case slices.Contains([]string{".tsx", ".jsx", ".cts"}, extension):
			problems = append(problems, Problem{File: file.Name, Message: extension + " files are not supported; use .ts or .js"})
			continue
		case !slices.Contains([]string{".ts", ".mts", ".js", ".mjs"}, extension):
			continue
		}
		code = append(code, file.Name)
		for _, match := range listensTo.FindAllSubmatch(file.Data, -1) {
			name := string(match[1])
			if _, known := Event(name); !known {
				problems = append(problems, Problem{File: file.Name, Message: fmt.Sprintf("listens to %q, but there is no such event", name)})
			} else if !slices.Contains(uses.Events, name) {
				problems = append(problems, Problem{File: file.Name, Message: fmt.Sprintf("listens to %q, which is not in uses.events", name)})
			}
		}
		for _, match := range slices.Concat(addsNear.FindAllSubmatch(file.Data, -1), addsWhole.FindAllSubmatch(file.Data, -1), addsBeside.FindAllSubmatch(file.Data, -1), replaces.FindAllSubmatch(file.Data, -1), styles.FindAllSubmatch(file.Data, -1)) {
			name := string(match[1])
			switch {
			case name == "nearElement":
				name = "anywhere"
			case name == "style":
				name = PlaceLook
			case strings.HasPrefix(string(match[0]), "ao.replace("):
				name = "replace." + name
			}
			if _, known := Place(name); !known {
				problems = append(problems, Problem{File: file.Name, Message: fmt.Sprintf("adds to %q, but there is no such place", name)})
			} else if !slices.Contains(uses.UI, name) {
				problems = append(problems, Problem{File: file.Name, Message: fmt.Sprintf("adds to %q, which is not in uses.ui", name)})
			}
		}
		for _, action := range Actions {
			called := regexp.MustCompile(`\b(ao|e|event)\.` + regexp.QuoteMeta(action.Name) + `\(`).Match(file.Data)
			if called && !slices.Contains(uses.Actions, action.Name) {
				problems = append(problems, Problem{File: file.Name, Message: fmt.Sprintf("calls %q, which is not in uses.actions", action.Name)})
			}
			if action.StepOnly && regexp.MustCompile(`\bao\.`+regexp.QuoteMeta(action.Name)+`\(`).Match(file.Data) {
				problems = append(problems, Problem{File: file.Name, Message: fmt.Sprintf("calls ao.%s, but it exists only on the event: e.%s", action.Name, action.Name)})
			}
		}
	}
	if len(code) == 0 {
		return problems, nil
	}
	input, err := json.Marshal(code)
	if err != nil {
		return nil, errors.Errorf("check plugin: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()
	cmd := aoprocess.CommandContext(ctx, node, "--disable-warning=ExperimentalWarning", "--experimental-vm-modules", checkScript(hostDir), dir) //nolint:gosec // Orchestrator's own packaged Node and script.
	cmd.Env = Environment()
	cmd.Stdin = bytes.NewReader(input)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, errors.Errorf("check plugin: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	var found []Problem
	if err := json.Unmarshal(out, &found); err != nil {
		return nil, errors.Errorf("check plugin: %w", err)
	}
	return append(problems, found...), nil
}
