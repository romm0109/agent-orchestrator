// Package pluginhost reads, checks and runs user-written plugins. A plugin is a
// folder with a plugin.json and TypeScript or JavaScript files. It runs in its
// own Node process and talks to its host over stdin and stdout.
package pluginhost

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/aoagents/agent-orchestrator/backend/internal/domain"
	"github.com/aoagents/agent-orchestrator/backend/internal/errors"
)

// ManifestFile describes a plugin.
const ManifestFile = "plugin.json"

// APIVersion is the plugin API this version offers.
const APIVersion = 1

const (
	maxFolderBytes = 20 << 20
	maxFolderFiles = 1000
)

// Manifest is a plugin.json.
type Manifest struct {
	ID            domain.PluginID `json:"id"`
	Name          string          `json:"name"`
	Description   string          `json:"description,omitempty"`
	Version       string          `json:"version"`
	MinAppVersion string          `json:"minAppVersion,omitempty"`
	API           int             `json:"api"`
	Main          string          `json:"main"`
	// Screen is code that runs in the app's own window.
	Screen string            `json:"screen,omitempty"`
	Uses   domain.PluginUses `json:"uses"`
}

// Problem is one thing that stops a plugin from working.
type Problem struct {
	File    string `json:"file,omitempty"`
	Message string `json:"message"`
}

func (p Problem) String() string {
	if p.File == "" {
		return p.Message
	}
	return p.File + ": " + p.Message
}

// File is one file of a plugin.
type File struct {
	Name string
	Data []byte
}

// Folder is a plugin's files as they were at one moment.
type Folder struct {
	Files []File
	// Hash changes when any file is added, removed, renamed or edited.
	Hash     string
	Manifest Manifest
	// Problems are what is wrong with the manifest.
	Problems []Problem
}

func skipped(name string) bool { return name == ".git" || name == ".DS_Store" }

func walk(dir string, visit func(name string, entry fs.DirEntry) error) error {
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return errors.Errorf("open plugin folder: %w", err)
	}
	count := 0
	return filepath.WalkDir(root, func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == root {
			if !entry.IsDir() {
				return errors.Errorf("%s is not a folder", dir)
			}
			return nil
		}
		if skipped(entry.Name()) {
			if entry.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		if !entry.Type().IsRegular() {
			return errors.Errorf("%s is a link or a special file; a plugin can hold only ordinary files", rel)
		}
		count++
		if count > maxFolderFiles {
			return errors.Errorf("the plugin has more than %d files", maxFolderFiles)
		}
		return visit(filepath.ToSlash(rel), entry)
	})
}

// ReadFolder reads a plugin. A bad manifest is reported in Problems.
func ReadFolder(dir string) (Folder, error) {
	var folder Folder
	root, err := os.OpenRoot(dir)
	if err != nil {
		return Folder{}, errors.Errorf("open plugin folder: %w", err)
	}
	defer func() { _ = root.Close() }()
	size := int64(0)
	if err := walk(dir, func(name string, entry fs.DirEntry) error {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if size += info.Size(); size > maxFolderBytes {
			return errors.Errorf("the plugin is larger than %d MB", maxFolderBytes>>20)
		}
		data, err := root.ReadFile(filepath.FromSlash(name))
		if err != nil {
			return err
		}
		folder.Files = append(folder.Files, File{Name: name, Data: data})
		return nil
	}); err != nil {
		return Folder{}, errors.Errorf("read plugin: %w", err)
	}
	slices.SortFunc(folder.Files, func(a, b File) int { return strings.Compare(a.Name, b.Name) })
	hash := sha256.New()
	for _, file := range folder.Files {
		_, _ = fmt.Fprintf(hash, "%d:%s%d:", len(file.Name), file.Name, len(file.Data))
		_, _ = hash.Write(file.Data)
	}
	folder.Hash = hex.EncodeToString(hash.Sum(nil))
	folder.Manifest, folder.Problems = parseManifest(folder)
	return folder, nil
}

// Fingerprint changes when a file in the folder is saved. It reads no contents.
func Fingerprint(dir string) (string, error) {
	var b strings.Builder
	err := walk(dir, func(name string, entry fs.DirEntry) error {
		info, err := entry.Info()
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(&b, "%s|%d|%d\n", name, info.Size(), info.ModTime().UnixNano())
		return err
	})
	return b.String(), err
}

// Write puts the folder's files into dir, which must not exist yet.
func (f Folder) Write(dir string) error {
	if err := os.Mkdir(dir, 0o700); err != nil {
		return errors.Errorf("write plugin: %w", err)
	}
	for _, file := range f.Files {
		target := filepath.Join(dir, filepath.FromSlash(file.Name))
		if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
			return errors.Errorf("write plugin: %w", err)
		}
		if err := os.WriteFile(target, file.Data, 0o600); err != nil {
			return errors.Errorf("write plugin: %w", err)
		}
	}
	return nil
}

// ScreenFile returns a file the app's window may load: the plugin's screen code
// or something beside it. Only a plugin that has screen code has any.
func (f Folder) ScreenFile(name string) (data []byte, contentType string, ok bool) {
	contentType, ok = screenTypes[path.Ext(name)]
	if !ok || f.Manifest.Screen == "" {
		return nil, "", false
	}
	data, ok = f.file(name)
	return data, contentType, ok
}

var screenTypes = map[string]string{
	".js": "text/javascript; charset=utf-8", ".mjs": "text/javascript; charset=utf-8", ".css": "text/css; charset=utf-8", ".json": "application/json",
	".svg": "image/svg+xml", ".png": "image/png", ".jpg": "image/jpeg", ".webp": "image/webp", ".woff2": "font/woff2",
}

func (f Folder) file(name string) ([]byte, bool) {
	i := slices.IndexFunc(f.Files, func(file File) bool { return file.Name == name })
	if i < 0 {
		return nil, false
	}
	return f.Files[i].Data, true
}

var pluginID = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,38}\.[a-z0-9][a-z0-9-]{0,62}$`)

// ValidID reports whether id can name a plugin.
func ValidID(id domain.PluginID) bool { return pluginID.MatchString(string(id)) }

func parseManifest(folder Folder) (Manifest, []Problem) {
	data, ok := folder.file(ManifestFile)
	if !ok {
		return Manifest{}, []Problem{{Message: "the folder has no " + ManifestFile}}
	}
	var problems []Problem
	add := func(format string, args ...any) {
		problems = append(problems, Problem{File: ManifestFile, Message: fmt.Sprintf(format, args...)})
	}
	var m Manifest
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&m); err != nil {
		add("%s", strings.TrimPrefix(err.Error(), "json: "))
		return m, problems
	}
	if !ValidID(m.ID) {
		add("id must be your name, a dot and the plugin's name in small letters, such as \"rom.finish-checks\"")
	}
	if strings.TrimSpace(m.Name) == "" {
		add("name is missing")
	}
	if _, ok := parseVersion(m.Version); !ok {
		add("version must look like \"1.0.0\"")
	}
	if _, ok := parseVersion(m.MinAppVersion); m.MinAppVersion != "" && !ok {
		add("minAppVersion must look like \"1.0.0\"")
	}
	if m.API < 1 {
		add("api is missing; write \"api\": %d", APIVersion)
	}
	if extension := path.Ext(m.Main); !slices.Contains([]string{".ts", ".mts", ".js", ".mjs"}, extension) || strings.HasSuffix(m.Main, ".d.ts") {
		add("main must name a .ts or .js file")
	} else if _, ok := folder.file(m.Main); !ok {
		add("main names %q, which is not in the folder", m.Main)
	}
	if m.Screen != "" {
		if extension := path.Ext(m.Screen); extension != ".js" && extension != ".mjs" {
			add("screen must name a .js file")
		} else if _, ok := folder.file(m.Screen); !ok {
			add("screen names %q, which is not in the folder", m.Screen)
		}
		if !slices.ContainsFunc(m.Uses.UI, func(name string) bool { return slices.Contains(ScreenPlaces, name) }) {
			add("screen code needs at least one of %s in uses.ui", strings.Join(ScreenPlaces, ", "))
		}
	}
	for _, name := range m.Uses.Events {
		if _, ok := Event(name); !ok {
			add("this version of PullCrew has no event %q", name)
		}
	}
	for _, name := range m.Uses.Actions {
		if _, ok := Action(name); !ok {
			add("this version of PullCrew has no action %q", name)
		}
	}
	for _, name := range m.Uses.UI {
		if _, ok := Place(name); !ok {
			add("this version of PullCrew has no place %q", name)
		} else if slices.Contains(ScreenPlaces, name) && m.Screen == "" {
			add("%q needs screen code; name its file in \"screen\"", name)
		}
	}
	return m, problems
}

// NeedsNewerApp says which app the plugin needs, or "" when this one will do.
// appVersion is empty in a development build, which runs every plugin.
func (m Manifest) NeedsNewerApp(appVersion string) string {
	if m.API > APIVersion {
		return fmt.Sprintf("needs plugin API %d; this version of PullCrew has %d", m.API, APIVersion)
	}
	need, ok := parseVersion(m.MinAppVersion)
	have, known := parseVersion(appVersion)
	if ok && known && slices.Compare(have[:], need[:]) < 0 {
		return "needs PullCrew " + m.MinAppVersion + " or newer"
	}
	return ""
}

func parseVersion(text string) ([3]int, bool) {
	var version [3]int
	text, _, _ = strings.Cut(strings.TrimPrefix(text, "v"), "-")
	parts := strings.Split(text, ".")
	if len(parts) != len(version) {
		return version, false
	}
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return version, false
		}
		version[i] = n
	}
	return version, true
}
