// Package localshell decides what a local Orchestrator V2 orchestrator may do:
// Policy blocks changing a repo and publishing, and Orchestrator lists the
// desktop CLI's ao commands it may run.
package localshell

import "github.com/aoagents/agent-orchestrator/backend/pkg/orchestratorshell"

// Orchestrator holds the ao commands of a local orchestrator.
var Orchestrator = orchestratorshell.New(aoCommands)

// aoCommands lists the ao commands an orchestrator may run. A nil entry allows
// the whole group. Commands that run a program, change this machine or grant
// access are left out, so a new command is refused until it is added here. local
// is the exception: the user asks the orchestrator to run the project's services.
var aoCommands = map[string][]string{
	"account":      {"ls", "list", "show", "switch"},
	"actions":      nil,
	"agent":        nil,
	"app":          nil,
	"artifact":     {"add", "get", "ls", "share", "shares", "unshare"},
	"automation":   nil,
	"automations":  nil,
	"browser":      aoBrowserCommands,
	"call":         nil,
	"cloud":        nil,
	"computer":     nil,
	"connector":    {"list", "ls"},
	"connectors":   {"list", "ls"},
	"device":       {"close", "install", "launch", "open", "status"},
	"doctor":       nil,
	"follow-up":    nil,
	"help":         nil,
	"hosts":        nil,
	"local":        nil,
	"media":        nil,
	"mission":      nil,
	"orchestrator": nil,
	"pane":         {"close", "focus", "interrupt", "list", "ls", "read", "remove", "split", "ungroup"},
	"plugin":       {"list", "logs", "ls"},
	"pr":           nil,
	"preview":      nil,
	"show":         nil,
	"project":      nil,
	"render":       nil,
	"report":       nil,
	"review":       {"cancel", "execute", "list", "ls", "release", "restart", "retry", "skip", "stop", "submit", "trigger"},
	"reviewer":     nil,
	"docker":       {"setup", "status"},
	"routine":      nil,
	"search":       nil,
	"send":         nil,
	"session":      nil,
	"spawn":        nil,
	"status":       nil,
	"subagent":     nil,
	"task":         nil,
	"token":        {"list", "ls"},
	"version":      nil,
	"whoami":       nil,
}

// aoBrowserCommands leaves out chrome, which registers a program with Chrome,
// and batch, whose input could name a screenshot path.
var aoBrowserCommands = []string{
	"act", "check", "click", "console", "dblclick", "devtools", "dialog", "drag", "errors", "fill", "fill-secret", "focus",
	"frame", "get", "highlight", "hover", "login", "network", "open", "press", "screenshot", "scroll", "scrollintoview",
	"select", "snapshot", "status", "tab", "tabs", "target", "type", "uncheck", "unhighlight", "wait",
}
