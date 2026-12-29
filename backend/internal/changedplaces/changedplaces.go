// Package changedplaces reads where on disk a finished agent tool call may have
// changed something, so a worker that leaves its own copy can be noticed.
package changedplaces

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const maxPlaces = 16

var readOnlyCommands = words(`[ [[ : alias ao awk basename bat break cat cmp column comm continue curl cut date df diff dirname du echo egrep env exit
	export false fd fgrep file fold gh glab grep head hexdump history jq kill less local ls lsof md5sum more nl od pgrep pkill printenv printf ps pwd read
	readlink realpath return rg set sha256sum shasum shift sleep sort source stat tail test tr tree true type unalias uniq unset wait wc which xxd yq`)

var readOnlyGit = words(`annotate blame branch cat-file check-attr check-ignore cherry config count-objects describe diff fetch for-each-ref grep help log
	ls-files ls-remote ls-tree merge-base name-rev reflog remote rev-list rev-parse shortlog show show-ref status symbolic-ref tag version worktree`)

var pathWriters = words(`chmod chown ln mkdir mv rm rmdir tee touch truncate cp install rsync ditto`)

var lastPathWriters = words(`cp install rsync ditto ln`)

func words(list string) map[string]bool {
	out := map[string]bool{}
	for _, word := range strings.Fields(list) {
		out[word] = true
	}
	return out
}

// FromActivity reads a Chat command or file-change activity's normalized
// detail. Relative paths start at dir unless the detail names its own folder.
func FromActivity(detail []byte, dir string) []string {
	var d struct {
		Command string `json:"command"`
		Cwd     string `json:"cwd"`
		Files   []struct {
			Path    string `json:"path"`
			OldPath string `json:"oldPath"`
		} `json:"files"`
		Locations []struct {
			Path string `json:"path"`
		} `json:"locations"`
	}
	if json.Unmarshal(detail, &d) != nil {
		return nil
	}
	if filepath.IsAbs(d.Cwd) {
		dir = d.Cwd
	}
	if d.Command != "" {
		return FromCommand(d.Command, dir)
	}
	var out collector
	for _, file := range d.Files {
		out.add(dir, file.Path)
		out.add(dir, file.OldPath)
	}
	if len(d.Files) == 0 {
		for _, location := range d.Locations {
			out.add(dir, location.Path)
		}
	}
	return out.places
}

// FromCommand returns the absolute folders and files a shell command may have
// changed: the folder each command ran in, or the paths it names when it writes
// only there. Commands that only read are left out, and so is any place that
// depends on a value the shell alone knows.
func FromCommand(command, dir string) []string {
	file, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(command), "")
	if err != nil {
		return nil
	}
	home, _ := os.UserHomeDir()
	r := reader{dir: dir, home: home, vars: map[string]string{"HOME": home, "PWD": dir}}
	syntax.Walk(file, func(node syntax.Node) bool {
		switch n := node.(type) {
		case *syntax.FuncDecl:
			return false
		case *syntax.Stmt:
			if call, ok := n.Cmd.(*syntax.CallExpr); ok {
				r.call(call)
			}
			for _, redirect := range n.Redirs {
				switch redirect.Op {
				case syntax.RdrOut, syntax.AppOut, syntax.ClbOut, syntax.RdrAll, syntax.AppAll:
					if target, ok := r.text(redirect.Word); ok && !strings.HasPrefix(target, "/dev/") {
						r.out.add(r.dir, target)
					}
				}
			}
		}
		return true
	})
	return r.out.places
}

type reader struct {
	dir, home string
	vars      map[string]string
	out       collector
}

func (r *reader) call(call *syntax.CallExpr) {
	if len(call.Args) == 0 {
		for _, assign := range call.Assigns {
			if assign.Name == nil || assign.Value == nil {
				continue
			}
			value, ok := r.text(assign.Value)
			if !ok {
				delete(r.vars, assign.Name.Value)
				continue
			}
			r.vars[assign.Name.Value] = value
		}
		return
	}
	args := make([]string, 0, len(call.Args))
	for _, word := range call.Args {
		text, ok := r.text(word)
		if !ok {
			text = ""
		}
		args = append(args, text)
	}
	for len(args) > 1 && slices.Contains([]string{"command", "sudo", "nohup", "time"}, args[0]) {
		args = args[1:]
	}
	name, rest := filepath.Base(args[0]), args[1:]
	switch {
	case name == "cd" || name == "pushd":
		r.enter(rest)
	case name == "popd":
		r.dir = ""
	case name == "git":
		r.git(rest)
	case name == "find" && !slices.ContainsFunc(rest, func(arg string) bool { return arg == "-delete" || strings.HasPrefix(arg, "-exec") }):
	case name == "sed" && !slices.ContainsFunc(rest, func(arg string) bool { return strings.HasPrefix(arg, "-i") || arg == "--in-place" }):
	case readOnlyCommands[name]:
	case name == "sed":
		r.paths(rest)
	case pathWriters[name]:
		if lastPathWriters[name] && len(rest) > 1 {
			rest = rest[len(rest)-1:]
		}
		r.paths(rest)
	default:
		r.out.add(r.folderFlag(rest, "-C", "--prefix", "--cwd", "--dir", "--directory"), ".")
	}
}

func (r *reader) enter(args []string) {
	for len(args) > 0 && (args[0] == "--" || args[0] == "-P" || args[0] == "-L") {
		args = args[1:]
	}
	switch {
	case len(args) == 0:
		r.dir = r.home
	case args[0] == "" || args[0] == "-":
		r.dir = ""
	default:
		r.dir = join(r.dir, args[0])
	}
	r.vars["PWD"] = r.dir
}

func (r *reader) git(args []string) {
	dir := r.dir
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		if (args[0] == "-C" || args[0] == "-c") && len(args) > 1 {
			if args[0] == "-C" {
				dir = join(dir, args[1])
			}
			args = args[1:]
		}
		args = args[1:]
	}
	if len(args) > 0 && !readOnlyGit[args[0]] {
		r.out.add(dir, ".")
	}
}

func (r *reader) folderFlag(args []string, flags ...string) string {
	for i, arg := range args {
		name, value, joined := strings.Cut(arg, "=")
		if !slices.Contains(flags, name) {
			continue
		}
		if joined {
			return join(r.dir, value)
		}
		if i+1 < len(args) {
			return join(r.dir, args[i+1])
		}
	}
	return r.dir
}

func (r *reader) paths(args []string) {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			r.out.add(r.dir, arg)
		}
	}
}

func (r *reader) text(word *syntax.Word) (string, bool) {
	if word == nil {
		return "", false
	}
	var out strings.Builder
	if !r.parts(&out, word.Parts) {
		return "", false
	}
	text := out.String()
	if lit, ok := word.Parts[0].(*syntax.Lit); ok && (lit.Value == "~" || strings.HasPrefix(lit.Value, "~/")) {
		text = r.home + text[1:]
	}
	return text, true
}

func (r *reader) parts(out *strings.Builder, parts []syntax.WordPart) bool {
	for _, part := range parts {
		switch p := part.(type) {
		case *syntax.Lit:
			for i := 0; i < len(p.Value); i++ {
				if p.Value[i] == '\\' && i+1 < len(p.Value) {
					i++
				}
				out.WriteByte(p.Value[i])
			}
		case *syntax.SglQuoted:
			out.WriteString(p.Value)
		case *syntax.DblQuoted:
			if !r.parts(out, p.Parts) {
				return false
			}
		case *syntax.ParamExp:
			if p.Param == nil || p.Excl || p.Length || p.Width || p.Index != nil || p.Slice != nil || p.Repl != nil || p.Exp != nil {
				return false
			}
			value, known := r.vars[p.Param.Value]
			if !known || value == "" {
				return false
			}
			out.WriteString(value)
		default:
			return false
		}
	}
	return true
}

func join(dir, path string) string {
	switch {
	case path == "":
		return ""
	case filepath.IsAbs(path):
		return path
	case dir == "":
		return ""
	}
	return strings.TrimRight(dir, "/") + "/" + path
}

type collector struct{ places []string }

func (c *collector) add(dir, path string) {
	place := join(dir, path)
	if path == "." {
		place = dir
	}
	if filepath.IsAbs(place) && len(c.places) < maxPlaces && !slices.Contains(c.places, place) {
		c.places = append(c.places, place)
	}
}
