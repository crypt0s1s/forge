package setupstate

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFileMetadataStore_SaveLoadDeleteByScope(t *testing.T) {
	store := NewFileMetadataStore(filepath.Join(t.TempDir(), "setup.json"))

	hasAny, err := store.HasAnyAuthState()
	require.NoError(t, err)
	assert.False(t, hasAny)

	state := StoredAuthState{
		ProviderID:   "openai_compatible",
		AuthScopeKey: "openai_compatible|https://router.example.com/v1",
		MethodID:     "api_key",
		FlowID:       "manual_api_key",
		SecretRef:    "primary",
	}
	require.NoError(t, store.SaveAuthState(state))

	hasAny, err = store.HasAnyAuthState()
	require.NoError(t, err)
	assert.True(t, hasAny)

	loaded, err := store.LoadAuthState(state.AuthScopeKey)
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, state, *loaded)

	require.NoError(t, store.DeleteAuthState(state.AuthScopeKey))

	hasAny, err = store.HasAnyAuthState()
	require.NoError(t, err)
	assert.False(t, hasAny)
}

func TestFileMetadataStore_LoadMigratesLegacyProviders(t *testing.T) {
	path := filepath.Join(t.TempDir(), "setup.json")
	require.NoError(t, os.WriteFile(path, []byte(`{
  "version": "1.0",
  "providers": {
    "openai|https://api.openai.com/v1": {
      "provider_id": "openai",
      "method_id": "api_key",
      "flow_id": "manual_api_key",
      "secret_ref": "primary"
    }
  }
}`), 0600))

	store := NewFileMetadataStore(path)
	loaded, err := store.LoadAuthState("openai|https://api.openai.com/v1")
	require.NoError(t, err)
	require.NotNil(t, loaded)
	assert.Equal(t, "openai|https://api.openai.com/v1", loaded.AuthScopeKey)
	assert.Equal(t, "openai", loaded.ProviderID)

	hasAny, err := store.HasAnyAuthState()
	require.NoError(t, err)
	assert.True(t, hasAny)
}

func TestFileSecretStore_SaveLoadDelete(t *testing.T) {
	store := NewFileSecretStore(filepath.Join(t.TempDir(), "secrets"))

	require.NoError(t, store.SaveFlowSecrets("openai", "manual_api_key", "primary", map[string]any{
		"api_key": "stored-key",
	}))

	secrets, err := store.LoadFlowSecrets("openai", "manual_api_key", "primary")
	require.NoError(t, err)
	assert.Equal(t, "stored-key", secrets["api_key"])

	require.NoError(t, store.DeleteFlowSecrets("openai", "manual_api_key", "primary"))

	secrets, err = store.LoadFlowSecrets("openai", "manual_api_key", "primary")
	require.NoError(t, err)
	assert.Nil(t, secrets)
}
