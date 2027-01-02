package plugin

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
	"github.com/aoagents/agent-orchestrator/backend/internal/pluginhost"
)

const (
	renderTimeout = 15 * time.Second
	// actWait is how long the app waits for a click's result. The plugin keeps
	// working after it and redraws when it is done.
	actWait = 10 * time.Second
	// maxPartBytes caps one drawn part.
	maxPartBytes = 1 << 20
)

// UI is what one running plugin adds to the screen.
type UI struct {
	ID     domain.PluginID
	Name   string
	Record domain.PluginRecord
	Parts  []domain.PluginUIPart
	// Screen is the code for the app's window, "" without any, and Hash names
	// the folder it is from.
	Screen string
	Hash   string
}

// ListUI returns the parts of every running plugin.
func (s *Service) ListUI() []UI {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []UI{}
	for id, inst := range s.running {
		if inst.process != nil && (len(inst.parts) > 0 || inst.folder.Manifest.Screen != "") {
			out = append(out, UI{
				ID: id, Name: inst.folder.Manifest.Name, Record: inst.rec, Parts: inst.parts,
				Screen: inst.folder.Manifest.Screen, Hash: inst.folder.Hash,
			})
		}
	}
	slices.SortFunc(out, func(a, b UI) int { return strings.Compare(string(a.ID), string(b.ID)) })
	return out
}

func (s *Service) handleUI(inst *instance, method string, params json.RawMessage) (any, error) {
	switch method {
	case "ui.parts":
		parts, err := pluginhost.ReadParts(inst.rec.ApprovedUses, params)
		if err != nil {
			return nil, err
		}
		s.mu.Lock()
		inst.parts = parts
		s.mu.Unlock()
		s.changed(domain.PluginChange{Plugin: inst.rec.ID})
		return nil, nil
	case "ui.changed":
		var in struct {
			Parts []string `json:"parts"`
		}
		if err := json.Unmarshal(params, &in); err != nil {
			return nil, errors.Errorf("read changed parts: %w", err)
		}
		s.changed(domain.PluginChange{Plugin: inst.rec.ID, Redraw: true, Parts: in.Parts})
		return nil, nil
	default:
		return nil, &pluginhost.CallError{Code: "UNKNOWN_METHOD", Message: "unknown method " + method}
	}
}

// visible reports whether the plugin is on for the project a part is shown in.
func visible(rec domain.PluginRecord, at domain.PluginUIContext) bool {
	return (at.ProjectID == "" && at.WorkerID == "") || rec.OnFor(at.ProjectID)
}

func (s *Service) record(id domain.PluginID) (domain.PluginRecord, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst := s.running[id]
	if inst == nil {
		return domain.PluginRecord{}, apierr.Conflict("PLUGIN_NOT_RUNNING", "This plugin is not running", nil)
	}
	return inst.rec, nil
}

// RenderUI draws copies of a plugin's parts. Results are in request order, and
// a copy in a project the plugin is not on for draws nothing.
func (s *Service) RenderUI(ctx context.Context, id domain.PluginID, requests []pluginhost.UIRequest) ([]pluginhost.UIResult, error) {
	rec, err := s.record(id)
	if err != nil {
		return nil, err
	}
	results := make([]pluginhost.UIResult, len(requests))
	var asked []pluginhost.UIRequest
	var at []int
	for i, request := range requests {
		if visible(rec, request.Context) {
			asked, at = append(asked, request), append(at, i)
		}
	}
	if len(asked) == 0 {
		return results, nil
	}
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	var out pluginhost.UIResults
	if err := s.Call(ctx, id, "ui.render", map[string]any{"requests": asked}, &out); err != nil {
		return nil, uiError(err)
	}
	if len(out.Results) != len(asked) {
		return nil, apierr.Conflict("PLUGIN_FAILED", "The plugin gave no usable answer", nil)
	}
	for i, result := range out.Results {
		if len(result.Node) > maxPartBytes {
			result = pluginhost.UIResult{Error: fmt.Sprintf("it is larger than %d MB", maxPartBytes>>20)}
		}
		results[at[i]] = result
	}
	return results, nil
}

// ActUI passes the user's click or input to the plugin. It reports whether the
// plugin is still working on it.
func (s *Service) ActUI(ctx context.Context, id domain.PluginID, action pluginhost.UIAction) (bool, error) {
	rec, err := s.record(id)
	if err != nil {
		return false, err
	}
	if !visible(rec, action.Context) {
		return false, apierr.Conflict("PLUGIN_NOT_ON_FOR_PROJECT", "This plugin is not on for this project", nil)
	}
	defer s.countClick(id)()
	waitCtx, cancel := context.WithTimeout(ctx, actWait)
	defer cancel()
	err = s.Call(waitCtx, id, "ui.act", action, nil)
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return true, nil
	}
	return false, uiError(err)
}

// countClick lets the plugin start one worker for the click it is handling.
func (s *Service) countClick(id domain.PluginID) (end func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	inst := s.running[id]
	if inst == nil {
		return func() {}
	}
	inst.clicks++
	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		inst.clicks = max(0, inst.clicks-1)
	}
}

func uiError(err error) error {
	var failed *pluginhost.CallError
	switch {
	case errors.As(err, &failed):
		return apierr.Conflict("PLUGIN_FAILED", cmp.Or(failed.Message, "The plugin failed"), nil)
	case errors.Is(err, pluginhost.ErrExited):
		return apierr.Conflict("PLUGIN_NOT_RUNNING", "This plugin is not running", nil)
	case errors.Is(err, context.DeadlineExceeded):
		return apierr.Conflict("PLUGIN_FAILED", "The plugin did not answer in time", nil)
	}
	return err
}

// ScreenFile returns a file of the approved code that is running, so an edit
// the user did not approve never reaches the app's window.
func (s *Service) ScreenFile(id domain.PluginID, hash, name string) (data []byte, contentType string, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if inst := s.running[id]; inst != nil && inst.folder.Hash == hash {
		if data, contentType, ok := inst.folder.ScreenFile(name); ok {
			return data, contentType, nil
		}
	}
	return nil, "", apierr.NotFound("PLUGIN_FILE_NOT_FOUND", "This plugin has no such file")
}

// UIPage returns the HTML of a web part.
func (s *Service) UIPage(ctx context.Context, id domain.PluginID, page string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, renderTimeout)
	defer cancel()
	var out struct {
		HTML *string `json:"html"`
	}
	if err := s.Call(ctx, id, "ui.page", map[string]any{"page": page}, &out); err != nil {
		return "", uiError(err)
	}
	if out.HTML == nil {
		return "", apierr.NotFound("PLUGIN_PAGE_NOT_FOUND", "This page is no longer there")
	}
	return *out.HTML, nil
}

// SubscribeChanges sends what the desktop app must read again. The channel
// closes if the subscriber falls behind; it must then read everything again.
func (s *Service) SubscribeChanges() (<-chan domain.PluginChange, func()) {
	changes := make(chan domain.PluginChange, 256)
	s.changesMu.Lock()
	defer s.changesMu.Unlock()
	s.subscribers[changes] = struct{}{}
	return changes, func() {
		s.changesMu.Lock()
		defer s.changesMu.Unlock()
		delete(s.subscribers, changes)
	}
}

func (s *Service) changed(change domain.PluginChange) {
	s.changesMu.Lock()
	defer s.changesMu.Unlock()
	for subscriber := range s.subscribers {
		select {
		case subscriber <- change:
		default:
			delete(s.subscribers, subscriber)
			close(subscriber)
		}
	}
}
