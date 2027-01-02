// Package serverconnections keeps the GitLab and AI connections of a PullCrew
// server. Its start script reads them, so a change restarts the daemon.
package serverconnections

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
	"github.com/aoagents/agent-orchestrator/backend/internal/httpd/apierr"
)

const (
	checkTimeout  = 15 * time.Second
	modelTimeout  = 30 * time.Second
	maxAnswerSize = 16 << 20

	gitlabHost  = "GITLAB_HOST"
	gitlabToken = "GITLAB_TOKEN"
	aiAddress   = "LITELLM_BASE_URL"
	aiKey       = "LITELLM_API_KEY"
	aiModel     = "LITELLM_MODEL"
	gitName     = "GIT_USER_NAME"
	gitEmail    = "GIT_USER_EMAIL"
	npmRegistry = "NPM_CONFIG_REGISTRY"
	npmToken    = "AO_NPM_TOKEN" //nolint:gosec // variable name, not a credential
	skipTLS     = "AO_TLS_SKIP_VERIFY"
)

// Problem says why a connection does not work.
type Problem string

// The problems a check can find.
const (
	ProblemAddress     Problem = "bad_address"
	ProblemKeyNeeded   Problem = "key_needed"
	ProblemRefused     Problem = "refused"
	ProblemUnreachable Problem = "unreachable"
	ProblemCertificate Problem = "untrusted_certificate"
	ProblemAnswer      Problem = "unexpected_answer"
	ProblemModel       Problem = "model_cannot_work"
)

// Settings are the saved connections, without their secrets.
type Settings struct {
	GitLabAddress         string
	GitLabTokenSaved      bool
	AIAddress             string
	AIKeySaved            bool
	Model                 string
	GitName               string
	GitEmail              string
	NpmRegistry           string
	NpmTokenSaved         bool
	SkipCertificateChecks bool
	Restarting            bool
}

// Input is what the user entered. An empty token or key keeps the saved one.
type Input struct {
	GitLabAddress         string
	GitLabToken           string
	AIAddress             string
	AIKey                 string
	Model                 string
	GitName               string
	GitEmail              string
	NpmRegistry           string
	NpmToken              string
	SkipCertificateChecks bool
}

// Check is what the two servers answered.
type Check struct {
	GitLabProblem Problem
	AIProblem     Problem
	NpmProblem    Problem
	GitName       string
	GitEmail      string
	Models        []string
}

// OK reports whether everything that was entered works.
func (c Check) OK() bool {
	return c.GitLabProblem == "" && c.AIProblem == "" && c.NpmProblem == ""
}

// Service reads, checks and saves the connections.
type Service struct {
	path       string
	model      func() string
	restart    func()
	restarting atomic.Bool
}

// New keeps the connections at path and calls restart after a change. model
// returns the model that OpenCode's config file names now.
func New(path string, model func() string, restart func()) *Service {
	return &Service{path: path, model: model, restart: restart}
}

// Get returns what the daemon started with.
func (s *Service) Get() Settings {
	model := s.model()
	if model == "" {
		model = os.Getenv(aiModel)
	}
	return Settings{
		GitLabAddress:         os.Getenv(gitlabHost),
		GitLabTokenSaved:      os.Getenv(gitlabToken) != "",
		AIAddress:             os.Getenv(aiAddress),
		AIKeySaved:            os.Getenv(aiKey) != "",
		Model:                 model,
		GitName:               os.Getenv(gitName),
		GitEmail:              os.Getenv(gitEmail),
		NpmRegistry:           os.Getenv(npmRegistry),
		NpmTokenSaved:         os.Getenv(npmToken) != "",
		SkipCertificateChecks: skipsChecks(),
		Restarting:            s.restarting.Load(),
	}
}

func skipsChecks() bool {
	skip, _ := strconv.ParseBool(os.Getenv(skipTLS))
	return skip
}

// Check asks both servers whether they accept the token and the key.
func (s *Service) Check(ctx context.Context, in Input) Check {
	in = withSaved(in)
	client, closeIdle := client(in.SkipCertificateChecks)
	defer closeIdle()
	var out Check
	var checks sync.WaitGroup
	checks.Go(func() { out.GitLabProblem, out.GitName, out.GitEmail = checkGitLab(ctx, client, in) })
	checks.Go(func() { out.AIProblem, out.Models = checkAI(ctx, client, in) })
	checks.Go(func() { out.NpmProblem = checkNpm(ctx, client, in) })
	checks.Wait()
	return out
}

// Save checks the connections, writes them and restarts the daemon with them.
func (s *Service) Save(ctx context.Context, in Input) (Check, error) {
	in = withSaved(in)
	check := s.Check(ctx, in)
	if !check.OK() {
		return check, nil
	}
	if in.Model == "" {
		if len(check.Models) != 1 {
			return Check{}, apierr.Invalid("MODEL_NEEDED", "Choose the model that the agents use", nil)
		}
		in.Model = check.Models[0]
	}
	if !modelWorks(ctx, in) {
		check.AIProblem = ProblemModel
		return check, nil
	}
	if in.GitName == "" {
		in.GitName = check.GitName
	}
	if in.GitEmail == "" {
		in.GitEmail = check.GitEmail
	}
	values := map[string]string{
		gitlabHost: in.GitLabAddress, gitlabToken: in.GitLabToken,
		aiAddress: in.AIAddress, aiKey: in.AIKey, aiModel: in.Model,
		gitName: in.GitName, gitEmail: in.GitEmail,
		npmRegistry: in.NpmRegistry, npmToken: in.NpmToken,
		skipTLS: strconv.FormatBool(in.SkipCertificateChecks),
	}
	for name, value := range values {
		if strings.ContainsAny(value, "\x00\r\n") {
			return Check{}, apierr.Invalid("INVALID_VALUE", name+" has a line break", nil)
		}
	}
	if !s.restarting.CompareAndSwap(false, true) {
		return Check{}, apierr.Conflict("SERVER_RESTARTING", "PullCrew is starting again with the last change", nil)
	}
	if err := write(s.path, values); err != nil {
		s.restarting.Store(false)
		return Check{}, err
	}
	s.restart()
	return check, nil
}

func write(path string, values map[string]string) error {
	content, err := json.MarshalIndent(values, "", "  ")
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".connections-*")
	if err != nil {
		return errors.Errorf("save the connections: %w", err)
	}
	defer func() { _ = os.Remove(file.Name()) }()
	_, err = file.Write(append(content, '\n'))
	if err = errors.Join(err, file.Close()); err != nil {
		return errors.Errorf("save the connections: %w", err)
	}
	return os.Rename(file.Name(), path)
}

// withSaved fills in a saved secret only for the address it was saved for, so
// that nobody can have it sent to another server.
func withSaved(in Input) Input {
	for _, value := range []*string{&in.GitLabAddress, &in.GitLabToken, &in.AIAddress, &in.AIKey, &in.Model, &in.GitName, &in.GitEmail, &in.NpmRegistry, &in.NpmToken} {
		*value = strings.TrimSpace(*value)
	}
	if in.GitLabToken == "" && sameServer(in.GitLabAddress, os.Getenv(gitlabHost)) {
		in.GitLabToken = os.Getenv(gitlabToken)
	}
	if in.AIKey == "" && sameServer(in.AIAddress, os.Getenv(aiAddress)) {
		in.AIKey = os.Getenv(aiKey)
	}
	if in.NpmToken == "" && sameServer(in.NpmRegistry, os.Getenv(npmRegistry)) {
		in.NpmToken = os.Getenv(npmToken)
	}
	return in
}

func sameServer(a, b string) bool {
	left, leftOK := parse(a)
	right, rightOK := parse(b)
	return leftOK && rightOK && left.Scheme == right.Scheme && strings.EqualFold(left.Host, right.Host)
}

func parse(address string) (*url.URL, bool) {
	if !strings.Contains(address, "://") {
		address = "https://" + address
	}
	parsed, err := url.Parse(address)
	if err != nil || parsed.Host == "" || parsed.User != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return nil, false
	}
	return parsed, true
}

func client(skipCertificateChecks bool) (*http.Client, func()) {
	transport := &http.Transport{Proxy: http.ProxyFromEnvironment}
	if skipCertificateChecks {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true} //nolint:gosec // the user chose this for a company certificate
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       checkTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, transport.CloseIdleConnections
}

func checkGitLab(ctx context.Context, client *http.Client, in Input) (problem Problem, name, email string) {
	address, ok := parse(in.GitLabAddress)
	if !ok {
		return ProblemAddress, "", ""
	}
	if in.GitLabToken == "" {
		return ProblemKeyNeeded, "", ""
	}
	var user struct {
		Name        string `json:"name"`
		Email       string `json:"email"`
		CommitEmail string `json:"commit_email"`
	}
	problem = ask(ctx, client, address.Scheme+"://"+address.Host+"/api/v4/user", "PRIVATE-TOKEN", in.GitLabToken, &user)
	if problem == "" && user.Name == "" {
		problem = ProblemAnswer
	}
	if user.CommitEmail != "" {
		user.Email = user.CommitEmail
	}
	return problem, user.Name, user.Email
}

func aiRoot(address *url.URL) string {
	return address.Scheme + "://" + address.Host + strings.TrimSuffix(strings.TrimRight(address.Path, "/"), "/v1")
}

// modelWorks asks the model one question as an agent would, with a tool. Only a clear refusal counts against it.
func modelWorks(ctx context.Context, in Input) bool {
	address, ok := parse(in.AIAddress)
	if !ok {
		return false
	}
	body, err := json.Marshal(map[string]any{
		"model":    in.Model,
		"messages": []map[string]string{{"role": "user", "content": "Answer with OK."}},
		"tools": []map[string]any{{"type": "function", "function": map[string]any{
			"name": "read_file", "description": "Read a file", "parameters": map[string]any{
				"type": "object", "properties": map[string]any{"path": map[string]string{"type": "string"}}, "required": []string{"path"},
			},
		}}},
	})
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, modelTimeout)
	defer cancel()
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, aiRoot(address)+"/v1/chat/completions", bytes.NewReader(body))
	if err != nil {
		return false
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+in.AIKey)
	client, closeIdle := client(in.SkipCertificateChecks)
	defer closeIdle()
	client.Timeout = modelTimeout
	response, err := client.Do(request)
	if err != nil {
		return true
	}
	defer func() { _ = response.Body.Close() }()
	return !slices.Contains([]int{http.StatusBadRequest, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity}, response.StatusCode)
}

func checkAI(ctx context.Context, client *http.Client, in Input) (Problem, []string) {
	address, ok := parse(in.AIAddress)
	if !ok {
		return ProblemAddress, nil
	}
	if in.AIKey == "" {
		return ProblemKeyNeeded, nil
	}
	root := aiRoot(address)
	if strings.EqualFold(address.Hostname(), "openrouter.ai") {
		// OpenRouter lists its models for any key.
		var key struct{}
		if problem := ask(ctx, client, root+"/v1/key", "Authorization", "Bearer "+in.AIKey, &key); problem != "" {
			return problem, nil
		}
	}
	var list struct {
		Data []struct {
			ID         string   `json:"id"`
			Parameters []string `json:"supported_parameters"`
		} `json:"data"`
	}
	if problem := ask(ctx, client, root+"/v1/models", "Authorization", "Bearer "+in.AIKey, &list); problem != "" {
		return problem, nil
	}
	models := make([]string, 0, len(list.Data))
	for _, model := range list.Data {
		if model.ID != "" && (len(model.Parameters) == 0 || slices.Contains(model.Parameters, "tools")) {
			models = append(models, model.ID)
		}
	}
	if len(models) == 0 {
		return ProblemAnswer, nil
	}
	return "", models
}

// checkNpm accepts any answer but a refusal, because registries differ in which pages they have.
func checkNpm(ctx context.Context, client *http.Client, in Input) Problem {
	if in.NpmRegistry == "" {
		return ""
	}
	address, ok := parse(in.NpmRegistry)
	if !ok || !strings.Contains(in.NpmRegistry, "://") {
		return ProblemAddress
	}
	authorization := ""
	if in.NpmToken != "" {
		authorization = "Bearer " + in.NpmToken
	}
	var anything json.RawMessage
	problem := ask(ctx, client, strings.TrimRight(address.String(), "/")+"/-/ping", "Authorization", authorization, &anything)
	if problem == ProblemAnswer {
		return ""
	}
	return problem
}

func ask(ctx context.Context, client *http.Client, address, header, secret string, out any) Problem {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return ProblemAddress
	}
	if secret != "" {
		request.Header.Set(header, secret)
	}
	response, err := client.Do(request)
	if err != nil {
		var certificate *tls.CertificateVerificationError
		var unknown x509.UnknownAuthorityError
		if errors.As(err, &certificate) || errors.As(err, &unknown) {
			return ProblemCertificate
		}
		return ProblemUnreachable
	}
	defer func() { _ = response.Body.Close() }()
	switch {
	case response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden:
		return ProblemRefused
	case response.StatusCode != http.StatusOK:
		return ProblemAnswer
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, maxAnswerSize)).Decode(out); err != nil {
		return ProblemAnswer
	}
	return ""
}
