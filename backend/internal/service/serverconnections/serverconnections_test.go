package serverconnections

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
)

func TestSavedSecretsStayWithTheirServer(t *testing.T) {
	var requests atomic.Int32
	serve := func() *httptest.Server {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			requests.Add(1)
			_, _ = w.Write([]byte(`{"name":"Dana","email":"dana@example.com","data":[{"id":"small"}]}`))
		}))
		t.Cleanup(server.Close)
		return server
	}
	saved, other := serve(), serve()
	t.Setenv(gitlabHost, saved.URL)
	t.Setenv(gitlabToken, "token")
	t.Setenv(aiAddress, saved.URL+"/v1")
	t.Setenv(aiKey, "key")
	path := filepath.Join(t.TempDir(), "connections.json")
	restarts := 0
	service := New(path, func() string { return "" }, func() { restarts++ })

	check, err := service.Save(context.Background(), Input{GitLabAddress: other.URL, AIAddress: other.URL})
	if err != nil || check.GitLabProblem != ProblemKeyNeeded || check.AIProblem != ProblemKeyNeeded || requests.Load() != 0 || restarts != 0 {
		t.Fatalf("another server: check %+v, err %v, requests %d, restarts %d", check, err, requests.Load(), restarts)
	}

	check, err = service.Save(context.Background(), Input{GitLabAddress: saved.URL, AIAddress: saved.URL})
	if err != nil || check.GitLabProblem != "" || check.AIProblem != "" || restarts != 1 {
		t.Fatalf("the saved server: check %+v, err %v, restarts %d", check, err, restarts)
	}
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]string
	if err := json.Unmarshal(content, &values); err != nil {
		t.Fatal(err)
	}
	if values[gitlabToken] != "token" || values[aiKey] != "key" || values[aiModel] != "small" || values[gitName] != "Dana" {
		t.Fatalf("saved %v", values)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, err %v", info.Mode(), err)
	}
}

func TestSaveRefusesAModelThatCannotUseTools(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var asked struct {
			Model string            `json:"model"`
			Tools []json.RawMessage `json:"tools"`
		}
		_ = json.NewDecoder(r.Body).Decode(&asked)
		if asked.Model == "talks" && len(asked.Tools) > 0 {
			http.Error(w, `{"error":{"message":"No endpoints found that support tool use"}}`, http.StatusNotFound)
			return
		}
		_, _ = w.Write([]byte(`{"name":"Dana","data":[{"id":"says-no-tools","supported_parameters":["temperature"]},{"id":"talks"},{"id":"works","supported_parameters":["tools"]}]}`))
	}))
	t.Cleanup(server.Close)
	for _, name := range []string{gitlabHost, gitlabToken, aiAddress, aiKey} {
		t.Setenv(name, "")
	}
	restarts := 0
	service := New(filepath.Join(t.TempDir(), "connections.json"), func() string { return "" }, func() { restarts++ })
	in := Input{GitLabAddress: server.URL, GitLabToken: "token", AIAddress: server.URL, AIKey: "key"}

	if check := service.Check(context.Background(), in); !slices.Equal(check.Models, []string{"talks", "works"}) {
		t.Fatalf("models %v", check.Models)
	}
	if _, err := service.Save(context.Background(), in); err == nil || restarts != 0 {
		t.Fatalf("no model chosen: err %v, restarts %d", err, restarts)
	}
	in.Model = "talks"
	if check, err := service.Save(context.Background(), in); err != nil || check.AIProblem != ProblemModel || restarts != 0 {
		t.Fatalf("a model without tools: check %+v, err %v, restarts %d", check, err, restarts)
	}
	in.Model = "works"
	if check, err := service.Save(context.Background(), in); err != nil || !check.OK() || restarts != 1 {
		t.Fatalf("a model with tools: check %+v, err %v, restarts %d", check, err, restarts)
	}
}
