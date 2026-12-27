package docker

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/user"
	"strings"
	"time"

	aoprocess "github.com/aoagents/agent-orchestrator/backend/internal/process"
)

// keychainItem is a login that an agent keeps in the macOS Keychain; on Linux
// the same agent reads it from file.
type keychainItem struct {
	service  string
	accounts []string
	// also is a second item that belongs to the same login.
	also    string
	file    string
	convert func(value, also string) []byte
}

const (
	keychainRecord = "keychain:"

	// macOS may ask the user to allow the read.
	keychainAskTimeout = time.Minute
	keychainTimeout    = 5 * time.Second
)

func (c *homeCopy) addKeychain(ctx context.Context, item keychainItem, interactive bool) error {
	timeout := keychainTimeout
	if interactive {
		timeout = keychainAskTimeout
	}
	for _, account := range item.accounts {
		if account == "$USER" {
			account = os.Getenv("USER")
			if current, err := user.Current(); account == "" && err == nil {
				account = current.Username
			}
		}
		// Its attributes hold the time of the last change and can be read without asking.
		attributes, ok := readKeychain(ctx, keychainTimeout, item.service, account)
		if !ok {
			continue
		}
		key, stamp := keychainRecord+item.service+"/"+item.file, digest(string(attributes), c.record.Files[item.file])
		if _, err := c.target.Lstat(item.file); err == nil && c.record.Files[key] == stamp {
			return nil
		}
		value, ok := readKeychain(ctx, timeout, item.service, account, "-w")
		if !ok {
			continue
		}
		data := decodeKeychain(value)
		if item.convert != nil {
			also := []byte(nil)
			if item.also != "" {
				also, _ = readKeychain(ctx, timeout, item.also, account, "-w")
			}
			data = item.convert(string(data), string(decodeKeychain(also)))
		}
		if len(data) == 0 {
			continue
		}
		if strings.HasSuffix(item.file, ".env") {
			name, _, _ := bytes.Cut(data, []byte("="))
			if current, err := c.target.ReadFile(item.file); err == nil && c.record.Files[item.file] != "" {
				if bytes.Contains(append([]byte("\n"), current...), append(append([]byte("\n"), name...), '=')) {
					data = current
				} else {
					data = append(append(bytes.TrimSpace(current), '\n'), data...)
				}
			}
		}
		if err := writeInside(c.target, item.file, data, 0o600); err != nil {
			return err
		}
		c.record.Files[key] = stamp
		return nil
	}
	return nil
}

func readKeychain(ctx context.Context, timeout time.Duration, service, account string, extra ...string) ([]byte, bool) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	args := append([]string{"find-generic-password", "-s", service, "-a", account}, extra...)
	out, err := aoprocess.CommandContext(ctx, "/usr/bin/security", args...).Output()
	return bytes.TrimSpace(out), err == nil && len(bytes.TrimSpace(out)) > 0
}

// decodeKeychain undoes the forms in which `security` and go-keyring show a value.
func decodeKeychain(value []byte) []byte {
	if encoded, ok := bytes.CutPrefix(value, []byte("go-keyring-base64:")); ok {
		if decoded, err := base64.StdEncoding.DecodeString(string(encoded)); err == nil {
			return decoded
		}
	}
	if encoded, ok := bytes.CutPrefix(value, []byte("go-keyring-encoded:")); ok {
		value = encoded
	}
	if decoded, err := hex.DecodeString(string(value)); err == nil && bytes.ContainsAny(decoded, "{\n") {
		return decoded
	}
	return value
}

func jsonDocument(value any) []byte {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	return data
}

func cursorLogin(access, refresh string) []byte {
	return jsonDocument(map[string]string{"accessToken": access, "refreshToken": refresh})
}

func museLogin(value, _ string) []byte {
	var saved struct {
		APIKey string `json:"api_key"`
	}
	if json.Unmarshal([]byte(value), &saved) != nil || saved.APIKey == "" {
		return nil
	}
	return jsonDocument(map[string]any{"providers": map[string]any{"meta": map[string]string{"mechanism": "api_key", "api_key": saved.APIKey}}})
}

func geminiKey(value, _ string) []byte {
	var saved struct {
		Token struct {
			AccessToken string `json:"accessToken"`
		} `json:"token"`
	}
	if json.Unmarshal([]byte(value), &saved) != nil || strings.ContainsAny(saved.Token.AccessToken, "\r\n") || saved.Token.AccessToken == "" {
		return nil
	}
	return []byte("GEMINI_API_KEY=" + saved.Token.AccessToken + "\n")
}

func vibeKey(value, _ string) []byte {
	if strings.ContainsAny(value, "\r\n") {
		return nil
	}
	return []byte("MISTRAL_API_KEY=" + value + "\n")
}
