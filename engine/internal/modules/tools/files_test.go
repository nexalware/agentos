package tools

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// filesFor builds the files tools for folders, by name.
func filesFor(t *testing.T, policy Policy, settings string) map[string]Tool {
	t.Helper()
	list, err := buildFiles(json.RawMessage(settings), policy)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Tool{}
	for _, tool := range list {
		byName[tool.Name] = tool
	}
	return byName
}

// call runs a tool with arguments and decodes its result.
func call(t *testing.T, tool Tool, arguments string) (map[string]any, error) {
	t.Helper()
	out, err := tool.Run(t.Context(), json.RawMessage(arguments))
	if err != nil {
		return nil, err
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(out), &decoded); err != nil {
		t.Fatalf("not JSON: %s", out)
	}
	return decoded, nil
}

// write makes a file with content, and its folders.
func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// settingsFor encodes files settings.
func settingsFor(write bool, folders ...string) string {
	out, _ := json.Marshal(map[string]any{"folders": folders, "write": write})
	return string(out)
}

func TestFilesNeverLeaveTheAllowedFolders(t *testing.T) {
	base := t.TempDir()
	notes, outside := filepath.Join(base, "notes"), filepath.Join(base, "outside")
	write(t, filepath.Join(notes, "plan.md"), "the plan")
	write(t, filepath.Join(outside, "private.txt"), "not for agents")
	links := runtime.GOOS != "windows"
	if links {
		if err := os.Symlink(filepath.Join(outside, "private.txt"), filepath.Join(notes, "sneaky.txt")); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(notes, "door")); err != nil {
			t.Fatal(err)
		}
	}
	tools := filesFor(t, Policy{}, settingsFor(true, notes))
	read, writeFile := tools["read_file"], tools["write_file"]

	if out, err := call(t, read, `{"path":"plan.md"}`); err != nil || out["text"] != "the plan" {
		t.Fatalf("read inside = %v, %v", out, err)
	}
	escapes := []string{
		`{"path":"../outside/private.txt"}`,
		`{"path":"` + filepath.ToSlash(filepath.Join(outside, "private.txt")) + `"}`,
		`{"path":"notes/../../outside/private.txt"}`,
	}
	if links {
		escapes = append(escapes, `{"path":"sneaky.txt"}`, `{"path":"door/private.txt"}`)
	}
	for _, arguments := range escapes {
		if out, err := call(t, read, arguments); err == nil || strings.Contains(err.Error(), "not for agents") {
			t.Errorf("read %s = %v, %v", arguments, out, err)
		}
	}
	if links {
		if _, err := call(t, writeFile, `{"path":"door/new.txt","content":"x"}`); err == nil {
			t.Error("a write through a link left the folder")
		}
		if _, err := os.Stat(filepath.Join(outside, "new.txt")); err == nil {
			t.Error("a file was written outside the folder")
		}
	}
	if _, err := call(t, writeFile, `{"path":"../escape.txt","content":"x"}`); err == nil {
		t.Error("a write with .. was allowed")
	}
}

func TestFilesRefuseFoldersThatAreTooWideOrNotAllowed(t *testing.T) {
	home, _ := os.UserHomeDir()
	for _, folder := range []string{string(filepath.Separator), home, "~", filepath.Join(t.TempDir(), "missing")} {
		if _, err := buildFiles(json.RawMessage(settingsFor(false, folder)), Policy{}); err == nil {
			t.Errorf("%s was accepted", folder)
		}
	}
	allowed, other := t.TempDir(), t.TempDir()
	inner := filepath.Join(allowed, "inner")
	_ = os.Mkdir(inner, 0o755)
	roots, _ := resolveFolder(allowed)
	policy := Policy{Roots: []string{roots}}
	if _, err := buildFiles(json.RawMessage(settingsFor(false, inner)), policy); err != nil {
		t.Errorf("a folder inside the owner's folders was refused: %v", err)
	}
	if _, err := buildFiles(json.RawMessage(settingsFor(false, other)), policy); err == nil || !strings.Contains(err.Error(), "tools.files.folders") {
		t.Errorf("a folder outside the owner's folders: %v", err)
	}
	if _, err := buildFiles(json.RawMessage(`{"folders":["`+filepath.ToSlash(allowed)+`"],"wirte":true}`), Policy{}); err == nil {
		t.Error("a misspelled setting was accepted")
	}
}

func TestFilesKeepSecretsClosedUnlessNamed(t *testing.T) {
	dir := t.TempDir()
	for name, content := range map[string]string{
		".env": "OPENAI_API_KEY=sk-secret", ".env.local": "KEY=secret", ".env.example": "OPENAI_API_KEY=",
		"server.pem": "-----BEGIN", "id_ed25519": "key", ".ssh/config": "Host x", "app/secrets.yaml": "token: x",
		"readme.md": "token appears here too",
	} {
		write(t, filepath.Join(dir, name), content)
	}
	tools := filesFor(t, Policy{}, settingsFor(true, dir))
	for _, name := range []string{".env", ".env.local", "server.pem", "id_ed25519", ".ssh/config", "app/secrets.yaml"} {
		if _, err := call(t, tools["read_file"], `{"path":"`+name+`"}`); err == nil || !strings.Contains(err.Error(), "keys or passwords") {
			t.Errorf("read %s: %v", name, err)
		}
	}
	if _, err := call(t, tools["write_file"], `{"path":".env","content":"KEY=stolen"}`); err == nil {
		t.Error("a secrets file was written")
	}
	if out, err := call(t, tools["read_file"], `{"path":".env.example"}`); err != nil || out["text"] != "OPENAI_API_KEY=" {
		t.Errorf(".env.example: %v, %v", out, err)
	}
	found, err := call(t, tools["search_text"], `{"text":"secret"}`)
	if err != nil {
		t.Fatal(err)
	}
	if matches, _ := found["matches"].([]any); len(matches) != 0 {
		t.Errorf("search_text looked inside secrets: %v", matches)
	}
	allowed := filesFor(t, Policy{}, `{"folders":["`+filepath.ToSlash(dir)+`"],"secrets":[".env.local"]}`)
	if out, err := call(t, allowed["read_file"], `{"path":".env.local"}`); err != nil || out["text"] != "KEY=secret" {
		t.Errorf("a named secret: %v, %v", out, err)
	}
}

func TestReadFileReadsTextInParts(t *testing.T) {
	dir := t.TempDir()
	var lines []string
	for i := 1; i <= 10; i++ {
		lines = append(lines, "line "+string(rune('0'+i%10)))
	}
	write(t, filepath.Join(dir, "long.txt"), strings.Join(lines, "\n"))
	write(t, filepath.Join(dir, "photo.jpg"), "\xff\xd8\xff\x00\x10JFIF")
	read := filesFor(t, Policy{}, settingsFor(false, dir))["read_file"]
	out, err := call(t, read, `{"path":"long.txt","start_line":3,"max_lines":2}`)
	if err != nil || out["text"] != "line 3\nline 4\n" || out["end_line"] != 5.0-1 || out["more"] == nil {
		t.Errorf("part = %v, %v", out, err)
	}
	if _, err := call(t, read, `{"path":"long.txt","start_line":50}`); err == nil || !strings.Contains(err.Error(), "only 10 lines") {
		t.Errorf("past the end: %v", err)
	}
	if _, err := call(t, read, `{"path":"photo.jpg"}`); err == nil || !strings.Contains(err.Error(), "not a text file") {
		t.Errorf("binary: %v", err)
	}
	if _, err := call(t, read, `{"path":"missing.txt"}`); err == nil || !strings.Contains(err.Error(), "does not exist") || strings.Contains(err.Error(), "openat") {
		t.Errorf("missing: %v", err)
	}
}

func TestListFindAndSearch(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "src", "app", "test_main.py"), "def test():\n    assert Total() == 3\n")
	write(t, filepath.Join(dir, "src", "app", "main.py"), "def total():\n    return 3\n")
	write(t, filepath.Join(dir, "node_modules", "lib", "test_x.py"), "total")
	write(t, filepath.Join(dir, "README.md"), "Total of everything")
	tools := filesFor(t, Policy{}, settingsFor(false, dir))

	listed, err := call(t, tools["list_folder"], `{}`)
	if err != nil {
		t.Fatal(err)
	}
	entries := listed["entries"].([]any)
	if first := entries[0].(map[string]any); first["kind"] != "folder" {
		t.Errorf("folders are not listed first: %v", entries)
	}
	byPath, _ := call(t, tools["find_files"], `{"pattern":"src/**/test_*.py"}`)
	if files := byPath["files"].([]any); len(files) != 1 || !strings.HasSuffix(files[0].(string), filepath.Join("app", "test_main.py")) {
		t.Errorf("find by path = %v", files)
	}
	byName, _ := call(t, tools["find_files"], `{"pattern":"*.py"}`)
	if files := byName["files"].([]any); len(files) != 2 {
		t.Errorf("find by name skipped nothing or missed files: %v", files)
	}
	found, _ := call(t, tools["search_text"], `{"text":"total","file_pattern":"*.py"}`)
	if matches := found["matches"].([]any); len(matches) != 2 {
		t.Errorf("case-insensitive search = %v", matches)
	}
	exact, _ := call(t, tools["search_text"], `{"text":"Total","case_sensitive":true}`)
	if matches := exact["matches"].([]any); len(matches) != 2 {
		t.Errorf("case-sensitive search = %v", matches)
	}
}

func TestWritingAsksFirstAndReplacesWholeFiles(t *testing.T) {
	dir := t.TempDir()
	if _, ok := filesFor(t, Policy{WritesAsk: true}, settingsFor(false, dir))["write_file"]; ok {
		t.Fatal("writing is offered without write")
	}
	tools := filesFor(t, Policy{WritesAsk: true}, settingsFor(true, dir))
	for _, name := range []string{"write_file", "edit_file", "make_folder"} {
		if tool := tools[name]; !tool.Changes || !tool.AsksFirst || tool.Touches != "files" {
			t.Errorf("%s = %+v", name, tool)
		}
	}
	if tools["read_file"].Changes || tools["read_file"].AsksFirst {
		t.Error("reading asks first")
	}
	if !filesFor(t, Policy{WritesAsk: false}, settingsFor(true, dir))["write_file"].Changes ||
		filesFor(t, Policy{WritesAsk: false}, settingsFor(true, dir))["write_file"].AsksFirst {
		t.Error("the owner could not turn asking off for writes")
	}

	out, err := call(t, tools["write_file"], `{"path":"drafts/today.md","content":"one\ntwo\ntwo\n"}`)
	if err != nil || out["created"] != true {
		t.Fatalf("write = %v, %v", out, err)
	}
	if _, err := call(t, tools["edit_file"], `{"path":"drafts/today.md","old_text":"two","new_text":"2"}`); err == nil || !strings.Contains(err.Error(), "2 times") {
		t.Errorf("an ambiguous edit: %v", err)
	}
	if _, err := call(t, tools["edit_file"], `{"path":"drafts/today.md","old_text":"three","new_text":"3"}`); err == nil {
		t.Error("an edit of missing text worked")
	}
	if _, err := call(t, tools["edit_file"], `{"path":"drafts/today.md","old_text":"one\n","new_text":"1\n"}`); err != nil {
		t.Fatal(err)
	}
	content, _ := os.ReadFile(filepath.Join(dir, "drafts", "today.md"))
	if string(content) != "1\ntwo\ntwo\n" {
		t.Errorf("content = %q", content)
	}
	leftovers, _ := filepath.Glob(filepath.Join(dir, "drafts", ".nexalware-*"))
	if len(leftovers) > 0 {
		t.Errorf("temporary files were left: %v", leftovers)
	}
	if _, err := call(t, tools["make_folder"], `{"path":"a/b/c"}`); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(filepath.Join(dir, "a", "b", "c")); err != nil || !info.IsDir() {
		t.Error("the folder was not made")
	}
	if _, err := call(t, tools["write_file"], `{"path":".","content":"x"}`); err == nil {
		t.Error("the folder itself was written")
	}
}
