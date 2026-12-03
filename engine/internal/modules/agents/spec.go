// Package agents runs agents: a model that calls tools in a loop until it can answer.
package agents

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	agentosv1 "github.com/nexalware/agentos/engine/gen/nexalware/agentos/v1"
	"github.com/nexalware/agentos/engine/internal/modules/models"
)

// Defaults and bounds of a run, from ADR 0004.
const (
	defaultModel        = models.AgentAlias
	defaultHelpers      = 4
	maxHelpers          = 16
	defaultMaxSteps     = 8
	maxMaxSteps         = 100
	defaultTimeout      = 120 * time.Second
	maxTimeout          = 24 * time.Hour
	maxToolsPerAgent    = 64
	maxToolCallsPerStep = 8
	maxInstructions     = 64 << 10
	maxDescription      = 2 << 10
	maxSchemaBytes      = 64 << 10
	maxResultBytes      = 256 << 10
)

var namePattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// toolTimeout is how long one tool call may take; a variable so tests can shorten it.
var toolTimeout = 30 * time.Second

// spec is a validated agent spec.
//
// Fields:
//
//	maxCost: 0 means no cost limit.
type spec struct {
	name         string
	model        string
	instructions string
	maxSteps     int
	timeout      time.Duration
	maxCost      float64
	helpers      int
	tools        map[string]tool
	defs         []models.ToolDef
}

// tool is one validated function tool.
type tool struct {
	def    models.ToolDef
	schema *jsonschema.Schema
}

// parseSpec validates an agent spec from the protocol.
func parseSpec(a *agentosv1.AgentSpec) (spec, error) {
	if a == nil {
		return spec{}, bad("agent is required")
	}
	s := spec{
		name:         a.GetName(),
		model:        a.GetModel(),
		instructions: a.GetInstructions(),
		maxSteps:     defaultMaxSteps,
		timeout:      defaultTimeout,
		helpers:      defaultHelpers,
		tools:        map[string]tool{},
	}
	if !namePattern.MatchString(s.name) {
		return spec{}, bad("agent name must be 1-64 letters, digits, - or _")
	}
	if s.model == "" {
		s.model = defaultModel
	}
	if len(s.instructions) > maxInstructions {
		return spec{}, bad("instructions must be at most %d bytes", maxInstructions)
	}
	if a.Helpers != nil {
		if a.GetHelpers() < 0 || a.GetHelpers() > maxHelpers {
			return spec{}, bad("helpers must be between 0 and %d", maxHelpers)
		}
		s.helpers = int(a.GetHelpers())
	}
	if a.GetMemory() {
		return spec{}, bad("memory is not available yet")
	}
	if err := s.applyLimits(a.GetLimits()); err != nil {
		return spec{}, err
	}
	if len(a.GetTools()) > maxToolsPerAgent {
		return spec{}, bad("an agent may have at most %d tools", maxToolsPerAgent)
	}
	for i, t := range a.GetTools() {
		parsed, err := parseTool(t)
		if err != nil {
			return spec{}, bad("tools[%d]: %s", i, err.Error())
		}
		if _, taken := s.tools[parsed.def.Name]; taken {
			return spec{}, bad("tools[%d]: another tool is already named %q", i, parsed.def.Name)
		}
		s.tools[parsed.def.Name] = parsed
		s.defs = append(s.defs, parsed.def)
	}
	return s, nil
}

// applyLimits checks the caller's limits and keeps the defaults for unset ones.
func (s *spec) applyLimits(l *agentosv1.AgentLimits) error {
	if l == nil {
		return nil
	}
	if l.MaxSteps != nil {
		if l.GetMaxSteps() < 1 || l.GetMaxSteps() > maxMaxSteps {
			return bad("max_steps must be between 1 and %d", maxMaxSteps)
		}
		s.maxSteps = int(l.GetMaxSteps())
	}
	if l.TimeoutSeconds != nil {
		timeout := time.Duration(l.GetTimeoutSeconds() * float64(time.Second))
		if timeout < time.Second || timeout > maxTimeout {
			return bad("timeout_seconds must be between 1 and %d", int(maxTimeout.Seconds()))
		}
		s.timeout = timeout
	}
	if l.MaxCostUsd != nil {
		if l.GetMaxCostUsd() <= 0 {
			return bad("max_cost_usd must be positive")
		}
		s.maxCost = l.GetMaxCostUsd()
	}
	if l.ApprovalTimeoutSeconds != nil {
		return bad("approvals are not available yet")
	}
	return nil
}

// parseTool validates one tool; only function tools are available so far.
func parseTool(t *agentosv1.ToolSpec) (tool, error) {
	switch {
	case !namePattern.MatchString(t.GetName()):
		return tool{}, errors.New("name must be 1-64 letters, digits, - or _")
	case t.GetDescription() == "" || len(t.GetDescription()) > maxDescription:
		return tool{}, fmt.Errorf("description is required and must be at most %d bytes", maxDescription)
	case t.GetRequiresApproval():
		return tool{}, errors.New("approvals are not available yet")
	case t.GetFunction() == nil:
		return tool{}, errors.New("only function tools are available so far")
	}
	schema, raw, err := compileSchema(t.GetParametersJson())
	if err != nil {
		return tool{}, fmt.Errorf("parameters_json: %w", err)
	}
	return tool{
		def:    models.ToolDef{Name: t.GetName(), Description: t.GetDescription(), Parameters: raw},
		schema: schema,
	}, nil
}

// compileSchema checks that a JSON Schema describes an object and compiles it, loading nothing.
func compileSchema(text string) (*jsonschema.Schema, json.RawMessage, error) {
	if text == "" {
		text = `{"type":"object","properties":{}}`
	}
	if len(text) > maxSchemaBytes {
		return nil, nil, fmt.Errorf("must be at most %d bytes", maxSchemaBytes)
	}
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader([]byte(text)))
	if err != nil {
		return nil, nil, errors.New("must be valid JSON")
	}
	if obj, ok := doc.(map[string]any); !ok || obj["type"] != "object" {
		return nil, nil, errors.New(`must be a schema with "type": "object"`)
	}
	c := jsonschema.NewCompiler()
	c.DefaultDraft(jsonschema.Draft2020)
	c.UseLoader(noLoader{})
	if err := c.AddResource("tool.json", doc); err != nil {
		return nil, nil, errors.New("is not a valid schema")
	}
	schema, err := c.Compile("tool.json")
	if err != nil {
		return nil, nil, errors.New("is not a valid schema; references to other files or URLs are not allowed")
	}
	return schema, json.RawMessage(text), nil
}

// noLoader refuses every external schema, so a tool schema cannot read files or the network.
type noLoader struct{}

// Load always fails.
func (noLoader) Load(url string) (any, error) {
	return nil, fmt.Errorf("loading %s is not allowed", url)
}

// checkArguments parses a model's arguments and checks them against the tool's schema.
func (t tool) checkArguments(arguments string) (string, error) {
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader([]byte(arguments)))
	if err != nil {
		return "", errors.New("the arguments are not valid JSON")
	}
	if err := t.schema.Validate(doc); err != nil {
		var invalid *jsonschema.ValidationError
		if errors.As(err, &invalid) {
			return "", fmt.Errorf("the arguments do not match the tool's schema: %s", shortValidation(invalid))
		}
		return "", errors.New("the arguments do not match the tool's schema")
	}
	return arguments, nil
}

// shortValidation keeps the first lines of a validation error, enough for the model to fix its call.
func shortValidation(err *jsonschema.ValidationError) string {
	text := err.Error()
	if len(text) > 500 {
		text = text[:500]
	}
	return text
}

// bad returns an invalid_request error.
func bad(format string, args ...any) error {
	return models.Fail(models.CodeInvalidRequest, format, args...)
}
