package runtime

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/entrhq/forge/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBuild_UsesResolvedAuth(t *testing.T) {
	initTestConfig(t, `{"version":"1.0","sections":{"llm":{"provider":"openai","model":"file-model","base_url":"https://api.openai.com/v1"}}}`)

	selection, err := ResolveSelection(SelectionOptions{DefaultModel: "default-model"})
	require.NoError(t, err)

	resolved, err := Build(context.Background(), selection, APIKeyAuth{Key: "resolved-key"})
	require.NoError(t, err)

	assert.Equal(t, ProviderOpenAI, resolved.Selection.Provider.ProviderID)
	assert.Equal(t, "file-model", resolved.Selection.Model.ModelID)
	key, ok := resolved.Auth.TryAPIKey()
	require.True(t, ok)
	assert.Equal(t, "resolved-key", key)
}

func TestBuild_AllowsExplicitProviderWithCustomBaseURL(t *testing.T) {
	initTestConfig(t, `{"version":"1.0","sections":{"llm":{"api_key":"file-key"}}}`)

	providerID := ProviderOpenAI
	baseURL := "https://custom.example.com/v1"

	selection, err := ResolveSelection(SelectionOptions{
		ExplicitProviderID: &providerID,
		ExplicitBaseURL:    &baseURL,
		DefaultModel:       "default-model",
	})
	require.NoError(t, err)

	resolved, err := Build(context.Background(), selection, APIKeyAuth{Key: "resolved-key"})
	require.NoError(t, err)
	assert.Equal(t, ProviderOpenAI, resolved.Selection.Provider.ProviderID)
	assert.Equal(t, baseURL, resolved.Selection.Provider.BaseURL)
}

func TestResolveSelection_DerivesProviderFromBaseURLPresence(t *testing.T) {
	initTestConfig(t, `{"version":"1.0","sections":{"llm":{"api_key":"file-key"}}}`)

	t.Run("empty base URL keeps openai", func(t *testing.T) {
		selection, err := ResolveSelection(SelectionOptions{DefaultModel: "default-model"})
		require.NoError(t, err)
		assert.Equal(t, ProviderOpenAI, selection.Provider.ProviderID)
		assert.Equal(t, "default-model", selection.Model.ModelID)
	})

	t.Run("default OpenAI URL maps to openai_compatible when explicitly provided", func(t *testing.T) {
		t.Setenv("FORGE_BASE_URL", "HTTPS://API.OPENAI.COM:443/v1///?unused=yes")

		selection, err := ResolveSelection(SelectionOptions{DefaultModel: "default-model"})
		require.NoError(t, err)
		assert.Equal(t, ProviderOpenAICompatible, selection.Provider.ProviderID)
		assert.Equal(t, "default-model", selection.Model.ModelID)
	})

	t.Run("custom URL maps to openai_compatible", func(t *testing.T) {
		t.Setenv("FORGE_BASE_URL", "https://compat.example.com/v1")

		selection, err := ResolveSelection(SelectionOptions{DefaultModel: "default-model"})
		require.NoError(t, err)
		assert.Equal(t, ProviderOpenAICompatible, selection.Provider.ProviderID)
	})
}

func TestOpenAICompatibleBackend_AuthScopeKeyCanonicalizesBaseURL(t *testing.T) {
	backend := openAIBackend{id: ProviderOpenAICompatible}

	scopeKey, err := backend.AuthScopeKey(ProviderConfig{
		ProviderID: ProviderOpenAICompatible,
		BaseURL:    "HTTPS://Example.COM:443/v1///?foo=bar#frag",
	})
	require.NoError(t, err)
	assert.Equal(t, "openai_compatible|https://example.com/v1", scopeKey)
}

func TestFormatActivationError_UsesStructuredSetupFields(t *testing.T) {
	msg := FormatActivationError(fmt.Errorf("wrap: %w", &SetupError{
		Code:     ErrorCodeMissingConfig,
		Message:  "no auth material configured",
		Guidance: "configure credentials before retrying",
	}))

	assert.Equal(t, "runtime setup failure [missing_config]: no auth material configured. Guidance: configure credentials before retrying", msg)
}

func initTestConfig(t *testing.T, contents string) {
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
	err := os.WriteFile(configPath, []byte(contents), 0600)
	require.NoError(t, err)
	require.NoError(t, config.Initialize(configPath))
}
