package tools

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nexalware/agentos/engine/internal/kernel"
)

// limited returns a toolbox whose owner lets agents use only the given folders.
func limited(t *testing.T, folders ...string) *Module {
	t.Helper()
	m := NewModule()
	m.SetDataDir(filepath.Join(t.TempDir(), ".nexalware"))
	m.SetScratch()
	if err := m.Reload(kernel.Env{Settings: &Settings{Permissions: PermissionSettings{AgentsCanOnlyUse: folders}}}); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAgentsStayInsideTheOwnersFolders(t *testing.T) {
	base := t.TempDir()
	allowed, other := filepath.Join(base, "projects"), filepath.Join(base, "private")
	write(t, filepath.Join(allowed, "app", "main.go"), "package main")
	write(t, filepath.Join(other, "diary.txt"), "dear diary")
	m := limited(t, allowed)

	if _, err := m.Open(other); err == nil || !strings.Contains(err.Error(), "agents_can_only_use") {
		t.Errorf("a program outside the owner's folders started: %v", err)
	}
	s, err := m.Open(filepath.Join(allowed, "app"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	files := byName(fileTools(s))
	diary := filepath.Join(other, "diary.txt")
	for name, arguments := range map[string]string{
		"read_file":  args(map[string]any{"path": diary}),
		"write_file": args(map[string]any{"path": diary, "content": "x"}),
		"delete":     args(map[string]any{"path": diary}),
		"copy":       args(map[string]any{"from": diary, "to": "diary.txt"}),
	} {
		if _, err := files[name].Needs(json.RawMessage(arguments)); err == nil || !strings.Contains(err.Error(), "agents_can_only_use") {
			t.Errorf("%s outside the owner's folders: %v", name, err)
		}
		if _, err := callApproved(t, files[name], arguments); err == nil {
			t.Errorf("%s outside the owner's folders ran even with a yes", name)
		}
	}
	sibling := args(map[string]any{"path": filepath.Join(allowed, "web", "index.html"), "content": "hi"})
	if needs := needsOf(t, files["write_file"], sibling); len(needs) != 1 || needs[0].Kind != NeedChange {
		t.Errorf("another folder inside the owner's folders should ask, not refuse: %+v", needs)
	}
	run := byName(terminalTools(s))["run_command"]
	for _, arguments := range []string{
		args(map[string]any{"command": "ls", "folder": other}),
		args(map[string]any{"command": "ls", "write_folders": []string{other}}),
	} {
		if _, err := run.Needs(json.RawMessage(arguments)); err == nil || !strings.Contains(err.Error(), "agents_can_only_use") {
			t.Errorf("%s: %v", arguments, err)
		}
	}
	for _, bad := range []string{"relative/folder", filepath.Join(base, "missing")} {
		if _, err := policyOf(Settings{Permissions: PermissionSettings{AgentsCanOnlyUse: []string{bad}}}); err == nil {
			t.Errorf("%s was accepted", bad)
		}
	}
	if s.sandbox == seatbelt && s.home != "" {
		profile, err := (&terminal{s: s}).profile(nil, false)
		if err != nil || !strings.Contains(profile, "(deny file-read* (subpath \""+s.home+"\"))") {
			t.Errorf("the sandbox does not keep commands out of the home folder: %v\n%s", err, profile)
		}
		documents := filepath.Join(s.home, "Documents")
		if _, err := os.Stat(documents); err == nil {
			out, err := call(t, run, args(map[string]any{"command": "ls " + documents + " && echo listed; ls ~ >/dev/null && echo home-ok"}))
			if err != nil || strings.Contains(out["output"].(string), "listed") || !strings.Contains(out["output"].(string), "home-ok") {
				t.Errorf("a command read a folder outside the owner's folders: %v, %v", out, err)
			}
		}
		if _, err := exec.LookPath("git"); err == nil {
			if out, _ := call(t, run, `{"command":"git --version"}`); out["exit_code"] != 0.0 {
				t.Errorf("programs no longer start under the limit: %v", out)
			}
		}
	}
}

func TestOneChangeToAFileAtATime(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "log.md"), "END")
	edit := byName(fileTools(sessionIn(t, dir)))["edit_file"]
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			arguments := args(map[string]any{"path": "log.md", "old_text": "END", "new_text": fmt.Sprintf("line %d\nEND", i)})
			if _, err := edit.Run(t.Context(), json.RawMessage(arguments)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	content, _ := os.ReadFile(filepath.Join(dir, "log.md"))
	if lines := strings.Count(string(content), "line "); lines != 20 {
		t.Errorf("%d of 20 changes survived:\n%s", lines, content)
	}
}
