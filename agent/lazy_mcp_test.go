package agent

import (
	"context"
	"strings"
	"testing"

	"github.com/Haslab-dev/RakitKode/llm"
	"github.com/Haslab-dev/RakitKode/tools"
)

type fakeMCPCaller struct{}

func (f *fakeMCPCaller) CallTool(_ context.Context, _ string, _ map[string]interface{}) (string, error) {
	return "ok", nil
}

func TestLazyMCPActivationAndSlimPrompt(t *testing.T) {
	reg := tools.NewRegistry(nil)
	mgr := NewManager(nil, reg, nil, nil, nil, nil, nil, t.TempDir())

	reg.RegisterMCPToolWithCaller(llm.MCPTool{
		ServerName:  "atlassian",
		Name:        "jira_get_issue",
		Description: "Get Jira issue",
		InputSchema: map[string]interface{}{"type": "object"},
	}, &fakeMCPCaller{})

	sess, err := mgr.CreateSession("test", RoleCoding, "")
	if err != nil {
		t.Fatalf("CreateSession failed: %v", err)
	}

	// Deferred by default: load_mcp_tools is present, jira_get_issue schema is deferred.
	defs := reg.DefinitionsWithDeferredMCP(sess.ActiveMCPServers)
	hasLoader := false
	for _, d := range defs {
		if d.Function.Name == "load_mcp_tools" {
			hasLoader = true
		}
		if strings.Contains(d.Function.Name, "jira_get_issue") {
			t.Fatalf("expected MCP tool to be deferred before activation, got %s", d.Function.Name)
		}
	}
	if !hasLoader {
		t.Fatal("expected load_mcp_tools to be registered")
	}

	catalog := mgr.buildMCPCatalogContext(sess)
	if !strings.Contains(catalog, "atlassian (1 tools, deferred)") {
		t.Fatalf("unexpected MCP catalog: %s", catalog)
	}

	// Simulate calling load_mcp_tools with session bridge context.
	sess.PinnedTools = defs
	ctx := tools.WithSessionBridge(context.Background(), mgr.sessionBridge(context.Background(), sess.ID))
	res, err := reg.Execute(ctx, "load_mcp_tools", `{"server":"atlassian"}`)
	if err != nil {
		t.Fatalf("load_mcp_tools failed: %v", err)
	}
	if !strings.Contains(res.(string), "Activated MCP server \"atlassian\"") {
		t.Fatalf("unexpected load_mcp_tools output: %v", res)
	}

	updated, _ := mgr.GetSession(sess.ID)
	if !updated.ActiveMCPServers["atlassian"] {
		t.Fatal("expected atlassian to be marked active in session")
	}
	if len(updated.PinnedTools) != 0 {
		t.Fatal("expected PinnedTools cleared so next step picks up activated MCP schemas")
	}

	// Verify slimmed system prompt is compact (< 3500 chars).
	p := buildSystemPrompt(RoleCoding, "", "")
	if len(p) > 3500 {
		t.Fatalf("expected slim system prompt <= 3500 chars, got %d", len(p))
	}

	// Verify load_mcp_tools passes isToolAllowedForSession even with persona tool category filters.
	orchSess := &Session{ID: "orch-test", RoleFilter: RoleOrchestrator, Tools: []string{"filesystem", "terminal"}}
	if !mgr.isToolAllowedForSession(orchSess, "load_mcp_tools") {
		t.Fatal("expected load_mcp_tools to be allowed for sessions with persona tool filters")
	}
}
