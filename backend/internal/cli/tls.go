package cli

import (
	"crypto/tls"
	"net/http"
	"os"
	"strconv"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const envTLSSkipVerify = "AO_TLS_SKIP_VERIFY"

// applyTLSSkipVerify turns certificate checks off for every client built on the
// default transport, for offline networks whose servers use a private authority.
func applyTLSSkipVerify() error {
	raw := os.Getenv(envTLSSkipVerify)
	if raw == "" {
		return nil
	}
	skip, err := strconv.ParseBool(raw)
	if err != nil {
		return usageError{errors.Errorf("invalid %s %q: use true or false", envTLSSkipVerify, raw)}
	}
	transport, ok := http.DefaultTransport.(*http.Transport)
	if !skip || !ok {
		return nil
	}
	if transport.TLSClientConfig == nil {
		transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	}
	transport.TLSClientConfig.InsecureSkipVerify = true //nolint:gosec // the user turned the check off
	return nil
}
