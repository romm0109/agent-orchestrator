package docker

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

const (
	buildNetwork      = "/run/network.sh"
	buildCertificates = "/run/certificates.pem"
	// buildNpmrc is in memory, so that it does not stay in the image.
	buildNpmrc = "/dev/shm/npmrc"

	// networkMounts give one build step the addresses and certificates of this
	// computer without keeping them in the image.
	networkMounts = "--mount=type=secret,id=network,target=" + buildNetwork + " --mount=type=secret,id=certificates,target=" + buildCertificates
	useNetwork    = "if [ -r " + buildNetwork + " ]; then . " + buildNetwork + "; fi\n"
)

// npmTokenEnv holds the token for NPM_CONFIG_REGISTRY.
const npmTokenEnv = "AO_NPM_TOKEN" //nolint:gosec // variable name, not a credential

// networkEnv says where this computer gets packages and how it reaches them.
var networkEnv = []string{
	"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "no_proxy", "all_proxy",
	"NPM_CONFIG_REGISTRY", "npm_config_registry", "NPM_CONFIG_STRICT_SSL", "npm_config_strict_ssl",
	"NPM_CONFIG_REPLACE_REGISTRY_HOST", npmTokenEnv, "YARN_REGISTRY", "YARN_NPM_REGISTRY_SERVER", "YARN_NPM_AUTH_TOKEN", "COREPACK_NPM_REGISTRY",
	"PIP_INDEX_URL", "PIP_EXTRA_INDEX_URL", "PIP_TRUSTED_HOST", "UV_INDEX_URL", "UV_DEFAULT_INDEX", "UV_INSECURE_HOST",
	"GOPROXY", "GOPRIVATE", "GONOPROXY", "GOSUMDB", "GONOSUMDB",
	"NODE_TLS_REJECT_UNAUTHORIZED", "GIT_SSL_NO_VERIFY",
}

var certificateEnv = []string{
	"SSL_CERT_FILE", "CURL_CA_BUNDLE", "GIT_SSL_CAINFO", "NODE_EXTRA_CA_CERTS", "REQUESTS_CA_BUNDLE", "PIP_CERT", "CARGO_HTTP_CAINFO",
}

// trustedCertificates are where Linux distributions keep the certificates they trust.
var trustedCertificates = []string{"/etc/ssl/certs/ca-certificates.crt", "/etc/pki/tls/certs/ca-bundle.crt", "/etc/ssl/ca-bundle.pem"}

func (e *Engine) certificatesDir() string { return filepath.Join(e.root(), "certificates") }

func skipsCertificateChecks() bool {
	skip, _ := strconv.ParseBool(strings.TrimSpace(os.Getenv("AO_TLS_SKIP_VERIFY")))
	return skip
}

// syncCertificates copies the certificates this computer trusts, because an
// image knows only the public ones. It returns "" when they are not in a file.
func (e *Engine) syncCertificates() (string, error) {
	var bundle []byte
	for _, path := range append([]string{os.Getenv("SSL_CERT_FILE")}, trustedCertificates...) {
		if path == "" {
			continue
		}
		if data, err := os.ReadFile(path); err == nil && len(data) > 0 {
			bundle = data
			break
		}
	}
	if bundle == nil {
		return "", nil
	}
	if extra := os.Getenv("NODE_EXTRA_CA_CERTS"); extra != "" {
		if data, err := os.ReadFile(extra); err == nil && !strings.Contains(string(bundle), strings.TrimSpace(string(data))) {
			bundle = slices.Concat(bundle, []byte("\n"), data)
		}
	}
	path := filepath.Join(e.certificatesDir(), "certificates.pem")
	return path, writePrivate(path, bundle)
}

// npmTokenSetting makes npm use the registry's token, which stays in the
// variable. It is "" without a token.
func npmTokenSetting() string {
	registry, err := url.Parse(os.Getenv("NPM_CONFIG_REGISTRY"))
	if err != nil || registry.Host == "" || os.Getenv(npmTokenEnv) == "" {
		return ""
	}
	return fmt.Sprintf("//%s%s/:_authToken=${%s}", registry.Host, strings.TrimRight(registry.EscapedPath(), "/"), npmTokenEnv)
}

func (e *Engine) syncNpmrc() (string, error) {
	setting := npmTokenSetting()
	if setting == "" {
		return "", nil
	}
	path := filepath.Join(e.certificatesDir(), "npmrc")
	return path, writePrivate(path, []byte(setting+"\n"))
}

// networkVariables are networkEnv as a container can use them.
func networkVariables() map[string]string {
	values := map[string]string{}
	for _, name := range networkEnv {
		value := os.Getenv(name)
		if value == "" || strings.HasSuffix(strings.ToLower(name), "_proxy") && !strings.EqualFold(name, "no_proxy") && isLoopbackURL(value) {
			continue
		}
		values[name] = value
	}
	if skipsCertificateChecks() {
		for name, value := range map[string]string{"NODE_TLS_REJECT_UNAUTHORIZED": "0", "NPM_CONFIG_STRICT_SSL": "false", "GIT_SSL_NO_VERIFY": "true"} {
			if values[name] == "" {
				values[name] = value
			}
		}
	}
	return values
}

// A container cannot reach a proxy that listens on this computer's loopback only.
func isLoopbackURL(value string) bool {
	if !strings.Contains(value, "://") {
		value = "http://" + value
	}
	address, err := url.Parse(value)
	if err != nil {
		return false
	}
	ip := net.ParseIP(address.Hostname())
	return address.Hostname() == "localhost" || ip != nil && ip.IsLoopback()
}

// companyHosts are the addresses this computer's hosts file adds to DNS. A name
// without a dot could hide one of the project's services, so it stays out.
func companyHosts(file string) []string {
	var entries []string
	for line := range strings.Lines(file) {
		line, _, _ = strings.Cut(line, "#")
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		address, err := netip.ParseAddr(fields[0])
		if err != nil || !address.IsGlobalUnicast() {
			continue
		}
		for _, name := range fields[1:] {
			if strings.Contains(name, ".") {
				entries = append(entries, name+":"+fields[0])
			}
		}
	}
	return entries
}

// networkArgs give a container this computer's package addresses, company hosts and certificates.
func (e *Engine) networkArgs() ([]string, error) {
	var args []string
	for name, value := range networkVariables() {
		// Other users of the computer can read a command line.
		if os.Getenv(name) == value {
			args = append(args, "-e", name)
		} else {
			args = append(args, "-e", name+"="+value)
		}
	}
	hosts, _ := os.ReadFile("/etc/hosts")
	for _, entry := range companyHosts(string(hosts)) {
		args = append(args, "--add-host", entry)
	}
	certificates, err := e.syncCertificates()
	if err != nil {
		return nil, err
	}
	npmrc, err := e.syncNpmrc()
	if err != nil || certificates == "" && npmrc == "" {
		return args, err
	}
	if certificates != "" {
		for _, name := range certificateEnv {
			args = append(args, "-e", name+"="+certificates)
		}
	}
	if npmrc != "" {
		args = append(args, "-e", "NPM_CONFIG_USERCONFIG="+npmrc)
	}
	return append(args, "--mount", "type=bind,source="+e.certificatesDir()+",target="+e.certificatesDir()+",readonly"), nil
}

// build makes image from file, whose steps can use networkMounts.
func (e *Engine) build(ctx context.Context, image, file string, extra ...string) error {
	var script strings.Builder
	export := func(name, value string) {
		fmt.Fprintf(&script, "export %s='%s'\n", name, strings.ReplaceAll(value, "'", `'\''`))
	}
	for name, value := range networkVariables() {
		export(name, value)
	}
	certificates, err := e.syncCertificates()
	if err != nil {
		return err
	}
	args := append([]string{"build", "--tag", image}, extra...)
	if certificates != "" {
		for _, name := range certificateEnv {
			export(name, buildCertificates)
		}
		args = append(args, "--secret", "id=certificates,src="+certificates)
	}
	if npmrc := npmTokenSetting(); npmrc != "" {
		fmt.Fprintf(&script, "echo '%s' > %s\n", npmrc, buildNpmrc)
		export("NPM_CONFIG_USERCONFIG", buildNpmrc)
	}
	if err := os.MkdirAll(e.root(), 0o700); err != nil {
		return errors.Errorf("prepare the build: %w", err)
	}
	folder, err := os.MkdirTemp(e.root(), "build-")
	if err != nil {
		return errors.Errorf("prepare the build: %w", err)
	}
	defer func() { _ = os.RemoveAll(folder) }()
	network := filepath.Join(folder, "network.sh")
	if err := writePrivate(network, []byte(script.String())); err != nil {
		return err
	}
	_, err = e.dockerInput(ctx, []byte(file), append(args, "--secret", "id=network,src="+network, "-")...)
	return err
}

// ensureBuilt builds image unless Docker has it already, also from a package.
func (e *Engine) ensureBuilt(ctx context.Context, image, file string, extra ...string) error {
	defer e.lock(image)()
	if found, err := e.docker(ctx, "images", "-q", image); err != nil || found != "" {
		return err
	}
	e.opts.Log.Info("building a Docker mode image", "image", image)
	return e.build(ctx, image, file, extra...)
}
