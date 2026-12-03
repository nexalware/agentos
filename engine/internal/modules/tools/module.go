// Package tools is the engine's toolbox: built-in tools that agents use, such as files and web_fetch,
// and the owner's permission rules for every tool.
package tools

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"

	"github.com/nexalware/agentos/engine/internal/kernel"
)

const moduleName = "tools"

// Touches lists what a tool can touch; the owner's rules name these.
var Touches = []string{"files", "network", "screen", "commands", "money", "messages"}

// defaultAskFirst is what asks first when the owner says nothing.
var defaultAskFirst = []string{"commands", "screen", "money", "messages"}

// Settings is the [tools] section of nexalware.toml.
//
// Fields:
//
//	Permissions: The owner's rules for every tool: built-in, MCP, driver or the developer's own.
//	Files: The owner's rules for the files tool.
type Settings struct {
	Permissions PermissionSettings `toml:"permissions"`
	Files       FilesSettings      `toml:"files"`
}

// PermissionSettings is [tools.permissions].
//
// Fields:
//
//	AskFirst: Tools that touch any of these ask the approver before every call; unset means
//	  commands, screen, money and messages.
//	Never: Tools that touch any of these are refused before a run starts.
type PermissionSettings struct {
	AskFirst *[]string `toml:"ask_first"`
	Never    []string  `toml:"never"`
}

// FilesSettings is [tools.files].
//
// Fields:
//
//	Folders: When set, agents may only use folders inside these; unset lets each agent name its own.
//	AskBeforeWriting: Writing asks the approver first; unset means true.
type FilesSettings struct {
	Folders          []string `toml:"folders"`
	AskBeforeWriting *bool    `toml:"ask_before_writing"`
}

// Policy is the owner's rules as they are now.
//
// Fields:
//
//	AskFirst, Never: What tools may touch only with approval, and not at all.
//	Roots: The folders the files tool is limited to, resolved; empty means no limit.
//	WritesAsk: Whether file writes ask first.
type Policy struct {
	AskFirst  []string
	Never     []string
	Roots     []string
	WritesAsk bool
}

// Module holds the owner's rules and builds built-in tools for agents.
type Module struct {
	policy atomic.Pointer[Policy]
}

// NewModule creates the toolbox with the default rules.
func NewModule() *Module {
	m := &Module{}
	m.policy.Store(&Policy{AskFirst: defaultAskFirst, WritesAsk: true})
	return m
}

// Name returns "tools", which is also its nexalware.toml section.
func (m *Module) Name() string {
	return moduleName
}

// Settings returns an empty [tools] section to decode into.
func (m *Module) Settings() any {
	return &Settings{}
}

// Start applies the settings.
func (m *Module) Start(_ context.Context, env kernel.Env) error {
	return m.Reload(env)
}

// Reload checks and applies new settings; open runs keep the rules they started with.
func (m *Module) Reload(env kernel.Env) error {
	s, _ := env.Settings.(*Settings)
	if s == nil {
		s = &Settings{}
	}
	p, err := policyOf(*s)
	if err != nil {
		return err
	}
	m.policy.Store(p)
	return nil
}

// policyOf checks the settings and resolves the owner's folders.
func policyOf(s Settings) (*Policy, error) {
	p := &Policy{AskFirst: defaultAskFirst, Never: s.Permissions.Never, WritesAsk: true}
	if s.Permissions.AskFirst != nil {
		p.AskFirst = *s.Permissions.AskFirst
	}
	for _, list := range []struct {
		key   string
		names []string
	}{{"tools.permissions.ask_first", p.AskFirst}, {"tools.permissions.never", p.Never}} {
		for _, name := range list.names {
			if !slices.Contains(Touches, name) {
				return nil, fmt.Errorf("%s: unknown %q; use any of %v", list.key, name, Touches)
			}
		}
	}
	if s.Files.AskBeforeWriting != nil {
		p.WritesAsk = *s.Files.AskBeforeWriting
	}
	for _, folder := range s.Files.Folders {
		resolved, err := resolveFolder(folder)
		if err != nil {
			return nil, fmt.Errorf("tools.files.folders: %w", err)
		}
		p.Roots = append(p.Roots, resolved)
	}
	return p, nil
}

// Policy returns the owner's rules as they are now.
func (m *Module) Policy() Policy {
	return *m.policy.Load()
}

// Register serves nothing: agents use the toolbox through the agents module.
func (m *Module) Register(*kernel.Registrar) {}

// Health is always ready.
func (m *Module) Health() kernel.Health {
	return kernel.Health{State: kernel.Ready}
}

// Stop has nothing to release.
func (m *Module) Stop(context.Context) error {
	return nil
}

// resolveFolder expands ~, makes a folder absolute and follows its links, and checks that it is a folder.
func resolveFolder(folder string) (string, error) {
	if folder == "~" || len(folder) > 1 && folder[:2] == "~/" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%s: no home folder: %w", folder, err)
		}
		folder = filepath.Join(home, folder[1:])
	}
	abs, err := filepath.Abs(folder)
	if err != nil {
		return "", fmt.Errorf("%s: %w", folder, err)
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", fmt.Errorf("%s does not exist", folder)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", fmt.Errorf("%s is not a folder", folder)
	}
	return resolved, nil
}
