package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/entrhq/forge/pkg/agent"
	agentcontext "github.com/entrhq/forge/pkg/agent/context"
	"github.com/entrhq/forge/pkg/agent/memory/notes"
	"github.com/entrhq/forge/pkg/agent/tools"
	appconfig "github.com/entrhq/forge/pkg/config"
	"github.com/entrhq/forge/pkg/executor/headless"
	"github.com/entrhq/forge/pkg/llm"
	llmbootstrap "github.com/entrhq/forge/pkg/llm/bootstrap"
	"github.com/entrhq/forge/pkg/security/workspace"
	"github.com/entrhq/forge/pkg/tools/browser"
	"github.com/entrhq/forge/pkg/tools/coding"
	"github.com/entrhq/forge/pkg/tools/custom"
	"github.com/entrhq/forge/pkg/tools/scratchpad"
	"gopkg.in/yaml.v3"
)

// runHeadless executes the headless mode
//
//nolint:gocyclo
func runHeadless(ctx context.Context, config *Config) error {
	// Load and validate configuration
	execConfig, err := loadAndValidateConfig(config)
	if err != nil {
		return err
	}

	// Initialize global configuration
	if initErr := appconfig.Initialize(""); initErr != nil {
		return fmt.Errorf("failed to initialize configuration: %w", initErr)
	}

	// Resolve LLM configuration with proper precedence:
	// CLI flags -> Environment variables -> Config file -> Defaults
	runtimeOptions := llmbootstrap.RuntimeOptions{
		Selection: llmbootstrap.SelectionOptions{
			ExplicitProviderID: config.Provider,
			ExplicitBaseURL:    config.BaseURL,
			ExplicitModelID:    config.Model,
			DefaultModel:       defaultModel,
		},
		ExplicitAPIKey: config.APIKey,
	}

	resolvedRuntime, err := llmbootstrap.ResolveRuntime(ctx, runtimeOptions)
	if err != nil {
		return err
	}
	provider := resolvedRuntime.Provider

	// Create context manager for headless execution
	toolCallStrategy := agentcontext.NewToolCallSummarizationStrategy(
		defaultToolCallAge,
		defaultMinToolCalls,
		defaultMaxToolCallDist,
	)

	// Strategy 2: Half-compaction when context crosses the token threshold.
	thresholdStrategy := agentcontext.NewThresholdSummarizationStrategy(
		defaultThresholdTrigger,
	)

	goalBatchStrategy := agentcontext.NewGoalBatchCompactionStrategy(
		defaultGoalBatchTurnsOld,
		defaultGoalBatchMinTurns,
		defaultGoalBatchMaxTurns,
	)

	contextManager, err := agentcontext.NewManager(
		provider,
		defaultMaxTokens,
		toolCallStrategy,
		thresholdStrategy,
		goalBatchStrategy,
	)
	if err != nil {
		return fmt.Errorf("failed to create context manager: %w", err)
	}

	// Apply summarization model override from config (no-op if not configured)
	if llmCfg := appconfig.GetLLM(); llmCfg != nil {
		if summarizationModel := llmCfg.GetSummarizationModel(); summarizationModel != "" {
			contextManager.SetSummarizationModel(summarizationModel)
		}
	}

	// Initialize the embedding provider for long-term memory retrieval.
	// NewEmbedder returns (nil, nil) when embedding is unconfigured — the agent
	// treats a nil embedder as "retrieval disabled" and continues normally.
	var embedder llm.Embedder
	if memoryCfg := appconfig.GetMemory(); memoryCfg != nil && memoryCfg.IsEnabled() {
		// Warn when exactly one of hypothesis_model / embedding_model is configured,
		// since both are required for retrieval to function.
		hypothesisModel := memoryCfg.GetHypothesisModel()
		embeddingModel := memoryCfg.GetEmbeddingModel()
		if hypothesisModel != "" && embeddingModel == "" {
			cmdLog.Warnf("memory.hypothesis_model is set but memory.embedding_model is empty — retrieval is disabled")
		} else if embeddingModel != "" && hypothesisModel == "" {
			cmdLog.Warnf("memory.embedding_model is set but memory.hypothesis_model is empty — retrieval is disabled")
		}

		var embedErr error
		embeddingAPIKey := ""
		if key, ok := resolvedRuntime.Auth.TryAPIKey(); ok {
			embeddingAPIKey = key
		}
		embedder, embedErr = llm.NewEmbedder(memoryCfg, embeddingAPIKey)
		if embedErr != nil {
			cmdLog.Warnf("memory retrieval disabled: embedding provider error: %v", embedErr)
			embedder = nil
		}
	}

	// Create workspace security guard
	guard, err := workspace.NewGuard(execConfig.WorkspaceDir)
	if err != nil {
		return fmt.Errorf("failed to create workspace guard: %w", err)
	}

	// Whitelist custom tools directory for custom tool operations
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return fmt.Errorf("failed to get home directory: %w", err)
	}
	customToolsDir := filepath.Join(homeDir, ".forge", "tools")
	if err := guard.AddWhitelist(customToolsDir); err != nil {
		return fmt.Errorf("failed to whitelist custom tools directory: %w", err)
	}

	// Compose the headless system prompt with mode-specific guidance
	systemPrompt := composeHeadlessSystemPrompt(execConfig.Mode)

	// Override with custom prompt if provided
	if config.SystemPrompt != "" {
		systemPrompt = config.SystemPrompt
	}

	// Load repository context from AGENTS.md if it exists
	var repositoryContext string
	agentsMdPath := filepath.Join(execConfig.WorkspaceDir, "AGENTS.md")
	if agentsMdData, readErr := os.ReadFile(agentsMdPath); readErr == nil {
		repositoryContext = string(agentsMdData)
	}

	// Create notes manager for scratchpad
	notesManager := notes.NewManager()

	// Create agent with headless system prompt, disabled interactive tools, and context management
	agentOpts := []agent.AgentOption{
		agent.WithCustomInstructions(systemPrompt),
		agent.WithDisabledTools("ask_question", "converse"),
		agent.WithContextManager(contextManager),
		agent.WithEmbedder(embedder),
	}

	// Add repository context if available
	if repositoryContext != "" {
		agentOpts = append(agentOpts, agent.WithRepositoryContext(repositoryContext))
	}

	ag := agent.NewDefaultAgent(provider, agentOpts...)

	// Register coding tools with workspace guard
	codingTools := []tools.Tool{
		coding.NewReadFileTool(guard),
		coding.NewWriteFileTool(guard),
		coding.NewListFilesTool(guard),
		coding.NewSearchFilesTool(guard),
		coding.NewApplyDiffTool(guard),
		coding.NewExecuteCommandTool(guard),
		coding.NewAnalyzeDocumentTool(guard, provider),
	}

	for _, tool := range codingTools {
		if regErr := ag.RegisterTool(tool); regErr != nil {
			return fmt.Errorf("failed to register tool: %w", regErr)
		}
	}

	// Register scratchpad tools
	scratchpadTools := []tools.Tool{
		scratchpad.NewAddNoteTool(notesManager),
		scratchpad.NewListNotesTool(notesManager),
		scratchpad.NewSearchNotesTool(notesManager),
		scratchpad.NewListTagsTool(notesManager),
		scratchpad.NewScratchNoteTool(notesManager),
		scratchpad.NewUpdateNoteTool(notesManager),
	}

	for _, tool := range scratchpadTools {
		if regErr := ag.RegisterTool(tool); regErr != nil {
			return fmt.Errorf("failed to register scratchpad tool: %w", regErr)
		}
	}

	// Register custom tool management tools
	customTools := []tools.Tool{
		custom.NewCreateCustomToolTool(),
		custom.NewRunCustomToolTool(guard),
	}

	for _, tool := range customTools {
		if regErr := ag.RegisterTool(tool); regErr != nil {
			return fmt.Errorf("failed to register custom tool: %w", regErr)
		}
	}

	// Register browser tools using the browser registry
	browserManager := browser.NewSessionManager()
	browserRegistry := browser.NewToolRegistry(browserManager)
	browserRegistry.SetLLMProvider(provider) // Enable AI-powered browser tools
	browserTools := browserRegistry.RegisterTools()

	for _, tool := range browserTools {
		if regErr := ag.RegisterTool(tool); regErr != nil {
			return fmt.Errorf("failed to register browser tool: %w", regErr)
		}
	}

	// Create and run executor
	return runExecutor(ctx, ag, execConfig)
}

// loadAndValidateConfig loads and validates headless configuration
func loadAndValidateConfig(config *Config) (*headless.Config, error) {
	var execConfig *headless.Config
	var err error

	if config.HeadlessConfig != "" {
		execConfig, err = loadHeadlessConfigFromFile(config.HeadlessConfig)
		if err != nil {
			return nil, fmt.Errorf("failed to load headless config: %w", err)
		}
	} else {
		execConfig = headless.DefaultConfig()
		execConfig.WorkspaceDir = config.WorkspaceDir
		return nil, fmt.Errorf("headless mode requires a configuration file (use -headless-config flag)")
	}

	// Override workspace from CLI if provided
	if config.WorkspaceDir != "." {
		execConfig.WorkspaceDir = config.WorkspaceDir
	}

	// Validate configuration
	if validationErr := execConfig.Validate(); validationErr != nil {
		return nil, fmt.Errorf("invalid headless configuration: %w", validationErr)
	}

	return execConfig, nil
}

// loadHeadlessConfigFromFile loads headless configuration from a YAML file
func loadHeadlessConfigFromFile(path string) (*headless.Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	config := headless.DefaultConfig()
	if unmarshalErr := yaml.Unmarshal(data, config); unmarshalErr != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", unmarshalErr)
	}

	// Store the config file path as-is (relative or absolute)
	// If it's in the workspace, it will be excluded from commits
	config.ConfigFilePath = path

	return config, nil
}

// runExecutor creates and runs the headless executor
func runExecutor(ctx context.Context, ag *agent.DefaultAgent, execConfig *headless.Config) error {
	executor, err := headless.NewExecutor(ag, execConfig)
	if err != nil {
		return fmt.Errorf("failed to create executor: %w", err)
	}

	// Apply timeout if configured
	if execConfig.Constraints.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, execConfig.Constraints.Timeout)
		defer cancel()
	}

	// Run execution
	cmdLog.Infof("Starting headless execution...")
	cmdLog.Infof("Task: %s", execConfig.Task)
	cmdLog.Infof("Mode: %s", execConfig.Mode)
	cmdLog.Infof("Workspace: %s", execConfig.WorkspaceDir)

	startTime := time.Now()
	if runErr := executor.Run(ctx); runErr != nil {
		return fmt.Errorf("execution failed: %w", runErr)
	}

	duration := time.Since(startTime)
	cmdLog.Infof("Execution completed successfully in %s", duration)
	return nil
}

// composeHeadlessSystemPrompt creates a system prompt for headless execution
func composeHeadlessSystemPrompt(mode headless.ExecutionMode) string {
	basePrompt := composeSystemPrompt()

	modeGuidance := ""
	switch mode {
	case headless.ModeReadOnly:
		modeGuidance = `

# HEADLESS MODE: READ-ONLY

You are operating in READ-ONLY headless mode. Your mission is to analyze and report, NOT to modify code.

**CRITICAL CONSTRAINTS:**
- You MUST NOT modify any files (no write_file, no apply_diff)
- You MUST NOT execute commands that modify the workspace
- You MUST only use read operations: read_file, list_files, search_files
- Focus on analysis, documentation, and recommendations

**Your Task:**
Provide a comprehensive analysis report including your findings, observations, and recommendations.
Use task_completion to present your final report when analysis is complete.`

	case headless.ModeWrite:
		modeGuidance = `

# HEADLESS MODE: WRITE (Autonomous)

You are operating in autonomous WRITE mode. You have full coding permissions but must work within safety constraints.

**CRITICAL INSTRUCTIONS:**
- Work autonomously - no user interaction available (ask_question and converse are disabled)
- Make incremental, well-tested changes
- Verify your changes work before completing
- Use task_completion when you've successfully completed the task
- If you encounter blockers you cannot resolve autonomously, document them in task_completion

**Safety Constraints:**
You are subject to file modification limits and other safety constraints. Work efficiently within these bounds.`
	}

	return basePrompt + modeGuidance
}
