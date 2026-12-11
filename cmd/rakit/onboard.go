package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Haslab-dev/RakitKode/llm"
)

type onboardPreset struct {
	ID      string
	Name    string
	APIType string
	BaseURL string
	Model   string
}

var onboardPresets = []onboardPreset{
	{
		ID:      "deepseek",
		Name:    "DeepSeek",
		BaseURL: "https://api.deepseek.com/v1",
		Model:   "deepseek-chat",
	},
	{
		ID:      "zai",
		Name:    "Z.AI / GLM (Coding Plan)",
		BaseURL: "https://api.z.ai/api/coding/paas/v4",
		Model:   "glm-5.3-flash",
	},
	{
		ID:      "openai",
		Name:    "OpenAI",
		BaseURL: "https://api.openai.com/v1",
		Model:   "gpt-4o",
	},
	{
		ID:      "anthropic",
		Name:    "Anthropic",
		APIType: "anthropic",
		BaseURL: "https://api.anthropic.com/v1",
		Model:   "claude-sonnet-4-20250514",
	},
	{
		ID:      "gemini",
		Name:    "Google Gemini",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta/openai",
		Model:   "gemini-2.5-flash",
	},
	{
		ID:      "custom",
		Name:    "Custom OpenAI-Compatible (Kantor / Ollama / OpenRouter)",
		BaseURL: "http://localhost:11434/v1",
		Model:   "qwen2.5-coder",
	},
}

func cmdSetup(args []string) int {
	homeDir, err := resolveHome()
	if err != nil {
		fmt.Fprintln(os.Stderr, "rakit setup:", err)
		return 1
	}
	if err := runOnboarding(homeDir, os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "rakit setup:", err)
		return 1
	}
	return 0
}

func runOnboarding(homeDir string, in io.Reader, out io.Writer) error {
	if err := os.MkdirAll(homeDir, 0o755); err != nil {
		return err
	}
	sc := bufio.NewScanner(in)
	prompt := func(label, def string) (string, error) {
		if def != "" {
			fmt.Fprintf(out, "%s [%s]: ", label, def)
		} else {
			fmt.Fprintf(out, "%s: ", label)
		}
		if !sc.Scan() {
			if err := sc.Err(); err != nil {
				return "", err
			}
			return "", io.EOF
		}
		val := strings.TrimSpace(sc.Text())
		if val == "" {
			return def, nil
		}
		return val, nil
	}

	fmt.Fprintln(out, "RakitKode Setup — Configure an LLM Provider")
	fmt.Fprintln(out, "------------------------------------------")

	userHome, _ := os.UserHomeDir()
	forgeProviders := filepath.Join(userHome, ".forge-ade", "providers_config.json")
	hasForge := false
	if _, err := os.Stat(forgeProviders); err == nil {
		hasForge = true
		fmt.Fprintln(out, "  [0] Import existing setup from ~/.forge-ade")
	}
	for i, p := range onboardPresets {
		fmt.Fprintf(out, "  [%d] %s (%s)\n", i+1, p.Name, p.Model)
	}

	choiceStr, err := prompt("Select provider", "1")
	if err != nil {
		return err
	}
	choice, err := strconv.Atoi(choiceStr)
	if err != nil {
		return fmt.Errorf("invalid selection %q", choiceStr)
	}
	if choice == 0 && hasForge {
		if code := cmdImport(nil); code != 0 {
			return fmt.Errorf("import from ~/.forge-ade failed")
		}
		return nil
	}
	if choice < 1 || choice > len(onboardPresets) {
		return fmt.Errorf("selection out of range: %d", choice)
	}

	preset := onboardPresets[choice-1]
	baseURL := preset.BaseURL
	if preset.ID == "custom" {
		baseURL, err = prompt("Base URL (OpenAI-compatible /v1)", preset.BaseURL)
		if err != nil {
			return err
		}
	}
	apiKey, err := prompt("API Key (leave blank if local/no auth)", "")
	if err != nil {
		return err
	}
	model, err := prompt("Default Model", preset.Model)
	if err != nil {
		return err
	}

	profile := llm.ProviderProfile{
		ID:              preset.ID,
		Name:            preset.Name,
		APIType:         preset.APIType,
		APIKey:          apiKey,
		BaseURL:         strings.TrimRight(baseURL, "/"),
		Enabled:         true,
		AvailableModels: []string{model},
		SelectedModels:  []string{model},
	}

	if err := upsertProviderProfile(homeDir, profile); err != nil {
		return err
	}

	client := llm.NewLLMClient(homeDir)
	client.SetActiveModel(profile.ID, model)

	fmt.Fprintf(out, "Saved %s (%s) to %s\n", profile.Name, model, filepath.Join(homeDir, "providers_config.json"))
	return nil
}

func upsertProviderProfile(homeDir string, profile llm.ProviderProfile) error {
	path := filepath.Join(homeDir, "providers_config.json")
	var profiles []llm.ProviderProfile
	if data, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(data, &profiles)
	}
	replaced := false
	for i := range profiles {
		if profiles[i].ID == profile.ID {
			profiles[i] = profile
			replaced = true
			break
		}
	}
	if !replaced {
		profiles = append(profiles, profile)
	}
	raw, err := json.MarshalIndent(profiles, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}
