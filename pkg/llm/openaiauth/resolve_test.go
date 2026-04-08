package openaiauth

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/entrhq/forge/pkg/config"
	llmruntime "github.com/entrhq/forge/pkg/llm/runtime"
	"github.com/entrhq/forge/pkg/llm/setupstate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type failingMetadataStore struct{}

func (failingMetadataStore) LoadAuthState(string) (*setupstate.StoredAuthState, error) {
	return nil, assert.AnError
}

func (failingMetadataStore) SaveAuthState(setupstate.StoredAuthState) error {
	return nil
}

func (failingMetadataStore) DeleteAuthState(string) error {
	return nil
}

func (failingMetadataStore) HasAnyAuthState() (bool, error) {
	return false, assert.AnError
}

type staticMetadataStore struct {
	state  *setupstate.StoredAuthState
	hasAny bool
}

func (s staticMetadataStore) LoadAuthState(string) (*setupstate.StoredAuthState, error) {
	return s.state, nil
}

func (s staticMetadataStore) SaveAuthState(setupstate.StoredAuthState) error {
	return nil
}

func (s staticMetadataStore) DeleteAuthState(string) error {
	return nil
}

func (s staticMetadataStore) HasAnyAuthState() (bool, error) {
	return s.hasAny, nil
}

type staticSecretStore struct {
	secrets map[string]any
}

func (s staticSecretStore) LoadFlowSecrets(string, string, string) (map[string]any, error) {
	return s.secrets, nil
}

func (s staticSecretStore) SaveFlowSecrets(string, string, string, map[string]any) error {
	return nil
}

func (s staticSecretStore) DeleteFlowSecrets(string, string, string) error {
	return nil
}

func TestResolveAuth_ExplicitAPIKeyBypassesMetadataFailure(t *testing.T) {
	initOpenAIAuthConfig(t, `{"version":"1.0","sections":{"llm":{"provider":"openai","model":"gpt-test"}}}`)

	explicitKey := "cli-key"
	auth, err := ResolveAuth(context.Background(), llmruntime.RuntimeSelection{
		Provider: llmruntime.ProviderConfig{ProviderID: llmruntime.ProviderOpenAI},
		Model:    llmruntime.ModelSelection{ModelID: "gpt-test"},
	}, failingMetadataStore{}, nil, Options{ExplicitAPIKey: &explicitKey})
	require.NoError(t, err)

	key, ok := auth.TryAPIKey()
	require.True(t, ok)
	assert.Equal(t, "cli-key", key)
}

func TestResolveAuth_ReturnsMethodMismatchWhenOtherStoredStateExists(t *testing.T) {
	initOpenAIAuthConfig(t, `{"version":"1.0","sections":{"llm":{"provider":"openai","model":"gpt-test"}}}`)

	_, err := ResolveAuth(context.Background(), llmruntime.RuntimeSelection{
		Provider: llmruntime.ProviderConfig{ProviderID: llmruntime.ProviderOpenAI},
		Model:    llmruntime.ModelSelection{ModelID: "gpt-test"},
	}, staticMetadataStore{hasAny: true}, nil, Options{})
	require.Error(t, err)

	var setupErr *llmruntime.SetupError
	require.ErrorAs(t, err, &setupErr)
	assert.Equal(t, llmruntime.ErrorCodeMethodMismatch, setupErr.Code)
}

func TestResolveAuth_UsesStoredAPIKeySecrets(t *testing.T) {
	initOpenAIAuthConfig(t, `{"version":"1.0","sections":{"llm":{"provider":"openai","model":"gpt-test"}}}`)

	auth, err := ResolveAuth(context.Background(), llmruntime.RuntimeSelection{
		Provider: llmruntime.ProviderConfig{ProviderID: llmruntime.ProviderOpenAI},
		Model:    llmruntime.ModelSelection{ModelID: "gpt-test"},
	}, staticMetadataStore{state: &setupstate.StoredAuthState{
		ProviderID:   llmruntime.ProviderOpenAI,
		AuthScopeKey: "openai|https://api.openai.com/v1",
		MethodID:     llmruntime.AuthMethodAPIKey,
		FlowID:       FlowManualAPIKey,
		SecretRef:    "primary",
	}}, staticSecretStore{
		secrets: map[string]any{"api_key": "stored-key"},
	}, Options{})
	require.NoError(t, err)

	key, ok := auth.TryAPIKey()
	require.True(t, ok)
	assert.Equal(t, "stored-key", key)
}

func initOpenAIAuthConfig(t *testing.T, contents string) {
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
