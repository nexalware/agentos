package tools

import (
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/grpc/codes"

	agentosv1 "github.com/nexalware/agentos/engine/gen/nexalware/agentos/v1"
	"github.com/nexalware/agentos/engine/internal/kernel"
	"github.com/nexalware/agentos/engine/internal/mcp"
	"github.com/nexalware/agentos/engine/internal/transport"
)

// Error codes of the MCP calls, as SDKs see them.
const (
	codeMCPSettings  = "mcp_settings"
	codeMCPOff       = "mcp_off"
	codeMCPReach     = "mcp_unavailable"
	codeMCPNoTool    = "mcp_tool_not_offered"
	codeMCPArguments = "mcp_arguments"
)

// serverName matches an MCP server's name, as for every tool of an agent.
var serverName = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// MCPServerFrom reads an MCP server's settings from the protocol.
func MCPServerFrom(name string, m *agentosv1.McpServer) MCPServer {
	return MCPServer{
		Name: name, StartCommand: m.GetStartCommand(), URL: m.GetUrl(), Secrets: m.GetSecrets(), Headers: m.GetHeaders(),
		UseOnlyTheseTools: m.GetUseOnlyTheseTools(), NeverUseTheseTools: m.GetNeverUseTheseTools(),
		RunWithoutAsking: m.GetRunWithoutAsking(), EachUserHasOwnAccount: m.GetEachUserHasOwnAccount(),
		DownloadIfMissing: m.GetDownloadIfMissing(), SecondsPerCall: m.GetSecondsPerCall(),
		SignInAppID: m.GetSignInAppId(), SignInAppSecret: m.GetSignInAppSecret(),
	}
}

// Register serves the MCP calls developers make from their own code.
func (m *Module) Register(r *kernel.Registrar) {
	r.Engine(&mcpRPC{module: m}, "InspectMcpServer", "CallMcpTool")
}

// mcpRPC serves InspectMcpServer and CallMcpTool.
type mcpRPC struct {
	agentosv1.UnimplementedEngineServer
	module *Module
}

// mcpTarget is a server ready to use: its settings and its connection.
type mcpTarget struct {
	server MCPServer
	conn   *mcpConn
}

// open checks a target's settings and the owner's rules, then finds or makes its connection; the
// error is in plain words, with the code SDKs see.
func (m *Module) open(t *agentosv1.McpTarget) (mcpTarget, string, error) {
	server := MCPServerFrom(t.GetName(), t.GetServer())
	if !serverName.MatchString(server.Name) {
		return mcpTarget{}, codeMCPSettings, errors.New("an MCP server's name must be 1-64 letters, digits, - or _")
	}
	if err := server.check(); err != nil {
		return mcpTarget{}, codeMCPSettings, fmt.Errorf("the %q server: %w", server.Name, err)
	}
	if slices.Contains(m.Policy().Never, mcpTouch) {
		return mcpTarget{}, codeMCPOff, errors.New(`the owner of this computer turned MCP servers off: never = ["mcp"] under [tools.permissions] in nexalware.toml`)
	}
	s, err := m.Open(t.GetFolder(), "")
	if err != nil {
		return mcpTarget{}, codeMCPSettings, err
	}
	defer s.Close()
	conn, err := m.connect(server, s, t.GetUser(), t.GetUserSecrets())
	if err != nil {
		return mcpTarget{}, codeMCPReach, err
	}
	return mcpTarget{server: server, conn: conn}, "", nil
}

// list returns the server's tools, connecting first when needed.
func (t mcpTarget) list(ctx context.Context) ([]mcp.Tool, error) {
	t.conn.busy.Add(1)
	defer t.conn.busy.Add(-1)
	return t.conn.listTools(ctx)
}

// InspectMcpServer lists a server's tools and what stops an agent from using them.
func (r *mcpRPC) InspectMcpServer(ctx context.Context, req *agentosv1.InspectMcpServerRequest) (*agentosv1.InspectMcpServerResponse, error) {
	out := &agentosv1.InspectMcpServerResponse{}
	t, _, err := r.module.open(req.GetTarget())
	if err != nil {
		out.Problems = []string{err.Error()}
		return out, nil
	}
	listed, err := t.list(ctx)
	if err != nil {
		out.Problems = []string{err.Error()}
		return out, nil
	}
	if _, err := r.module.mcpTools(t.server, t.conn, listed); err != nil {
		out.Problems = append(out.Problems, err.Error())
	}
	taken := map[string]bool{}
	for _, tool := range listed {
		info := &agentosv1.McpTool{
			Name: tool.Name, Description: cmp.Or(tool.Description, tool.Title), ParametersJson: string(tool.InputSchema),
			Offered: t.server.offers(tool.Name), AsksFirst: !slices.Contains(t.server.RunWithoutAsking, tool.Name),
		}
		if info.Offered {
			info.ModelName = modelToolName(t.server.Name, tool.Name, taken)
		}
		out.Tools = append(out.Tools, info)
	}
	return out, nil
}

// CallMcpTool calls one tool for the developer's own code. It does not ask the approver: the
// developer's code chose the call. Tools the developer chose never to use are refused.
func (r *mcpRPC) CallMcpTool(ctx context.Context, req *agentosv1.CallMcpToolRequest) (*agentosv1.CallMcpToolResponse, error) {
	arguments := json.RawMessage(req.GetArgumentsJson())
	if strings.TrimSpace(req.GetArgumentsJson()) == "" {
		arguments = json.RawMessage(`{}`)
	}
	var object map[string]any
	if json.Unmarshal(arguments, &object) != nil || object == nil {
		return nil, transport.Error(codes.InvalidArgument, codeMCPArguments, "the arguments must be a JSON object, e.g. {\"owner\": \"nexalware\"}")
	}
	t, code, err := r.module.open(req.GetTarget())
	if err != nil {
		return nil, transport.Error(codes.FailedPrecondition, code, err.Error())
	}
	listed, err := t.list(ctx)
	if err != nil {
		return nil, transport.Error(codes.FailedPrecondition, codeMCPReach, err.Error())
	}
	tool := req.GetTool()
	names := make([]string, 0, len(listed))
	for _, l := range listed {
		names = append(names, l.Name)
	}
	switch {
	case !slices.Contains(names, tool):
		return nil, transport.Error(codes.NotFound, codeMCPNoTool, fmt.Sprintf("the %q server has no tool %q. Its tools are: %s",
			t.server.Name, tool, clip(strings.Join(names, ", "), 1500)))
	case !t.server.offers(tool):
		return nil, transport.Error(codes.FailedPrecondition, codeMCPNoTool, fmt.Sprintf(
			"%q is left out by use_only_these_tools or never_use_these_tools, so it cannot be called", tool))
	}
	r.module.logger().Info("mcp tool called from code", "mcp", t.server.Name, "tool", tool)
	got, err := callMCP(ctx, t.server, t.conn, tool, arguments)
	if err != nil {
		if ctx.Err() != nil {
			return nil, transport.Error(codes.Canceled, "client_disconnected", "client disconnected")
		}
		return nil, transport.Error(codes.Unavailable, codeMCPReach, err.Error())
	}
	return callAnswer(got), nil
}

// callAnswer turns a server's result into the answer for the developer's code.
func callAnswer(r mcp.Result) *agentosv1.CallMcpToolResponse {
	out := &agentosv1.CallMcpToolResponse{Failed: r.IsError}
	var texts []string
	for _, c := range r.Content {
		switch c.Type {
		case "text":
			texts = append(texts, c.Text)
		case "image":
			data, err := base64.StdEncoding.DecodeString(c.Data)
			if err != nil {
				out.Also = append(out.Also, "an image that could not be read")
				continue
			}
			out.Images = append(out.Images, &agentosv1.Image{MediaType: c.MimeType, Data: data})
		case "audio":
			out.Also = append(out.Also, "an audio clip ("+c.MimeType+")")
		case "resource_link":
			out.Also = append(out.Also, fmt.Sprintf("a link to %s (%s)", c.URI, c.Name))
		case "resource":
			var res struct {
				URI  string `json:"uri"`
				Text string `json:"text"`
			}
			if json.Unmarshal(c.Resource, &res) == nil && res.Text != "" {
				texts = append(texts, fmt.Sprintf("[%s]\n%s", res.URI, res.Text))
			} else {
				out.Also = append(out.Also, "a file "+res.URI)
			}
		default:
			out.Also = append(out.Also, "a part of kind "+c.Type)
		}
	}
	out.Text = clip(strings.Join(texts, "\n\n"), maxResultChars)
	if len(r.Structured) > 0 && string(r.Structured) != "null" {
		out.StructuredJson = string(r.Structured)
	}
	return out
}
