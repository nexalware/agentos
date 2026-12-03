package tools

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
)

// Tool is one tool the model can call, run by the engine.
//
// Fields:
//
//	Name, Description: What the model sees.
//	Parameters: The JSON Schema of the arguments.
//	Touches: What the tool can touch, for the owner's rules; empty for nothing.
//	Changes: The tool changes something, so each call is written to the action log.
//	AsksFirst: The tool asks the approver before every call, whatever the owner's ask_first says.
//	Run: Does the work with checked arguments and returns the result as JSON for the model, or an
//	  error in plain words that the model can act on.
type Tool struct {
	Name        string
	Description string
	Parameters  string
	Touches     string
	Changes     bool
	AsksFirst   bool
	Run         func(ctx context.Context, arguments json.RawMessage) (string, error)
}

// builder makes a built-in's tools from the agent's settings for it and the owner's rules.
type builder func(settings json.RawMessage, policy Policy) ([]Tool, error)

var builders = map[string]builder{
	"files":     buildFiles,
	"web_fetch": buildWebFetch,
	"clock":     buildClock,
}

// Names lists the built-ins, sorted.
func Names() []string {
	names := make([]string, 0, len(builders))
	for name := range builders {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Build makes a built-in's tools for one agent; settingsJSON may be empty for the defaults.
func (m *Module) Build(name, settingsJSON string) ([]Tool, error) {
	build, ok := builders[name]
	if !ok {
		return nil, fmt.Errorf("there is no built-in tool %q; use one of %v", name, Names())
	}
	settings := json.RawMessage(settingsJSON)
	if len(bytes.TrimSpace(settings)) == 0 {
		settings = json.RawMessage("{}")
	}
	tools, err := build(settings, m.Policy())
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	return tools, nil
}

// AsksFirst reports whether the owner's rules make a tool that touches these ask first.
func (p Policy) AsksFirst(touches []string) bool {
	for _, t := range touches {
		if slices.Contains(p.AskFirst, t) {
			return true
		}
	}
	return false
}

// Refused names the first of touches the owner never allows, or "".
func (p Policy) Refused(touches []string) string {
	for _, t := range touches {
		if slices.Contains(p.Never, t) {
			return t
		}
	}
	return ""
}

// decode reads a built-in's settings strictly, so a misspelled setting is an error.
func decode(raw json.RawMessage, into any) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if err := d.Decode(into); err != nil {
		return fmt.Errorf("settings: %w", err)
	}
	return nil
}

// result encodes a tool's answer for the model.
func result(v any) (string, error) {
	out, err := json.Marshal(v)
	if err != nil {
		return "", errors.New("the result could not be encoded")
	}
	return string(out), nil
}
