package tools

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"
)

const (
	maxFolders      = 20
	maxReadLines    = 5000
	defaultLines    = 2000
	maxOutputChars  = 100_000
	maxWriteBytes   = 1 << 20
	maxEditBytes    = 4 << 20
	maxSearchBytes  = 2 << 20
	maxListed       = 500
	maxFound        = 200
	maxMatches      = 100
	maxVisited      = 50_000
	maxMatchChars   = 300
	binaryProbeSize = 8 << 10
)

// skippedFolders are never walked by find_files and search_text.
var skippedFolders = []string{".git", "node_modules", ".venv", "venv", "__pycache__", ".nexalware", ".ssh", ".aws", ".gnupg", ".kube", ".docker"}

// secretNames are files that usually hold keys; secretFolders are folders that do.
var (
	secretNames   = regexp.MustCompile(`(?i)^(\.env(\..+)?|.+\.(pem|key|p12|pfx|jks|keystore|kdbx|ppk)|id_(rsa|dsa|ecdsa|ed25519)|\.netrc|\.npmrc|\.pypirc|\.git-credentials|\.htpasswd|credentials(\.json)?|.*secrets?\.(json|ya?ml|toml))$`)
	notSecret     = regexp.MustCompile(`(?i)^\.env\.(example|sample|template|dist)$`)
	secretFolders = []string{".ssh", ".aws", ".gnupg", ".kube", ".docker", ".git"}
)

// folder is one folder an agent may use.
//
// Fields:
//
//	shown: The path the model sees and uses, e.g. /Users/ada/notes.
//	real: The same folder with links followed, which bounds every operation.
type folder struct {
	shown, real string
}

// filesTool is one agent's files tool.
type filesTool struct {
	folders []folder
	secrets []string
}

// buildFiles makes the files tools: reading always, writing when the agent's settings say write.
func buildFiles(settings json.RawMessage, policy Policy) ([]Tool, error) {
	var s struct {
		Folders []string `json:"folders"`
		Write   bool     `json:"write"`
		Secrets []string `json:"secrets"`
	}
	if err := decode(settings, &s); err != nil {
		return nil, err
	}
	if len(s.Folders) == 0 || len(s.Folders) > maxFolders {
		return nil, fmt.Errorf("name 1 to %d folders the agent may use", maxFolders)
	}
	f := &filesTool{}
	home, _ := os.UserHomeDir()
	for _, name := range s.Folders {
		real, err := resolveFolder(name)
		if err != nil {
			return nil, err
		}
		if filepath.Dir(real) == real || (home != "" && sameFolder(real, home)) {
			return nil, fmt.Errorf("%s is too wide; name a folder inside it", name)
		}
		if len(policy.Roots) > 0 && !slices.ContainsFunc(policy.Roots, func(root string) bool { return inside(root, real) }) {
			return nil, fmt.Errorf("%s is outside the folders the owner allows in tools.files.folders", name)
		}
		shown, _ := filepath.Abs(expandHome(name))
		f.folders = append(f.folders, folder{shown: shown, real: real})
	}
	for _, name := range s.Secrets {
		f.secrets = append(f.secrets, filepath.Clean(expandHome(name)))
	}

	where := f.describeFolders()
	tools := []Tool{
		{Name: "read_file", Touches: "files", Run: f.readFile,
			Description: "Reads a text file, a range of lines at a time. " + where,
			Parameters: `{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":4096},` +
				`"start_line":{"type":"integer","minimum":1,"description":"First line to read; 1 when left out."},` +
				`"max_lines":{"type":"integer","minimum":1,"maximum":5000,"description":"How many lines; 2000 when left out."}},` +
				`"required":["path"],"additionalProperties":false}`},
		{Name: "list_folder", Touches: "files", Run: f.listFolder,
			Description: "Lists what is in a folder: names, kinds and sizes. " + where,
			Parameters: `{"type":"object","properties":{"path":{"type":"string","maxLength":4096,"description":"The folder; the first allowed folder when left out."}},` +
				`"additionalProperties":false}`},
		{Name: "find_files", Touches: "files", Run: f.findFiles,
			Description: "Finds files by name, e.g. *.md, or by path with ** for any folders, e.g. src/**/test_*.py. " + where,
			Parameters: `{"type":"object","properties":{"pattern":{"type":"string","minLength":1,"maxLength":512},` +
				`"path":{"type":"string","maxLength":4096,"description":"The folder to look in; every allowed folder when left out."}},` +
				`"required":["pattern"],"additionalProperties":false}`},
		{Name: "search_text", Touches: "files", Run: f.searchText,
			Description: "Finds lines that contain a piece of text in the text files under a folder. " + where,
			Parameters: `{"type":"object","properties":{"text":{"type":"string","minLength":1,"maxLength":512},` +
				`"path":{"type":"string","maxLength":4096,"description":"The folder or file to search; every allowed folder when left out."},` +
				`"file_pattern":{"type":"string","maxLength":512,"description":"Only files whose names match, e.g. *.go."},` +
				`"case_sensitive":{"type":"boolean"}},"required":["text"],"additionalProperties":false}`},
	}
	if s.Write {
		tools = append(tools,
			Tool{Name: "write_file", Touches: "files", Changes: true, AsksFirst: policy.WritesAsk, Run: f.writeFile,
				Description: "Creates a text file or replaces all of its content, making its folders when needed. " + where,
				Parameters: `{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":4096},` +
					`"content":{"type":"string","maxLength":1048576}},"required":["path","content"],"additionalProperties":false}`},
			Tool{Name: "edit_file", Touches: "files", Changes: true, AsksFirst: policy.WritesAsk, Run: f.editFile,
				Description: "Replaces one exact piece of text in a file with new text; the old text must appear exactly once. " + where,
				Parameters: `{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":4096},` +
					`"old_text":{"type":"string","minLength":1,"maxLength":1048576},"new_text":{"type":"string","maxLength":1048576}},` +
					`"required":["path","old_text","new_text"],"additionalProperties":false}`},
			Tool{Name: "make_folder", Touches: "files", Changes: true, AsksFirst: policy.WritesAsk, Run: f.makeFolder,
				Description: "Makes a folder, with any folders above it that are missing. " + where,
				Parameters: `{"type":"object","properties":{"path":{"type":"string","minLength":1,"maxLength":4096}},` +
					`"required":["path"],"additionalProperties":false}`},
		)
	}
	return tools, nil
}

// describeFolders tells the model which folders it may use.
func (f *filesTool) describeFolders() string {
	names := make([]string, len(f.folders))
	for i, d := range f.folders {
		names[i] = d.shown
	}
	return "Allowed folders: " + strings.Join(names, ", ") + ". Paths are inside them, or relative to the first."
}

// place is a path inside an allowed folder.
type place struct {
	folder folder
	rel    string
}

// shown is the path the model sees.
func (p place) shown() string {
	if p.rel == "." {
		return p.folder.shown
	}
	return filepath.Join(p.folder.shown, p.rel)
}

// locate finds the allowed folder a path is in; an empty path is the first folder.
func (f *filesTool) locate(name string) (place, error) {
	name = expandHome(strings.TrimSpace(name))
	if name == "" {
		return place{f.folders[0], "."}, nil
	}
	if !filepath.IsAbs(name) {
		rel := filepath.Clean(name)
		if !filepath.IsLocal(rel) && rel != "." {
			return place{}, errors.New("the path leaves the allowed folders")
		}
		return place{f.folders[0], rel}, nil
	}
	clean := filepath.Clean(name)
	for _, d := range f.folders {
		for _, base := range []string{d.shown, d.real} {
			if rel, err := filepath.Rel(base, clean); err == nil && (rel == "." || filepath.IsLocal(rel)) {
				return place{d, rel}, nil
			}
		}
	}
	return place{}, fmt.Errorf("%s is outside the allowed folders. %s", name, f.describeFolders())
}

// open opens the folder of a place as a root that nothing can leave, links included.
func (p place) open() (*os.Root, error) {
	root, err := os.OpenRoot(p.folder.real)
	if err != nil {
		return nil, fmt.Errorf("the folder %s cannot be opened", p.folder.shown)
	}
	return root, nil
}

// secret reports whether a place is a file that usually holds keys and was not named in secrets.
func (f *filesTool) secret(p place) bool {
	parts := strings.Split(filepath.ToSlash(p.rel), "/")
	looksSecret := secretNames.MatchString(parts[len(parts)-1]) && !notSecret.MatchString(parts[len(parts)-1])
	for _, part := range parts[:len(parts)-1] {
		if slices.Contains(secretFolders, part) {
			looksSecret = true
		}
	}
	if !looksSecret {
		return false
	}
	for _, allowed := range f.secrets {
		if allowed == p.shown() || allowed == filepath.Join(p.folder.real, p.rel) || allowed == p.rel {
			return false
		}
	}
	return true
}

// refuseSecret is the error for a file that usually holds keys.
func refuseSecret(p place) error {
	return fmt.Errorf("%s usually holds keys or passwords, so it is not opened; the developer can allow it by naming it in the files tool's secrets", p.shown())
}

// readFile returns lines of a text file.
func (f *filesTool) readFile(_ context.Context, arguments json.RawMessage) (string, error) {
	var in struct {
		Path      string `json:"path"`
		StartLine int    `json:"start_line"`
		MaxLines  int    `json:"max_lines"`
	}
	_ = json.Unmarshal(arguments, &in)
	p, err := f.locate(in.Path)
	if err != nil {
		return "", err
	}
	if f.secret(p) {
		return "", refuseSecret(p)
	}
	root, err := p.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	file, err := root.Open(p.rel)
	if err != nil {
		return "", plainFileError(p, err)
	}
	defer file.Close()
	if info, err := file.Stat(); err == nil && info.IsDir() {
		return "", fmt.Errorf("%s is a folder; use list_folder", p.shown())
	}
	reader := bufio.NewReader(file)
	if head, _ := reader.Peek(binaryProbeSize); bytes.IndexByte(head, 0) >= 0 || !utf8.Valid(trimPartialRune(head)) {
		return "", fmt.Errorf("%s is not a text file", p.shown())
	}
	start, limit := max(in.StartLine, 1), in.MaxLines
	if limit <= 0 {
		limit = defaultLines
	}
	limit = min(limit, maxReadLines)
	var text strings.Builder
	line, last, more := 0, 0, false
	for {
		content, err := reader.ReadString('\n')
		if content == "" && err != nil {
			break
		}
		line++
		if line < start {
			continue
		}
		if line >= start+limit || text.Len()+len(content) > maxOutputChars {
			more = true
			break
		}
		text.WriteString(content)
		last = line
		if err != nil {
			break
		}
	}
	if line < start && start > 1 {
		return "", fmt.Errorf("%s has only %d lines", p.shown(), line)
	}
	out := map[string]any{"path": p.shown(), "start_line": start, "end_line": last, "text": text.String()}
	if more {
		out["more"] = fmt.Sprintf("the file goes on; read from start_line %d", last+1)
	}
	return result(out)
}

// listFolder lists a folder's entries, folders first.
func (f *filesTool) listFolder(_ context.Context, arguments json.RawMessage) (string, error) {
	var in struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(arguments, &in)
	p, err := f.locate(in.Path)
	if err != nil {
		return "", err
	}
	root, err := p.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	dir, err := root.Open(p.rel)
	if err != nil {
		return "", plainFileError(p, err)
	}
	defer dir.Close()
	entries, err := dir.ReadDir(maxListed + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("%s is not a folder", p.shown())
	}
	type entry struct {
		Name string `json:"name"`
		Kind string `json:"kind"`
		Size int64  `json:"size,omitempty"`
	}
	more := len(entries) > maxListed
	entries = entries[:min(len(entries), maxListed)]
	list := make([]entry, 0, len(entries))
	for _, e := range entries {
		item := entry{Name: e.Name(), Kind: "file"}
		switch {
		case e.IsDir():
			item.Kind = "folder"
		case e.Type()&fs.ModeSymlink != 0:
			item.Kind = "link"
		default:
			if info, err := e.Info(); err == nil {
				item.Size = info.Size()
			}
		}
		list = append(list, item)
	}
	sort.SliceStable(list, func(i, j int) bool {
		if (list[i].Kind == "folder") != (list[j].Kind == "folder") {
			return list[i].Kind == "folder"
		}
		return list[i].Name < list[j].Name
	})
	out := map[string]any{"path": p.shown(), "entries": list}
	if more {
		out["more"] = fmt.Sprintf("only the first %d entries are listed; use find_files to narrow it down", maxListed)
	}
	return result(out)
}

// findFiles finds files whose name or path matches a pattern.
func (f *filesTool) findFiles(ctx context.Context, arguments json.RawMessage) (string, error) {
	var in struct {
		Pattern string `json:"pattern"`
		Path    string `json:"path"`
	}
	_ = json.Unmarshal(arguments, &in)
	match, err := globMatcher(in.Pattern)
	if err != nil {
		return "", err
	}
	places, err := f.startingPoints(in.Path)
	if err != nil {
		return "", err
	}
	var found []string
	more, err := f.walk(ctx, places, func(p place, rel string) bool {
		if match(rel) {
			found = append(found, p.shown())
		}
		return len(found) < maxFound
	})
	if err != nil {
		return "", err
	}
	out := map[string]any{"files": found}
	if more {
		out["more"] = "the search stopped early; use a narrower pattern or folder"
	}
	return result(out)
}

// searchText finds lines that contain a piece of text.
func (f *filesTool) searchText(ctx context.Context, arguments json.RawMessage) (string, error) {
	var in struct {
		Text          string `json:"text"`
		Path          string `json:"path"`
		FilePattern   string `json:"file_pattern"`
		CaseSensitive bool   `json:"case_sensitive"`
	}
	_ = json.Unmarshal(arguments, &in)
	wanted := in.Text
	if !in.CaseSensitive {
		wanted = strings.ToLower(wanted)
	}
	nameMatch := func(string) bool { return true }
	if in.FilePattern != "" {
		m, err := globMatcher(in.FilePattern)
		if err != nil {
			return "", err
		}
		nameMatch = m
	}
	places, err := f.startingPoints(in.Path)
	if err != nil {
		return "", err
	}
	type match struct {
		Path string `json:"path"`
		Line int    `json:"line"`
		Text string `json:"text"`
	}
	var matches []match
	more, err := f.walk(ctx, places, func(p place, rel string) bool {
		if !nameMatch(rel) || f.secret(p) {
			return true
		}
		root, err := p.open()
		if err != nil {
			return true
		}
		defer root.Close()
		info, err := root.Stat(p.rel)
		if err != nil || info.Size() > maxSearchBytes {
			return true
		}
		content, err := root.ReadFile(p.rel)
		if err != nil || bytes.IndexByte(content[:min(len(content), binaryProbeSize)], 0) >= 0 {
			return true
		}
		for i, line := range strings.Split(string(content), "\n") {
			haystack := line
			if !in.CaseSensitive {
				haystack = strings.ToLower(line)
			}
			if strings.Contains(haystack, wanted) {
				matches = append(matches, match{Path: p.shown(), Line: i + 1, Text: clip(strings.TrimSpace(line), maxMatchChars)})
				if len(matches) >= maxMatches {
					return false
				}
			}
		}
		return true
	})
	if err != nil {
		return "", err
	}
	out := map[string]any{"matches": matches}
	if more {
		out["more"] = fmt.Sprintf("the search stopped at %d matches or %d files; narrow it down", maxMatches, maxVisited)
	}
	return result(out)
}

// startingPoints is where a search starts: one path, or every allowed folder.
func (f *filesTool) startingPoints(name string) ([]place, error) {
	if strings.TrimSpace(name) != "" {
		p, err := f.locate(name)
		if err != nil {
			return nil, err
		}
		return []place{p}, nil
	}
	places := make([]place, len(f.folders))
	for i, d := range f.folders {
		places[i] = place{d, "."}
	}
	return places, nil
}

// walk visits the files under each place, skipping folders that hold tools or keys, until visit
// returns false, a limit is reached, or ctx ends; it reports whether it stopped early.
func (f *filesTool) walk(ctx context.Context, places []place, visit func(p place, rel string) bool) (bool, error) {
	visited := 0
	for _, start := range places {
		root, err := start.open()
		if err != nil {
			return false, err
		}
		stopped := false
		err = fs.WalkDir(root.FS(), filepath.ToSlash(start.rel), func(name string, d fs.DirEntry, err error) error {
			if err != nil {
				if name == filepath.ToSlash(start.rel) {
					return err
				}
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if d.IsDir() {
				if name != "." && slices.Contains(skippedFolders, d.Name()) {
					return fs.SkipDir
				}
				return nil
			}
			if !d.Type().IsRegular() {
				return nil
			}
			visited++
			rel := strings.TrimPrefix(name, filepath.ToSlash(start.rel)+"/")
			if start.rel == "." {
				rel = name
			}
			if visited > maxVisited || !visit(place{start.folder, filepath.FromSlash(name)}, rel) {
				stopped = true
				return fs.SkipAll
			}
			return nil
		})
		root.Close()
		if err != nil {
			if ctx.Err() != nil {
				return false, errors.New("the run ended before the search finished")
			}
			return false, plainFileError(start, err)
		}
		if stopped {
			return true, nil
		}
	}
	return false, nil
}

// writeFile creates or replaces a file: the new content is written beside it and then moved into
// place, so the file is never left half written.
func (f *filesTool) writeFile(_ context.Context, arguments json.RawMessage) (string, error) {
	var in struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	_ = json.Unmarshal(arguments, &in)
	p, err := f.writable(in.Path)
	if err != nil {
		return "", err
	}
	if len(in.Content) > maxWriteBytes {
		return "", fmt.Errorf("the content is over %d bytes", maxWriteBytes)
	}
	root, err := p.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	if dir := filepath.Dir(p.rel); dir != "." {
		if err := root.MkdirAll(dir, 0o755); err != nil {
			return "", plainFileError(p, err)
		}
	}
	_, statErr := root.Stat(p.rel)
	if err := replace(root, p, []byte(in.Content)); err != nil {
		return "", err
	}
	return result(map[string]any{"path": p.shown(), "bytes": len(in.Content), "created": errors.Is(statErr, fs.ErrNotExist)})
}

// editFile replaces one exact piece of text in a file.
func (f *filesTool) editFile(_ context.Context, arguments json.RawMessage) (string, error) {
	var in struct {
		Path    string `json:"path"`
		OldText string `json:"old_text"`
		NewText string `json:"new_text"`
	}
	_ = json.Unmarshal(arguments, &in)
	p, err := f.writable(in.Path)
	if err != nil {
		return "", err
	}
	root, err := p.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	info, err := root.Stat(p.rel)
	if err != nil {
		return "", plainFileError(p, err)
	}
	if info.IsDir() || info.Size() > maxEditBytes {
		return "", fmt.Errorf("%s is not a text file of at most %d bytes", p.shown(), maxEditBytes)
	}
	content, err := root.ReadFile(p.rel)
	if err != nil {
		return "", plainFileError(p, err)
	}
	switch n := strings.Count(string(content), in.OldText); n {
	case 0:
		return "", fmt.Errorf("old_text is not in %s; read the file again and copy the text exactly", p.shown())
	case 1:
	default:
		return "", fmt.Errorf("old_text appears %d times in %s; include more of the text around it so it appears once", n, p.shown())
	}
	updated := strings.Replace(string(content), in.OldText, in.NewText, 1)
	if len(updated) > maxEditBytes {
		return "", fmt.Errorf("the file would be over %d bytes", maxEditBytes)
	}
	if err := replace(root, p, []byte(updated)); err != nil {
		return "", err
	}
	return result(map[string]any{"path": p.shown(), "replaced": 1})
}

// makeFolder makes a folder and any missing folders above it.
func (f *filesTool) makeFolder(_ context.Context, arguments json.RawMessage) (string, error) {
	var in struct {
		Path string `json:"path"`
	}
	_ = json.Unmarshal(arguments, &in)
	p, err := f.writable(in.Path)
	if err != nil {
		return "", err
	}
	root, err := p.open()
	if err != nil {
		return "", err
	}
	defer root.Close()
	if err := root.MkdirAll(p.rel, 0o755); err != nil {
		return "", plainFileError(p, err)
	}
	return result(map[string]any{"path": p.shown(), "made": true})
}

// writable locates a path that may be written: inside a folder, not the folder itself, not a secret.
func (f *filesTool) writable(name string) (place, error) {
	p, err := f.locate(name)
	if err != nil {
		return place{}, err
	}
	if p.rel == "." {
		return place{}, errors.New("name a file or folder inside the allowed folder, not the folder itself")
	}
	if f.secret(p) {
		return place{}, refuseSecret(p)
	}
	return p, nil
}

// replace writes content to a temporary file beside the target and renames it over the target,
// keeping the target's permissions.
func replace(root *os.Root, p place, content []byte) error {
	mode := os.FileMode(0o644)
	if info, err := root.Stat(p.rel); err == nil {
		if info.IsDir() {
			return fmt.Errorf("%s is a folder", p.shown())
		}
		mode = info.Mode().Perm()
	}
	suffix := make([]byte, 6)
	_, _ = rand.Read(suffix)
	tmp := filepath.Join(filepath.Dir(p.rel), ".nexalware-"+hex.EncodeToString(suffix)+".tmp")
	file, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return plainFileError(p, err)
	}
	_, err = file.Write(content)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(tmp, p.rel)
	}
	if err != nil {
		_ = root.Remove(tmp)
		return plainFileError(p, err)
	}
	return nil
}

// plainFileError says what went wrong with a file in plain words, without the engine's own paths.
func plainFileError(p place, err error) error {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%s does not exist", p.shown())
	case errors.Is(err, fs.ErrPermission):
		return fmt.Errorf("this computer does not allow access to %s", p.shown())
	case strings.Contains(err.Error(), "escapes") || strings.Contains(err.Error(), "outside"):
		return fmt.Errorf("%s leads outside the allowed folders, so it was not opened", p.shown())
	}
	return fmt.Errorf("%s could not be used", p.shown())
}

// globMatcher matches a slash path against a pattern: by name when the pattern has no slash, by
// path otherwise, where ** stands for any folders.
func globMatcher(pattern string) (func(string) bool, error) {
	pattern = filepath.ToSlash(strings.TrimSpace(pattern))
	if !strings.Contains(pattern, "/") {
		if _, err := path.Match(pattern, ""); err != nil {
			return nil, fmt.Errorf("the pattern %q is not valid", pattern)
		}
		return func(rel string) bool {
			ok, _ := path.Match(pattern, path.Base(rel))
			return ok
		}, nil
	}
	var re strings.Builder
	re.WriteString("^")
	for i := 0; i < len(pattern); i++ {
		switch c := pattern[i]; {
		case strings.HasPrefix(pattern[i:], "**/"):
			re.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(pattern[i:], "**"):
			re.WriteString(".*")
			i++
		case c == '*':
			re.WriteString("[^/]*")
		case c == '?':
			re.WriteString("[^/]")
		default:
			re.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	re.WriteString("$")
	compiled, err := regexp.Compile(re.String())
	if err != nil {
		return nil, fmt.Errorf("the pattern %q is not valid", pattern)
	}
	return compiled.MatchString, nil
}

// expandHome replaces a leading ~ with the home folder.
func expandHome(name string) string {
	if name == "~" || strings.HasPrefix(name, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, name[1:])
		}
	}
	return name
}

// inside reports whether path is base or a folder under it.
func inside(base, target string) bool {
	rel, err := filepath.Rel(base, target)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// sameFolder reports whether two folders are the same once links are followed.
func sameFolder(a, b string) bool {
	rb, err := filepath.EvalSymlinks(b)
	return err == nil && filepath.Clean(a) == filepath.Clean(rb)
}

// clip shortens text to at most n characters.
func clip(text string, n int) string {
	if utf8.RuneCountInString(text) <= n {
		return text
	}
	return string([]rune(text)[:n]) + "…"
}

// trimPartialRune drops a character cut off at the end of a sample, so the sample can be checked as UTF-8.
func trimPartialRune(b []byte) []byte {
	for i := 0; i < utf8.UTFMax && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[:len(b)-1]
	}
	return b
}
