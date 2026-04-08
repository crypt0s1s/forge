package tui

import (
	"context"
	"fmt"

	"github.com/entrhq/forge/pkg/agent"
	"github.com/entrhq/forge/pkg/config"
	llmbootstrap "github.com/entrhq/forge/pkg/llm/bootstrap"
)

// reloadLLMProvider hot-reloads the LLM provider configuration when settings change.
// This method creates a new provider with updated settings and updates the agent.
func (m *model) reloadLLMProvider() error {
	if m.runtimeProvider == nil {
		return fmt.Errorf("runtime provider is not reloadable")
	}

	resolved, err := llmbootstrap.ResolveRuntime(context.Background(), m.runtimeOptions)
	if err != nil {
		return fmt.Errorf("failed to resolve runtime: %w", err)
	}

	m.runtimeProvider.SetProvider(resolved.Provider)
	if err := m.agent.SetProvider(m.runtimeProvider); err != nil {
		return fmt.Errorf("failed to update agent provider: %w", err)
	}

	m.runtime = resolved

	// Apply summarization model override (empty string reverts to main model)
	llmConfig := config.GetLLM()
	if llmConfig == nil {
		return nil
	}
	summarizationModel := llmConfig.GetSummarizationModel()
	if defaultAgent, ok := m.agent.(*agent.DefaultAgent); ok {
		defaultAgent.SetSummarizationModel(summarizationModel)
	}

	return nil
}
