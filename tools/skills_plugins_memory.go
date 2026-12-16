package tools

import (
	"context"
	"encoding/json"
	"fmt"
)

// ---------------------------------------------------------------------------
// Skill and Plugin Tools
// ---------------------------------------------------------------------------

func createSkillTool() ToolSpec {
	return ToolSpec{
		Name:        "create_skill",
		Description: "Create a new reusable skill playbook. The skill is written to disk with frontmatter and full instructions, and registered immediately so it is available to the agent.",
		Cost:        "cheap",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":        map[string]any{"type": "string", "description": "Kebab-case skill name, e.g. 'auth-flow', 'deploy-guide'"},
				"description": map[string]any{"type": "string", "description": "1-2 sentence overview of what the skill does and when to apply it"},
				"body":        map[string]any{"type": "string", "description": "Complete markdown instructions, step-by-step procedures, and domain rules"},
				"scope":       map[string]any{"type": "string", "description": "Where to store the skill: 'workspace' (~/.forge/skills/<project>/) or 'global' (~/.forge-ade/skills/)", "enum": []string{"workspace", "global"}},
				"scripts":     map[string]any{"type": "object", "description": "Optional map of filename -> content for helper scripts or templates in the skill directory"},
			},
			"required": []string{"name", "description", "body"},
		},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			bridge := SessionBridgeFrom(ctx)
			if bridge == nil {
				return nil, fmt.Errorf("create_skill is unavailable outside an agent session")
			}
			name := argString(args, "name")
			if name == "" {
				return nil, fmt.Errorf("skill name is required")
			}
			desc := argString(args, "description")
			body := argString(args, "body")
			scope := argString(args, "scope")
			if scope == "" {
				scope = "workspace"
			}
			var scripts map[string]string
			if rawScripts, ok := args["scripts"].(map[string]any); ok {
				scripts = make(map[string]string)
				for k, v := range rawScripts {
					scripts[k] = fmt.Sprint(v)
				}
			}
			res, err := bridge.CreateSkill(name, desc, body, scope, scripts)
			if err != nil {
				return nil, err
			}
			return toolResult(res), nil
		},
	}
}

func loadSkillTool() ToolSpec {
	return ToolSpec{
		Name:        "load_skill",
		Description: "Load the full instructions and resource directory for an available skill. Call this with the exact skill name from the available skills catalog before acting on a task that matches that skill.",
		Cost:        "cheap",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":  map[string]any{"type": "string", "description": "Exact skill name from the available skills catalog"},
				"skill": map[string]any{"type": "string", "description": "Skill name (alias for name)"},
			},
			"required": []string{"name"},
		},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			bridge := SessionBridgeFrom(ctx)
			if bridge == nil {
				return nil, fmt.Errorf("load_skill is unavailable outside an agent session")
			}
			name := argString(args, "name")
			if name == "" {
				name = argString(args, "skill")
			}
			if name == "" {
				name = argString(args, "skill_name")
			}
			if name == "" {
				return nil, fmt.Errorf("skill name is required")
			}
			res, err := bridge.LoadSkill(name)
			if err != nil {
				return nil, err
			}
			return toolResult(res), nil
		},
	}
}

func skillTool() ToolSpec {
	spec := loadSkillTool()
	spec.Name = "skill"
	spec.Description = "Load instructions and resource directory for an available skill. Call this with the skill name (alias for load_skill)."
	return spec
}

func listSkillsTool() ToolSpec {
	return ToolSpec{
		Name:        "list_skills",
		Description: "List all available skills discovered from workspace, global directory, and active plugins.",
		Cost:        "cheap",
		Parameters: map[string]any{
			"type": "object",
		},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			bridge := SessionBridgeFrom(ctx)
			if bridge == nil {
				return nil, fmt.Errorf("list_skills is unavailable outside an agent session")
			}
			skills, err := bridge.ListSkills()
			if err != nil {
				return nil, err
			}
			return toolResult(map[string]any{"skills": skills, "count": len(skills)}), nil
		},
	}
}

func createPluginTool() ToolSpec {
	return ToolSpec{
		Name:        "create_plugin",
		Description: "Create and register a new agent plugin. Plugins can provide custom tools, scripts, system prompt instructions, and skills to extend the agent harness.",
		Cost:        "medium",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":            map[string]any{"type": "string", "description": "Kebab-case plugin id (e.g. 'docker-tools', 'code-metrics')"},
				"name":          map[string]any{"type": "string", "description": "Human-readable plugin name"},
				"description":   map[string]any{"type": "string", "description": "What this plugin does"},
				"version":       map[string]any{"type": "string", "description": "Version string (default: 1.0.0)"},
				"scope":         map[string]any{"type": "string", "description": "'workspace' (~/.forge/plugins/<project>/) or 'global' (~/.forge-ade/plugins/)", "enum": []string{"workspace", "global"}},
				"system_prompt": map[string]any{"type": "string", "description": "Optional instructions injected into agent system prompt when plugin is enabled"},
				"tools": map[string]any{
					"type":        "array",
					"description": "Custom tools provided by the plugin",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":            map[string]any{"type": "string"},
							"description":     map[string]any{"type": "string"},
							"parameters":      map[string]any{"type": "object"},
							"handler_type":    map[string]any{"type": "string", "enum": []string{"command", "script"}},
							"command":         map[string]any{"type": "string"},
							"script":          map[string]any{"type": "string"},
							"timeout_seconds": map[string]any{"type": "integer"},
						},
						"required": []string{"name", "description"},
					},
				},
				"skills": map[string]any{
					"type":        "array",
					"description": "Skills bundled in this plugin",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"name":        map[string]any{"type": "string"},
							"description": map[string]any{"type": "string"},
							"body":        map[string]any{"type": "string"},
						},
						"required": []string{"name", "body"},
					},
				},
				"files": map[string]any{
					"type":        "object",
					"description": "Helper script or code files to create in the plugin directory (filename -> content)",
				},
			},
			"required": []string{"id", "name", "description"},
		},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			bridge := SessionBridgeFrom(ctx)
			if bridge == nil {
				return nil, fmt.Errorf("create_plugin is unavailable outside an agent session")
			}
			id := argString(args, "id")
			name := argString(args, "name")
			desc := argString(args, "description")
			version := argString(args, "version")
			scope := argString(args, "scope")
			sysPrompt := argString(args, "system_prompt")

			var toolsList []map[string]any
			if rawTools, ok := args["tools"].([]any); ok {
				for _, rt := range rawTools {
					if m, ok := rt.(map[string]any); ok {
						toolsList = append(toolsList, m)
					}
				}
			}

			var skillsList []map[string]any
			if rawSkills, ok := args["skills"].([]any); ok {
				for _, rs := range rawSkills {
					if m, ok := rs.(map[string]any); ok {
						skillsList = append(skillsList, m)
					}
				}
			}

			var filesMap map[string]string
			if rawFiles, ok := args["files"].(map[string]any); ok {
				filesMap = make(map[string]string)
				for k, v := range rawFiles {
					filesMap[k] = fmt.Sprint(v)
				}
			}

			payload := CreatePluginPayload{
				ID:           id,
				Name:         name,
				Description:  desc,
				Version:      version,
				Scope:        scope,
				SystemPrompt: sysPrompt,
				Tools:        toolsList,
				Skills:       skillsList,
				Files:        filesMap,
			}

			res, err := bridge.CreatePlugin(payload)
			if err != nil {
				return nil, err
			}
			return toolResult(res), nil
		},
	}
}

func registerPluginTool() ToolSpec {
	return ToolSpec{
		Name:        "register_plugin",
		Description: "Register a runtime plugin directly into the agent session.",
		Cost:        "medium",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"manifest": map[string]any{"type": "object", "description": "Complete plugin manifest object"},
			},
			"required": []string{"manifest"},
		},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			bridge := SessionBridgeFrom(ctx)
			if bridge == nil {
				return nil, fmt.Errorf("register_plugin is unavailable outside an agent session")
			}
			manifest, _ := args["manifest"].(map[string]any)
			if manifest == nil {
				return nil, fmt.Errorf("manifest is required")
			}
			if err := bridge.RegisterPlugin(manifest); err != nil {
				return nil, err
			}
			return toolResult(map[string]any{"status": "registered"}), nil
		},
	}
}

func listPluginsTool() ToolSpec {
	return ToolSpec{
		Name:        "list_plugins",
		Description: "List all installed and active plugins, their tools, enabled state, and sources.",
		Cost:        "cheap",
		Parameters: map[string]any{
			"type": "object",
		},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			bridge := SessionBridgeFrom(ctx)
			if bridge == nil {
				return nil, fmt.Errorf("list_plugins is unavailable outside an agent session")
			}
			plugins, err := bridge.ListPlugins()
			if err != nil {
				return nil, err
			}
			return toolResult(map[string]any{"plugins": plugins, "count": len(plugins)}), nil
		},
	}
}

func togglePluginTool() ToolSpec {
	return ToolSpec{
		Name:        "toggle_plugin",
		Description: "Enable or disable an agent plugin by its ID.",
		Cost:        "cheap",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"id":      map[string]any{"type": "string", "description": "Plugin ID"},
				"enabled": map[string]any{"type": "boolean", "description": "true to enable, false to disable"},
			},
			"required": []string{"id", "enabled"},
		},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			bridge := SessionBridgeFrom(ctx)
			if bridge == nil {
				return nil, fmt.Errorf("toggle_plugin is unavailable outside an agent session")
			}
			id := argString(args, "id")
			enabled := argBool(args, "enabled", true)
			if err := bridge.TogglePlugin(id, enabled); err != nil {
				return nil, err
			}
			return toolResult(map[string]any{"id": id, "enabled": enabled, "status": "updated"}), nil
		},
	}
}

func learnMemoryTool() ToolSpec {
	return ToolSpec{
		Name:        "learn_memory",
		Description: "Store a persistent memory, user preference, architectural decision, or convention across sessions.",
		Cost:        "cheap",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"key":      map[string]any{"type": "string", "description": "Concise identifier or topic of the memory (e.g. database_naming_rules)"},
				"content":  map[string]any{"type": "string", "description": "The detailed fact, decision, or convention to remember"},
				"category": map[string]any{"type": "string", "description": "Category: project, architecture, preference, rule"},
				"scope":    map[string]any{"type": "string", "description": "workspace (default) or global"},
			},
			"required": []string{"key", "content"},
		},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			bridge := SessionBridgeFrom(ctx)
			if bridge == nil {
				return nil, fmt.Errorf("learn_memory is unavailable outside an agent session")
			}
			key := argString(args, "key")
			content := argString(args, "content")
			category := argString(args, "category")
			if category == "" {
				category = "project"
			}
			scope := argString(args, "scope")
			if scope == "" {
				scope = "workspace"
			}
			if err := bridge.LearnMemory(key, content, category, scope); err != nil {
				return nil, err
			}
			return toolResult(map[string]any{"status": "memorized", "key": key, "category": category, "scope": scope}), nil
		},
	}
}

func recallMemoryTool() ToolSpec {
	return ToolSpec{
		Name:        "recall_memory",
		Description: "Recall stored memories, conventions, or decisions matching a topic or search query.",
		Cost:        "cheap",
		Parameters: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"query": map[string]any{"type": "string", "description": "Optional search keywords to filter memories"},
			},
		},
		Handler: func(ctx context.Context, args map[string]any) (any, error) {
			bridge := SessionBridgeFrom(ctx)
			if bridge == nil {
				return nil, fmt.Errorf("recall_memory is unavailable outside an agent session")
			}
			query := argString(args, "query")
			memories, err := bridge.RecallMemory(query)
			if err != nil {
				return nil, err
			}
			return toolResult(map[string]any{"memories": memories, "count": len(memories)}), nil
		},
	}
}

// Ensure json is referenced (used by callers of this file's helpers).
var _ = json.Marshal
