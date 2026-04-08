package bootstrap

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/entrhq/forge/pkg/config"
	"github.com/entrhq/forge/pkg/llm/openaiauth"
	llmruntime "github.com/entrhq/forge/pkg/llm/runtime"
	"github.com/entrhq/forge/pkg/llm/setupstate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCoordinatorResolveRuntime_RespectsPrecedence(t *testing.T) {
	initBootstrapConfig(t, `{"version":"1.0","sections":{"llm":{"provider":"openai","model":"file-model","base_url":"https://api.openai.com/v1","api_key":"file-key"}}}`)

	t.Setenv("FORGE_PROVIDER", llmruntime.ProviderOpenAICompatible)
	t.Setenv("FORGE_BASE_URL", "https://env.example.com/v1")
	t.Setenv("FORGE_MODEL", "env-model")
	t.Setenv("FORGE_API_KEY", "env-key")

	coordinator := newTestCoordinator(t)
	cliModel := "cli-model"
	cliAPIKey := "cli-key"

	resolved, err := coordinator.ResolveRuntime(context.Background(), RuntimeOptions{
		Selection: llmruntime.SelectionOptions{
			ExplicitModelID: &cliModel,
			DefaultModel:    "default-model",
		},
		ExplicitAPIKey: &cliAPIKey,
	})
	require.NoError(t, err)

	assert.Equal(t, llmruntime.ProviderOpenAICompatible, resolved.Selection.Provider.ProviderID)
	assert.Equal(t, "https://env.example.com/v1", resolved.Selection.Provider.BaseURL)
	assert.Equal(t, "cli-model", resolved.Selection.Model.ModelID)
	key, ok := resolved.Auth.TryAPIKey()
	require.True(t, ok)
	assert.Equal(t, "cli-key", key)
}

func TestCoordinatorResolve_UsesStoredSetupStateWhenNoHigherPrecedenceExists(t *testing.T) {
	initBootstrapConfig(t, `{"version":"1.0","sections":{"llm":{"provider":"openai","model":"file-model"}}}`)

	metadata := setupstate.NewFileMetadataStore(filepath.Join(t.TempDir(), "setup.json"))
	secrets := setupstate.NewFileSecretStore(filepath.Join(t.TempDir(), "secrets"))
	coordinator := NewCoordinator(metadata, secrets)

	selection := llmruntime.RuntimeSelection{
		Provider: llmruntime.ProviderConfig{ProviderID: llmruntime.ProviderOpenAI},
		Model:    llmruntime.ModelSelection{ModelID: "file-model"},
	}
	scopeKey, err := llmruntime.ResolveBackend(llmruntime.ProviderOpenAI)
	require.NoError(t, err)
	authScopeKey, err := scopeKey.AuthScopeKey(selection.Provider)
	require.NoError(t, err)

	require.NoError(t, metadata.SaveAuthState(setupstate.StoredAuthState{
		ProviderID:   llmruntime.ProviderOpenAI,
		AuthScopeKey: authScopeKey,
		MethodID:     llmruntime.AuthMethodAPIKey,
		FlowID:       openaiauth.FlowManualAPIKey,
		SecretRef:    "primary",
	}))
	require.NoError(t, secrets.SaveFlowSecrets(llmruntime.ProviderOpenAI, openaiauth.FlowManualAPIKey, "primary", map[string]any{
		"api_key": "stored-key",
	}))

	auth, err := coordinator.Resolve(context.Background(), selection, false, RuntimeOptions{})
	require.NoError(t, err)
	key, ok := auth.TryAPIKey()
	require.True(t, ok)
	assert.Equal(t, "stored-key", key)
}

func TestCoordinatorResolve_ReturnsMethodMismatchForStoredScopeMismatch(t *testing.T) {
	initBootstrapConfig(t, `{"version":"1.0","sections":{"llm":{"provider":"openai"}}}`)

	metadata := setupstate.NewFileMetadataStore(filepath.Join(t.TempDir(), "setup.json"))
	secrets := setupstate.NewFileSecretStore(filepath.Join(t.TempDir(), "secrets"))
	coordinator := NewCoordinator(metadata, secrets)

	require.NoError(t, metadata.SaveAuthState(setupstate.StoredAuthState{
		ProviderID:   llmruntime.ProviderOpenAI,
		AuthScopeKey: "openai|https://different.example.com/v1",
		MethodID:     llmruntime.AuthMethodAPIKey,
		FlowID:       openaiauth.FlowManualAPIKey,
		SecretRef:    "primary",
	}))
	require.NoError(t, secrets.SaveFlowSecrets(llmruntime.ProviderOpenAI, openaiauth.FlowManualAPIKey, "primary", map[string]any{
		"api_key": "stored-key",
	}))

	selection := llmruntime.RuntimeSelection{
		Provider: llmruntime.ProviderConfig{ProviderID: llmruntime.ProviderOpenAI},
		Model:    llmruntime.ModelSelection{ModelID: "file-model"},
	}
	_, err := coordinator.Resolve(context.Background(), selection, false, RuntimeOptions{})
	require.Error(t, err)

	var setupErr *llmruntime.SetupError
	require.ErrorAs(t, err, &setupErr)
	assert.Equal(t, llmruntime.ErrorCodeMethodMismatch, setupErr.Code)
}

func TestCoordinatorResolve_ReturnsMethodMismatchForStoredProviderMismatch(t *testing.T) {
	initBootstrapConfig(t, `{"version":"1.0","sections":{"llm":{"provider":"openai"}}}`)

	metadata := setupstate.NewFileMetadataStore(filepath.Join(t.TempDir(), "setup.json"))
	secrets := setupstate.NewFileSecretStore(filepath.Join(t.TempDir(), "secrets"))
	coordinator := NewCoordinator(metadata, secrets)

	require.NoError(t, metadata.SaveAuthState(setupstate.StoredAuthState{
		ProviderID:   llmruntime.ProviderOpenAICompatible,
		AuthScopeKey: "openai_compatible|https://router.example.com/v1",
		MethodID:     llmruntime.AuthMethodAPIKey,
		FlowID:       openaiauth.FlowManualAPIKey,
		SecretRef:    "primary",
	}))
	require.NoError(t, secrets.SaveFlowSecrets(llmruntime.ProviderOpenAICompatible, openaiauth.FlowManualAPIKey, "primary", map[string]any{
		"api_key": "stored-key",
	}))

	selection := llmruntime.RuntimeSelection{
		Provider: llmruntime.ProviderConfig{ProviderID: llmruntime.ProviderOpenAI},
		Model:    llmruntime.ModelSelection{ModelID: "file-model"},
	}
	_, err := coordinator.Resolve(context.Background(), selection, false, RuntimeOptions{})
	require.Error(t, err)

	var setupErr *llmruntime.SetupError
	require.ErrorAs(t, err, &setupErr)
	assert.Equal(t, llmruntime.ErrorCodeMethodMismatch, setupErr.Code)
}

func TestCoordinatorResolve_UsesStoredSetupStatePerAuthScope(t *testing.T) {
	initBootstrapConfig(t, `{"version":"1.0","sections":{"llm":{"provider":"openai_compatible","model":"file-model"}}}`)

	metadata := setupstate.NewFileMetadataStore(filepath.Join(t.TempDir(), "setup.json"))
	secrets := setupstate.NewFileSecretStore(filepath.Join(t.TempDir(), "secrets"))
	coordinator := NewCoordinator(metadata, secrets)

	scopeA := llmruntime.RuntimeSelection{
		Provider: llmruntime.ProviderConfig{
			ProviderID: llmruntime.ProviderOpenAICompatible,
			BaseURL:    "https://router-a.example.com/v1",
		},
		Model: llmruntime.ModelSelection{ModelID: "file-model"},
	}
	scopeB := llmruntime.RuntimeSelection{
		Provider: llmruntime.ProviderConfig{
			ProviderID: llmruntime.ProviderOpenAICompatible,
			BaseURL:    "https://router-b.example.com/v1",
		},
		Model: llmruntime.ModelSelection{ModelID: "file-model"},
	}

	backend, err := llmruntime.ResolveBackend(llmruntime.ProviderOpenAICompatible)
	require.NoError(t, err)
	scopeKeyA, err := backend.AuthScopeKey(scopeA.Provider)
	require.NoError(t, err)
	scopeKeyB, err := backend.AuthScopeKey(scopeB.Provider)
	require.NoError(t, err)

	require.NoError(t, metadata.SaveAuthState(setupstate.StoredAuthState{
		ProviderID:   llmruntime.ProviderOpenAICompatible,
		AuthScopeKey: scopeKeyA,
		MethodID:     llmruntime.AuthMethodAPIKey,
		FlowID:       openaiauth.FlowManualAPIKey,
		SecretRef:    "scope-a",
	}))
	require.NoError(t, metadata.SaveAuthState(setupstate.StoredAuthState{
		ProviderID:   llmruntime.ProviderOpenAICompatible,
		AuthScopeKey: scopeKeyB,
		MethodID:     llmruntime.AuthMethodAPIKey,
		FlowID:       openaiauth.FlowManualAPIKey,
		SecretRef:    "scope-b",
	}))
	require.NoError(t, secrets.SaveFlowSecrets(llmruntime.ProviderOpenAICompatible, openaiauth.FlowManualAPIKey, "scope-a", map[string]any{
		"api_key": "stored-key-a",
	}))
	require.NoError(t, secrets.SaveFlowSecrets(llmruntime.ProviderOpenAICompatible, openaiauth.FlowManualAPIKey, "scope-b", map[string]any{
		"api_key": "stored-key-b",
	}))

	authA, err := coordinator.Resolve(context.Background(), scopeA, false, RuntimeOptions{})
	require.NoError(t, err)
	keyA, ok := authA.TryAPIKey()
	require.True(t, ok)
	assert.Equal(t, "stored-key-a", keyA)

	authB, err := coordinator.Resolve(context.Background(), scopeB, false, RuntimeOptions{})
	require.NoError(t, err)
	keyB, ok := authB.TryAPIKey()
	require.True(t, ok)
	assert.Equal(t, "stored-key-b", keyB)
}

func initBootstrapConfig(t *testing.T, contents string) {
	t.Helper()

	for _, key := range []string{
		"FORGE_PROVIDER",
		"FORGE_MODEL",
		"FORGE_BASE_URL",
		"FORGE_API_KEY",
		"OPENAI_BASE_URL",
		"OPENAI_API_KEY",
	} {
		_ = os.Unsetenv(key)
	}

	configPath := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(configPath, []byte(contents), 0600))
	require.NoError(t, config.Initialize(configPath))
}

func newTestCoordinator(t *testing.T) *Coordinator {
	t.Helper()
	return NewCoordinator(
		setupstate.NewFileMetadataStore(filepath.Join(t.TempDir(), "setup.json")),
		setupstate.NewFileSecretStore(filepath.Join(t.TempDir(), "secrets")),
	)
}
