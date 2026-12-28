package pluginhost

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const maxKeyBytes = 200

// Allowed refuses an action that is not in the approved list.
func Allowed(uses domain.PluginUses, action string) error {
	if slices.Contains(uses.Actions, action) {
		return nil
	}
	return &CallError{Code: "ACTION_NOT_ALLOWED", Message: fmt.Sprintf("%q is not in uses.actions in %s", action, ManifestFile)}
}

// Storage is what one plugin saved.
type Storage interface {
	Get(ctx context.Context, key string) (json.RawMessage, error)
	Set(ctx context.Context, key string, value json.RawMessage) error
	Delete(ctx context.Context, key string) error
	Keys(ctx context.Context) ([]string, error)
}

// HandleStorage answers the "storage.*" methods.
func HandleStorage(ctx context.Context, storage Storage, method string, params json.RawMessage) (any, error) {
	if method == "storage.keys" {
		return storage.Keys(ctx)
	}
	var call StorageCall
	if err := json.Unmarshal(params, &call); err != nil {
		return nil, &CallError{Code: "INVALID_INPUT", Message: "the storage key must be text"}
	}
	if call.Key == "" || len(call.Key) > maxKeyBytes {
		return nil, &CallError{Code: "INVALID_INPUT", Message: fmt.Sprintf("a storage key must have 1 to %d characters", maxKeyBytes)}
	}
	switch method {
	case "storage.get":
		value, err := storage.Get(ctx, call.Key)
		if value == nil {
			return nil, err
		}
		return value, err
	case "storage.set":
		err := storage.Set(ctx, call.Key, call.Value)
		if errors.Is(err, domain.ErrPluginStorageFull) {
			return nil, &CallError{Code: "STORAGE_FULL", Message: domain.ErrPluginStorageFull.Error()}
		}
		return nil, err
	case "storage.delete":
		return nil, storage.Delete(ctx, call.Key)
	default:
		return nil, &CallError{Code: "UNKNOWN_METHOD", Message: "unknown method " + method}
	}
}

// NotifyInput is the input of the notify action.
type NotifyInput struct {
	WorkerID domain.SessionID `json:"workerId"`
	Title    string           `json:"title"`
	Body     string           `json:"body"`
}

// ReadNotify reads and checks the input of the notify action.
func ReadNotify(input json.RawMessage) (NotifyInput, error) {
	var in NotifyInput
	if err := json.Unmarshal(input, &in); err != nil {
		return in, &CallError{Code: "INVALID_INPUT", Message: "notify needs { workerId, title, body }"}
	}
	in.Title, in.Body = strings.TrimSpace(in.Title), strings.TrimSpace(in.Body)
	switch {
	case in.WorkerID == "":
		return in, &CallError{Code: "INVALID_INPUT", Message: "notify needs a workerId"}
	case in.Title == "" || utf8.RuneCountInString(in.Title) > 200:
		return in, &CallError{Code: "INVALID_INPUT", Message: "notify needs a title of 1 to 200 characters"}
	case utf8.RuneCountInString(in.Body) > 2000:
		return in, &CallError{Code: "INVALID_INPUT", Message: "the notify body can have at most 2000 characters"}
	}
	return in, nil
}
