// Package main provides the Forge headless executor for CI/CD automation.
// This enables Forge to run autonomously in non-interactive environments
// with safety constraints, quality gates, and automatic git operations.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"
	"time"

	"path/filepath"

	"github.com/entrhq/forge/pkg/agent"
	agentcontext "github.com/entrhq/forge/pkg/agent/context"
	"github.com/entrhq/forge/pkg/agent/longtermmemory"
	"github.com/entrhq/forge/pkg/agent/longtermmemory/capture"
	"github.com/entrhq/forge/pkg/agent/longtermmemory/retrieval"
	"github.com/entrhq/forge/pkg/agent/memory/notes"
	"github.com/entrhq/forge/pkg/agent/tools"
	appconfig "github.com/entrhq/forge/pkg/config"
	"github.com/entrhq/forge/pkg/executor/headless"
	"github.com/entrhq/forge/pkg/llm"
	llmbootstrap "github.com/entrhq/forge/pkg/llm/bootstrap"
	llmruntime "github.com/entrhq/forge/pkg/llm/runtime"
	"github.com/entrhq/forge/pkg/logging"
	"github.com/entrhq/forge/pkg/security/workspace"
	"github.com/entrhq/forge/pkg/tools/browser"
	"github.com/entrhq/forge/pkg/tools/coding"
	"github.com/entrhq/forge/pkg/tools/scratchpad"
	"gopkg.in/yaml.v3"
)

const (
	version      = "0.1.0"
	defaultModel = "anthropic/claude-sonnet-4.5"

	// Context management defaults for headless execution
	defaultMaxTokens       = 100000 // Conservative limit with headroom for 128K context
	defaultToolCallAge     = 20     // Tool calls must be 20+ messages old to enter buffer
	defaultMinToolCalls    = 10     // Minimum 10 tool calls in buffer before summarizing
	defaultMaxToolCallDist = 40     // Force summarization if any tool call is 40+ messages old

	// Threshold summarization defaults (strategy 2: half-compaction when context is near full)
	defaultThresholdTrigger = 80.0 // Fire when context usage reaches 80% of the token limit

	// Goal-batch compaction defaults (strategy 3: compact old completed turns into goal-batch blocks)
	defaultGoalBatchTurnsOld = 20 // Turns must be 20+ messages old to be eligible for compaction
	defaultGoalBatchMinTurns = 3  // Minimum 3 complete turns before triggering compaction
	defaultGoalBatchMaxTurns = 6  // Compact at most 6 turns per LLM call
)

// CLIConfig holds command-line configuration
type CLIConfig struct {
	Provider    *string
	APIKey      *string
	BaseURL     *string
	Model       *string
	ConfigFile  string
	Task        string
	Workspace   string
	Mode        string
	Timeout     time.Duration
	OutputFile  string
	ShowVersion bool
}

func main() {
	// Parse command line flags
	config := parseFlags()

	// Show version if requested
	if config.ShowVersion {
		fmt.Printf("Forge Headless v%s\n", version)
		return
	}

	// Create context with signal handling
	ctx, cancel := context.WithCancel(context.Background())

	// Set up signal handling for graceful shutdown
	sigChan := make(chan os.Signal, 1)
	signal.Notify(sigChan, os.Interrupt, syscall.SIGTERM)
	go func() {
		<-sigChan
		fmt.Println("\n\nShutting down gracefully...")
		cancel()
	}()

	// Run the headless executor
	if err := run(ctx, config); err != nil {
		cancel() // Cancel context before exiting
		log.Printf("Execution failed: %s", llmruntime.FormatActivationError(err))
		os.Exit(1)
	}
	cancel() // Clean up context on success
}

// parseFlags parses command line flags
func parseFlags() *CLIConfig {
	config := &CLIConfig{}

	var provider, apiKey, baseURL, model string

	flag.StringVar(&provider, "provider", "", "Runtime provider backend (or set FORGE_PROVIDER)")
	flag.StringVar(&apiKey, "api-key", "", "Runtime API key (or set FORGE_API_KEY / OPENAI_API_KEY)")
	flag.StringVar(&baseURL, "base-url", "", "Runtime base URL (or set FORGE_BASE_URL / OPENAI_BASE_URL)")
	flag.StringVar(&model, "model", "", "LLM model to use (or set FORGE_MODEL)")
	flag.StringVar(&config.ConfigFile, "config", "", "Path to configuration file (YAML)")
	flag.StringVar(&config.Task, "task", "", "Task description (required if no config file)")
	flag.StringVar(&config.Workspace, "workspace", ".", "Workspace directory")
	flag.StringVar(&config.Mode, "mode", "write", "Execution mode: read-only or write")
	flag.DurationVar(&config.Timeout, "timeout", 5*time.Minute, "Execution timeout")
	flag.StringVar(&config.OutputFile, "output", "execution-summary.json", "Output file for execution summary")
	flag.BoolVar(&config.ShowVersion, "version", false, "Show version and exit")

	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "Forge Headless - Autonomous Coding Agent for CI/CD\n\n")
		fmt.Fprintf(os.Stderr, "Usage: forge-headless [options]\n\n")
		fmt.Fprintf(os.Stderr, "Options:\n")
		flag.PrintDefaults()
		fmt.Fprintf(os.Stderr, "\nExamples:\n")
		fmt.Fprintf(os.Stderr, "  # Run with inline task\n")
		fmt.Fprintf(os.Stderr, "  forge-headless -task \"Fix all linting errors\"\n\n")
		fmt.Fprintf(os.Stderr, "  # Run with config file\n")
		fmt.Fprintf(os.Stderr, "  forge-headless -config forge-headless.yaml\n\n")
		fmt.Fprintf(os.Stderr, "  # Read-only mode\n")
		fmt.Fprintf(os.Stderr, "  forge-headless -task \"Analyze code coverage\" -mode read-only\n\n")
	}

	flag.Parse()

	flagWasSet := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) {
		flagWasSet[f.Name] = true
	})

	if flagWasSet["provider"] {
		config.Provider = &provider
	}
	if flagWasSet["api-key"] {
		config.APIKey = &apiKey
	}
	if flagWasSet["base-url"] {
		config.BaseURL = &baseURL
	}
	if flagWasSet["model"] {
		config.Model = &model
	}

	return config
}

// run executes the headless mode
//
//nolint:gocyclo
func run(ctx context.Context, cliConfig *CLIConfig) error {
	// Load or create execution configuration
	execConfig, err := loadConfig(cliConfig)
	if err != nil {
		return fmt.Errorf("failed to load configuration: %w", err)
	}

	// Validate configuration
	if validationErr := execConfig.Validate(); validationErr != nil {
		return fmt.Errorf("invalid configuration: %w", validationErr)
	}

	// Initialize global configuration
	if initErr := appconfig.Initialize(""); initErr != nil {
		return fmt.Errorf("failed to initialize configuration: %w", initErr)
	}

	runtimeOptions := llmbootstrap.RuntimeOptions{
		Selection: llmbootstrap.SelectionOptions{
			ExplicitProviderID: cliConfig.Provider,
			ExplicitBaseURL:    cliConfig.BaseURL,
			ExplicitModelID:    cliConfig.Model,
			DefaultModel:       defaultModel,
		},
		ExplicitAPIKey: cliConfig.APIKey,
	}

	resolvedRuntime, err := llmbootstrap.ResolveRuntime(ctx, runtimeOptions)
	if err != nil {
		return fmt.Errorf("failed to resolve LLM runtime: %w", err)
	}
	provider := resolvedRuntime.Provider

	// Create context manager for long-running autonomous tasks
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
	// NewEmbedder returns (nil, nil) when embedding is unconfigured.
	var embedder llm.Embedder
	if memoryCfg := appconfig.GetMemory(); memoryCfg != nil && memoryCfg.IsEnabled() {
		embeddingAPIKey := memoryCfg.GetEmbeddingAPIKey()
		if embeddingAPIKey == "" {
			embeddingAPIKey = os.Getenv("EMBEDDING_API_KEY")
		}
		if embeddingAPIKey == "" {
			if key, ok := resolvedRuntime.Auth.TryAPIKey(); ok {
				embeddingAPIKey = key
			}
		}
		var embedErr error
		embedder, embedErr = llm.NewEmbedder(memoryCfg, embeddingAPIKey)
		if embedErr != nil {
			log.Printf("memory retrieval disabled: embedding provider error: %v", embedErr)
			embedder = nil
		}
	}

	// Initialize long-term memory capture pipeline and retrieval engine.
	var capturePipeline *capture.Pipeline
	var retrievalEngine *retrieval.Engine
	if memoryCfg := appconfig.GetMemory(); memoryCfg != nil && memoryCfg.IsEnabled() {
		classifierModel := memoryCfg.GetClassifierModel()
		if classifierModel != "" {
			memHomeDir, homeErr := os.UserHomeDir()
			if homeErr != nil {
				log.Printf("memory: long-term capture disabled — cannot determine home dir: %v", homeErr)
			} else {
				repoMemDir := filepath.Join(execConfig.WorkspaceDir, ".forge", "memories")
				userMemDir := filepath.Join(memHomeDir, ".forge", "memories")
				memStore, storeErr := longtermmemory.NewFileStore(repoMemDir, userMemDir)
				if storeErr != nil {
					log.Printf("memory: long-term capture disabled — storage error: %v", storeErr)
				} else {
					rebuildFn := func() {}
					if embedder != nil && memoryCfg.GetHypothesisModel() != "" {
						memLog, _ := logging.NewLogger("headless-retrieval")
						retrievalCfg := retrieval.Config{
							HypothesisProvider:   provider,
							HypothesisModel:      memoryCfg.GetHypothesisModel(),
							HypothesisCount:      memoryCfg.GetRetrievalHypothesisCount(),
							TopK:                 memoryCfg.GetRetrievalTopK(),
							HopDepth:             memoryCfg.GetRetrievalHopDepth(),
							InjectionTokenBudget: memoryCfg.GetInjectionTokenBudget(),
						}
						retrievalEngine = retrieval.New(memStore, embedder, retrievalCfg, memLog)
						retrievalEngine.Start(ctx)
						rebuildFn = retrievalEngine.Rebuild
						log.Printf("memory: retrieval engine started (top_k=%d, hop_depth=%d)",
							memoryCfg.GetRetrievalTopK(), memoryCfg.GetRetrievalHopDepth())
					}
					memLog, _ := logging.NewLogger("headless-capture")
					capturePipeline = capture.NewPipeline(provider, classifierModel, memStore, rebuildFn, memLog)
					capturePipeline.Start(ctx)
					log.Printf("memory: long-term capture pipeline started")
				}
			}
		}
	}

	// Create workspace security guard
	guard, err := workspace.NewGuard(execConfig.WorkspaceDir)
	if err != nil {
		return fmt.Errorf("failed to create workspace guard: %w", err)
	}

	// Compose the headless system prompt with mode-specific guidance
	systemPrompt := composeHeadlessSystemPrompt(execConfig.Mode)

	// Create notes manager for scratchpad
	notesManager := notes.NewManager()

	// Create agent with headless system prompt, disabled interactive tools, context management, and shared notes manager
	agentOpts := []agent.AgentOption{
		agent.WithCustomInstructions(systemPrompt),
		agent.WithDisabledTools("ask_question", "converse"),
		agent.WithContextManager(contextManager),
		agent.WithNotesManager(notesManager),
		agent.WithEmbedder(embedder),
		agent.WithRetrievalEngine(retrievalEngine),
	}
	if capturePipeline != nil {
		agentOpts = append(agentOpts, agent.WithCapturePipeline(capturePipeline))
	}
	ag := agent.NewDefaultAgent(provider, agentOpts...)

	// Register coding tools with workspace guard, filtered by constraints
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
		// Filter tools based on allowed_tools constraint
		if !execConfig.Constraints.ShouldRegisterTool(tool.Name()) {
			continue
		}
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

	// Register browser tools using the browser registry
	browserManager := browser.NewSessionManager()
	browserRegistry := browser.NewToolRegistry(browserManager)
	browserRegistry.SetLLMProvider(provider) // Enable AI-powered browser tools
	browserTools := browserRegistry.RegisterTools()

	for _, tool := range browserTools {
		// Filter tools based on allowed_tools constraint
		if !execConfig.Constraints.ShouldRegisterTool(tool.Name()) {
			continue
		}
		if regErr := ag.RegisterTool(tool); regErr != nil {
			return fmt.Errorf("failed to register browser tool: %w", regErr)
		}
	}

	// Create headless executor with configured agent
	executor, err := headless.NewExecutor(ag, execConfig)
	if err != nil {
		return fmt.Errorf("failed to create executor: %w", err)
	}

	// Apply timeout if specified
	if cliConfig.Timeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cliConfig.Timeout)
		defer cancel()
	}

	// Run execution
	log.Printf("Starting headless execution...")
	log.Printf("Task: %s", execConfig.Task)
	log.Printf("Mode: %s", execConfig.Mode)
	log.Printf("Workspace: %s", execConfig.WorkspaceDir)

	if err := executor.Run(ctx); err != nil {
		return fmt.Errorf("execution failed: %w", err)
	}

	log.Printf("Execution completed successfully")
	return nil
}

// loadConfig loads execution configuration from file or CLI arguments
func loadConfig(cliConfig *CLIConfig) (*headless.Config, error) {
	// If config file is provided, load from file
	if cliConfig.ConfigFile != "" {
		return loadConfigFromFile(cliConfig.ConfigFile)
	}

	// Otherwise, create config from CLI arguments
	if cliConfig.Task == "" {
		return nil, fmt.Errorf("task is required when not using a config file")
	}

	config := headless.DefaultConfig()
	config.Task = cliConfig.Task
	config.WorkspaceDir = cliConfig.Workspace
	config.Constraints.Timeout = cliConfig.Timeout

	// Set execution mode
	switch cliConfig.Mode {
	case "read-only":
		config.Mode = headless.ModeReadOnly
	case "write":
		config.Mode = headless.ModeWrite
	default:
		return nil, fmt.Errorf("invalid mode: %s (must be 'read-only' or 'write')", cliConfig.Mode)
	}

	return config, nil
}

// loadConfigFromFile loads configuration from a YAML file
func loadConfigFromFile(path string) (*headless.Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("failed to read config file: %w", err)
	}

	config := headless.DefaultConfig()
	if err := yaml.Unmarshal(data, config); err != nil {
		return nil, fmt.Errorf("failed to parse config file: %w", err)
	}

	// Store the config file path so it can be excluded from commits
	config.ConfigFilePath = path

	return config, nil
}
