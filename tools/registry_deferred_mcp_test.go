package tools

import (
	"context"
	"testing"

	"github.com/Haslab-dev/RakitKode/llm"
)

type stubMCPCaller struct{}

func (s *stubMCPCaller) CallTool(_ context.Context, _ string, _ map[string]interface{}) (string, error) {
	return "ok", nil
}

func TestDefinitionsWithDeferredMCP(t *testing.T) {
	reg := NewRegistry(nil)
	coreCount := len(reg.Definitions())
	reg.RegisterMCPToolWithCaller(llm.MCPTool{
		ServerName:  "atlassian",
		Name:        "jira_get_issue",
		Description: "get jira issue",
		InputSchema: map[string]interface{}{"type": "object"},
	}, &stubMCPCaller{})
	reg.RegisterMCPToolWithCaller(llm.MCPTool{
		ServerName:  "blender",
		Name:        "render_scene",
		Description: "render blender scene",
		InputSchema: map[string]interface{}{"type": "object"},
	}, &stubMCPCaller{})

	// With nil active map: only core tools are returned (all MCP tools deferred).
	deferred := reg.DefinitionsWithDeferredMCP(nil)
	if len(deferred) != coreCount {
		t.Fatalf("expected %d core tools with MCP deferred, got %d", coreCount, len(deferred))
	}

	// Activating 'atlassian' emits core + canonical mcp__atlassian__jira_get_issue (no duplicate baseName alias).
	loaded := reg.DefinitionsWithDeferredMCP(map[string]bool{"atlassian": true})
	if len(loaded) != coreCount+1 {
		t.Fatalf("expected %d tools (core + mcp__atlassian__jira_get_issue), got %d", coreCount+1, len(loaded))
	}
	foundAtlassian := false
	for _, d := range loaded {
		if d.Function.Name == "mcp__atlassian__jira_get_issue" {
			foundAtlassian = true
		}
		if d.Function.Name == "jira_get_issue" {
			t.Fatalf("unexpected duplicate unprefixed alias in deferred definitions: %+v", loaded)
		}
	}
	if !foundAtlassian {
		t.Fatalf("expected mcp__atlassian__jira_get_issue in loaded tools: %+v", loaded)
	}
}
