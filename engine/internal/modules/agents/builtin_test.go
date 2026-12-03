package agents

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentosv1 "github.com/nexalware/agentos/engine/gen/nexalware/agentos/v1"
	"github.com/nexalware/agentos/engine/internal/kernel"
	"github.com/nexalware/agentos/engine/internal/modules/actions"
	"github.com/nexalware/agentos/engine/internal/modules/models"
	"github.com/nexalware/agentos/engine/internal/modules/tools"
)

// withToolbox gives the harness a toolbox with the owner's settings.
func withToolbox(t *testing.T, h *harness, settings tools.Settings) {
	t.Helper()
	box := tools.NewModule()
	if err := box.Reload(kernel.Env{Settings: &settings}); err != nil {
		t.Fatal(err)
	}
	h.module.toolbox = box
}

// builtin is a built-in tool in an agent spec.
func builtin(name string, settings any) *agentosv1.ToolSpec {
	raw, _ := json.Marshal(settings)
	return &agentosv1.ToolSpec{Name: name, Kind: &agentosv1.ToolSpec_Builtin{Builtin: &agentosv1.BuiltinTool{Name: name, SettingsJson: string(raw)}}}
}

func TestBuiltInToolsRunInTheEngineAndWritesAskFirst(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "notes.md"), []byte("Buy rice."), 0o644); err != nil {
		t.Fatal(err)
	}
	script := steps("Done.",
		[]models.ToolCall{{ID: "r1", Name: "read_file", Arguments: `{"path":"notes.md"}`}, {ID: "c1", Name: "clock", Arguments: `{}`}},
		[]models.ToolCall{{ID: "w1", Name: "write_file", Arguments: `{"path":"todo.md","content":"Buy beans."}`}},
		[]models.ToolCall{{ID: "w2", Name: "write_file", Arguments: `{"path":"later.md","content":"x"}`}},
	)
	h := newHarness(t, script, say("unused"))
	log := withActions(t, h)
	withToolbox(t, h, tools.Settings{})
	agent := agentSpec("writer")
	agent.Tools = append(agent.Tools, builtin("files", map[string]any{"folders": []string{dir}, "write": true}), builtin("clock", nil))

	approvals := 0
	answer := func(a *agentosv1.ApprovalRequired) []*agentosv1.ApprovalDecision {
		approvals++
		return []*agentosv1.ApprovalDecision{{ApprovalId: a.GetApprovalId(), Approved: approvals == 1, Approver: "ada"}}
	}
	out, asked, executed := driveApproving(start(t, t.Context(), h, agent, "Plan the shopping"), answer, receipt)
	if out.err != nil {
		t.Fatal(out.err)
	}
	if executed.count() != 0 {
		t.Errorf("the SDK was asked to run %d built-in calls", executed.count())
	}
	if len(asked) != 2 || asked[0].GetTool() != "write_file" {
		t.Fatalf("asked = %v", asked)
	}
	var read, clockResult string
	for _, req := range h.alpha.requests() {
		for _, m := range req.Messages {
			if m.Role == models.RoleTool && m.ToolCallID == "r1" {
				read = m.Text()
			}
			if m.Role == models.RoleTool && m.ToolCallID == "c1" {
				clockResult = m.Text()
			}
		}
	}
	if !strings.Contains(read, "Buy rice.") || !strings.Contains(clockResult, "weekday") {
		t.Errorf("results: read %q, clock %q", read, clockResult)
	}
	if content, err := os.ReadFile(filepath.Join(dir, "todo.md")); err != nil || string(content) != "Buy beans." {
		t.Errorf("the approved write: %q, %v", content, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "later.md")); err == nil {
		t.Error("the declined write happened")
	}
	got := recorded(t, log, out.completed.GetRunId())
	if len(got) != 2 || got[0].Tool != "write_file" || got[0].Status != actions.Done || got[0].Effects[0] != "files" || got[1].Status != actions.Rejected {
		t.Errorf("action log = %+v", got)
	}
}

func TestTheOwnerHasTheLastWord(t *testing.T) {
	dir := t.TempDir()
	files := builtin("files", map[string]any{"folders": []string{dir}})

	h := newHarness(t, say("unused"), say("unused"))
	withToolbox(t, h, tools.Settings{Permissions: tools.PermissionSettings{Never: []string{"files"}}})
	agent := agentSpec("reader")
	agent.Tools = append(agent.Tools, files)
	out := drive(start(t, t.Context(), h, agent, "Read"), nil)
	if out.err == nil || !strings.Contains(out.err.Error(), "tools.permissions.never") {
		t.Errorf("a tool the owner never allows: %v", out.err)
	}

	script := steps("Read.", []models.ToolCall{{ID: "r1", Name: "list_folder", Arguments: `{}`}})
	h = newHarness(t, script, say("unused"))
	withActions(t, h)
	askFiles := []string{"files"}
	withToolbox(t, h, tools.Settings{Permissions: tools.PermissionSettings{AskFirst: &askFiles}})
	agent = agentSpec("reader")
	agent.Tools = append(agent.Tools, files)
	if _, asked, _ := driveApproving(start(t, t.Context(), h, agent, "List"), approveAs("ada"), receipt); len(asked) != 1 {
		t.Errorf("the owner's ask_first did not make reading ask: %d", len(asked))
	}

	h = newHarness(t, steps("Posted.", []models.ToolCall{{ID: "m1", Name: "send_money", Arguments: `{"to":"team","amount":0}`}}), say("unused"))
	withActions(t, h)
	withToolbox(t, h, tools.Settings{})
	poster := bankAgent(moneyOptions{effects: []agentosv1.Effect{agentosv1.Effect_EFFECT_MESSAGES}})
	if _, asked, _ := driveApproving(start(t, t.Context(), h, poster, "Post"), approveAs("ada"), receipt); len(asked) != 1 {
		t.Errorf("a tool that sends messages did not ask first by default: %d", len(asked))
	}
}

func TestBuiltInMistakesAreClear(t *testing.T) {
	h := newHarness(t, say("unused"), say("unused"))
	cases := map[string]*agentosv1.ToolSpec{
		"no built-in tool":  builtin("teleport", nil),
		"name 1 to 20":      builtin("files", map[string]any{}),
		"already knows":     {Name: "clock", Effects: []agentosv1.Effect{agentosv1.Effect_EFFECT_FILES}, Kind: &agentosv1.ToolSpec_Builtin{Builtin: &agentosv1.BuiltinTool{Name: "clock"}}},
		"already named":     builtin("clock", nil),
		"unknown field \"x": builtin("clock", map[string]any{"x": 1}),
	}
	for want, spec := range cases {
		agent := agentSpec("a")
		agent.Tools = append(agent.Tools, spec)
		if want == "already named" {
			agent.Tools = append(agent.Tools, builtin("clock", nil))
		}
		out := drive(start(t, t.Context(), h, agent, "Hi"), nil)
		if out.err == nil || !strings.Contains(out.err.Error(), want) {
			t.Errorf("%s: %v", want, out.err)
		}
	}
}
