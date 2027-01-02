package pluginhost

import (
	"encoding/json"
	"fmt"
	"slices"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
)

// PlaceSpec is one entry a plugin can list in uses.ui: a named place, or one of
// the other surfaces (a page, a panel, a settings section, next to any element,
// a floating box), which have no positions.
type PlaceSpec struct {
	Name string `json:"name"`
	// Positions a part can take there. The first is the default.
	Positions []string `json:"positions"`
	// Sample is where `ao plugin test` pretends the part is.
	Sample domain.PluginUIContext `json:"-"`
}

// maxSelectorBytes caps a CSS selector the app looks for on every change.
const maxSelectorBytes = 1000

const (
	before      = "before"
	insideStart = "inside-start"
	insideEnd   = "inside-end"
	after       = "after"
)

var (
	sampleProjectSpot = domain.PluginUIContext{ProjectID: "sample"}
	sampleWorkerSpot  = domain.PluginUIContext{ProjectID: "sample", WorkerID: "sample-1", WorkerName: "Sample worker"}
)

func sampleOf(change func(*domain.PluginUIContext)) domain.PluginUIContext {
	sample := sampleWorkerSpot
	change(&sample)
	return sample
}

// Places are the surfaces and named places of the desktop app. The renderer
// must mount each one: plugin-places.test.ts fails when one is missing.
var Places = []PlaceSpec{
	{Name: "page", Positions: []string{}},
	{Name: "panel", Positions: []string{}, Sample: sampleWorkerSpot},
	{Name: "settings", Positions: []string{}},
	{Name: "anywhere", Positions: []string{}, Sample: sampleWorkerSpot},
	{Name: "floating", Positions: []string{}},
	{Name: "sidebar.nav", Positions: []string{insideEnd}},
	{Name: "sidebar.footer", Positions: []string{insideStart}},
	{Name: "sidebar.project", Positions: []string{insideEnd}, Sample: sampleProjectSpot},
	{Name: "sidebar.worker", Positions: []string{insideEnd}, Sample: sampleWorkerSpot},
	{Name: "page.header", Positions: []string{insideEnd, insideStart}, Sample: domain.PluginUIContext{ProjectID: "sample", Page: "board"}},
	{Name: "board.column", Positions: []string{insideStart, insideEnd}, Sample: domain.PluginUIContext{ProjectID: "sample", Column: "building"}},
	{Name: "board.card", Positions: []string{insideEnd}, Sample: sampleWorkerSpot},
	{Name: "worker.header", Positions: []string{insideEnd, insideStart}, Sample: sampleWorkerSpot},
	{Name: "worker.panel", Positions: []string{insideEnd, insideStart}, Sample: sampleWorkerSpot},
	{Name: "worker.pr", Positions: []string{insideEnd, insideStart}, Sample: sampleOf(func(c *domain.PluginUIContext) {
		c.PRURL, c.PRNumber = "https://github.com/sample/sample/pull/1", 1
	})},
	{Name: "chat.message", Positions: []string{after, before}, Sample: sampleOf(func(c *domain.PluginUIContext) {
		c.MessageID, c.MessageRole = "sample-message", "agent"
	})},
	{Name: "chat.composer", Positions: []string{before, insideEnd}, Sample: sampleWorkerSpot},
	{Name: "settings.page", Positions: []string{insideEnd, insideStart}, Sample: domain.PluginUIContext{Page: "general"}},
	{Name: PlaceLook, Positions: []string{}},
	{Name: "replace.board", Positions: []string{}},
	{Name: "replace.chat.message", Positions: []string{}},
}

// PlaceLook is changing how the app looks with CSS.
const PlaceLook = "look"

// ScreenPlaces are used only from screen code, which runs in the app's window.
var ScreenPlaces = []string{PlaceLook, "replace.board", "replace.chat.message"}

// Place returns a place's spec.
func Place(name string) (PlaceSpec, bool) {
	i := slices.IndexFunc(Places, func(p PlaceSpec) bool { return p.Name == name })
	if i < 0 {
		return PlaceSpec{}, false
	}
	return Places[i], true
}

// ReadParts reads what a plugin adds to the screen and refuses anything the
// user did not approve.
func ReadParts(uses domain.PluginUses, params json.RawMessage) ([]domain.PluginUIPart, error) {
	var in struct {
		Parts []domain.PluginUIPart `json:"parts"`
	}
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, &CallError{Code: "INVALID_INPUT", Message: "the plugin's parts could not be read"}
	}
	for _, part := range in.Parts {
		name := part.Kind
		if part.Kind == "place" {
			name = part.Near
		}
		if _, known := Place(name); !known || !slices.Contains(uses.UI, name) {
			return nil, &CallError{Code: "PLACE_NOT_ALLOWED", Message: fmt.Sprintf("%q is not in uses.ui in %s", name, ManifestFile)}
		}
		if (part.Kind == "anywhere") != (part.Selector != "") || len(part.Selector) > maxSelectorBytes {
			return nil, &CallError{Code: "INVALID_INPUT", Message: fmt.Sprintf("part %q needs a selector of at most %d characters", part.ID, maxSelectorBytes)}
		}
	}
	return in.Parts, nil
}

// SampleContext is where `ao plugin test` draws a part.
func SampleContext(part domain.PluginUIPart) domain.PluginUIContext {
	name := part.Kind
	if part.Kind == "place" {
		name = part.Near
	}
	place, _ := Place(name)
	return place.Sample
}

// UIRequest asks a plugin to draw one copy of a part.
type UIRequest struct {
	Part    string                 `json:"part"`
	Context domain.PluginUIContext `json:"context"`
}

// UIResult is one drawn part. A null node draws nothing.
type UIResult struct {
	Node  json.RawMessage `json:"node,omitempty"`
	Error string          `json:"error,omitempty"`
}

// UIResults is the answer to "ui.render".
type UIResults struct {
	Results []UIResult `json:"results"`
}

// UIAction is the user using a control in a part.
type UIAction struct {
	UIRequest
	Call  int64           `json:"call"`
	Value json.RawMessage `json:"value,omitempty"`
}
