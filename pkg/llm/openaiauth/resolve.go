package openaiauth

import (
	"context"
	"fmt"
	"os"

	"github.com/entrhq/forge/pkg/config"
	llmruntime "github.com/entrhq/forge/pkg/llm/runtime"
	"github.com/entrhq/forge/pkg/llm/setupstate"
)

const FlowManualAPIKey = "manual_api_key"

type Options struct {
	ExplicitAPIKey *string
}

// ResolveAuth applies OpenAI-family auth precedence for supported backends.
// Auth interpretation stays provider-owned here rather than in generic
// bootstrap code.
func ResolveAuth(
	_ context.Context,
	selection llmruntime.RuntimeSelection,
	metadata setupstate.MetadataStore,
	secrets setupstate.SecretStore,
	opts Options,
) (llmruntime.AuthResolution, error) {
	backend, err := llmruntime.ResolveBackend(selection.Provider.ProviderID)
	if err != nil {
		return nil, err
	}
	scopeKey, err := backend.AuthScopeKey(selection.Provider)
	if err != nil {
		return nil, err
	}

	if opts.ExplicitAPIKey != nil {
		return llmruntime.APIKeyAuth{Key: *opts.ExplicitAPIKey}, nil
	}
	if value, ok := os.LookupEnv("FORGE_API_KEY"); ok {
		return llmruntime.APIKeyAuth{Key: value}, nil
	}
	if value, ok := os.LookupEnv("OPENAI_API_KEY"); ok {
		return llmruntime.APIKeyAuth{Key: value}, nil
	}
	if llmCfg := config.GetLLM(); llmCfg != nil {
		if value := llmCfg.GetAPIKey(); value != "" {
			return llmruntime.APIKeyAuth{Key: value}, nil
		}
	}

	var storedState *setupstate.StoredAuthState
	hasOtherStoredState := false
	if metadata != nil {
		storedState, err = metadata.LoadAuthState(scopeKey)
		if err != nil {
			return nil, fmt.Errorf("failed to load setup state: %w", err)
		}
		if storedState == nil {
			hasOtherStoredState, err = metadata.HasAnyAuthState()
			if err != nil {
				return nil, fmt.Errorf("failed to inspect setup state: %w", err)
			}
		}
	}

	if storedState != nil {
		if storedState.MethodID != llmruntime.AuthMethodAPIKey {
			return nil, &llmruntime.SetupError{
				Code:     llmruntime.ErrorCodeUnavailable,
				Message:  fmt.Sprintf("stored auth method %q is not supported by this build", storedState.MethodID),
				Guidance: "re-run setup with a supported auth method",
			}
		}

		flowID := storedState.FlowID
		if flowID == "" {
			flowID = FlowManualAPIKey
		}
		if storedState.SecretRef == "" {
			return nil, &llmruntime.SetupError{
				Code:     llmruntime.ErrorCodeInvalid,
				Message:  fmt.Sprintf("stored setup state for provider %q is missing secret metadata", selection.Provider.ProviderID),
				Guidance: "repair credentials or re-run setup",
			}
		}
		if secrets == nil {
			return nil, &llmruntime.SetupError{
				Code:     llmruntime.ErrorCodeUnavailable,
				Message:  "secret store is unavailable",
				Guidance: "re-run setup after configuring secret storage support",
			}
		}
		secretMap, err := secrets.LoadFlowSecrets(selection.Provider.ProviderID, flowID, storedState.SecretRef)
		if err != nil {
			return nil, &llmruntime.SetupError{
				Code:     llmruntime.ErrorCodeInvalid,
				Message:  fmt.Sprintf("failed to load stored auth for provider %q", selection.Provider.ProviderID),
				Guidance: "repair credentials or re-run setup",
			}
		}
		apiKey, _ := secretMap["api_key"].(string)
		if apiKey == "" {
			return nil, &llmruntime.SetupError{
				Code:     llmruntime.ErrorCodeInvalid,
				Message:  fmt.Sprintf("stored auth for provider %q does not contain a reusable API key", selection.Provider.ProviderID),
				Guidance: "repair credentials or re-run setup",
			}
		}
		return llmruntime.APIKeyAuth{Key: apiKey}, nil
	}

	if hasOtherStoredState {
		return nil, &llmruntime.SetupError{
			Code:     llmruntime.ErrorCodeMethodMismatch,
			Message:  fmt.Sprintf("stored setup state exists for provider %q but not for the current runtime configuration", selection.Provider.ProviderID),
			Guidance: "re-run setup for the current provider configuration or choose a compatible auth method",
		}
	}

	return nil, &llmruntime.SetupError{
		Code:    llmruntime.ErrorCodeMissingConfig,
		Message: fmt.Sprintf("no auth material configured for provider %q", selection.Provider.ProviderID),
		Guidance: "configure an API key via --api-key, FORGE_API_KEY, OPENAI_API_KEY, " +
			"or complete setup before retrying",
	}
}
