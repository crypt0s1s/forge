package setupstate

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
)

type StoredAuthState struct {
	ProviderID   string `json:"provider_id"`
	AuthScopeKey string `json:"auth_scope_key"`
	MethodID     string `json:"method_id"`
	FlowID       string `json:"flow_id,omitempty"`
	SecretRef    string `json:"secret_ref,omitempty"`
}

type MetadataStore interface {
	LoadAuthState(authScopeKey string) (*StoredAuthState, error)
	SaveAuthState(state StoredAuthState) error
	DeleteAuthState(authScopeKey string) error
	HasAnyAuthState() (bool, error)
}

type SecretStore interface {
	LoadFlowSecrets(providerID, flowID, ref string) (map[string]any, error)
	SaveFlowSecrets(providerID, flowID, ref string, secrets map[string]any) error
	DeleteFlowSecrets(providerID, flowID, ref string) error
}

type FileMetadataStore struct {
	path string
	mu   sync.Mutex
}

type FileSecretStore struct {
	root string
	mu   sync.Mutex
}

type metadataFile struct {
	Version         string                     `json:"version"`
	Scopes          map[string]StoredAuthState `json:"scopes"`
	LegacyProviders map[string]StoredAuthState `json:"providers,omitempty"`
}

func NewDefaultMetadataStore() (*FileMetadataStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get user home directory: %w", err)
	}
	return &FileMetadataStore{path: filepath.Join(homeDir, ".forge", "setup.json")}, nil
}

func NewDefaultSecretStore() (*FileSecretStore, error) {
	homeDir, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("failed to get user home directory: %w", err)
	}
	return &FileSecretStore{root: filepath.Join(homeDir, ".forge", "secrets")}, nil
}

func NewFileMetadataStore(path string) *FileMetadataStore {
	return &FileMetadataStore{path: path}
}

func NewFileSecretStore(root string) *FileSecretStore {
	return &FileSecretStore{root: root}
}

func (s *FileMetadataStore) LoadAuthState(authScopeKey string) (*StoredAuthState, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	file, err := s.load()
	if err != nil {
		return nil, err
	}
	state, ok := file.Scopes[authScopeKey]
	if !ok {
		return nil, nil
	}
	stateCopy := state
	return &stateCopy, nil
}

func (s *FileMetadataStore) SaveAuthState(state StoredAuthState) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	file, err := s.load()
	if err != nil {
		return err
	}
	if file.Scopes == nil {
		file.Scopes = make(map[string]StoredAuthState)
	}
	file.Scopes[state.AuthScopeKey] = state
	return s.save(file)
}

func (s *FileMetadataStore) DeleteAuthState(authScopeKey string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	file, err := s.load()
	if err != nil {
		return err
	}
	delete(file.Scopes, authScopeKey)
	return s.save(file)
}

func (s *FileMetadataStore) HasAnyAuthState() (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	file, err := s.load()
	if err != nil {
		return false, err
	}
	return len(file.Scopes) > 0, nil
}

func (s *FileMetadataStore) load() (*metadataFile, error) {
	data, err := os.ReadFile(s.path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &metadataFile{
				Version: "1.0",
				Scopes:  make(map[string]StoredAuthState),
			}, nil
		}
		return nil, fmt.Errorf("failed to read setup metadata: %w", err)
	}

	var file metadataFile
	if err := json.Unmarshal(data, &file); err != nil {
		return nil, fmt.Errorf("failed to parse setup metadata: %w", err)
	}
	if file.Scopes == nil {
		file.Scopes = make(map[string]StoredAuthState)
	}
	for scopeKey, state := range file.LegacyProviders {
		if state.AuthScopeKey == "" {
			state.AuthScopeKey = scopeKey
		}
		file.Scopes[state.AuthScopeKey] = state
	}
	if file.Version == "" {
		file.Version = "1.0"
	}
	return &file, nil
}

func (s *FileMetadataStore) save(file *metadataFile) error {
	if err := ensurePrivateDir(filepath.Dir(s.path)); err != nil {
		return err
	}

	content, err := json.MarshalIndent(file, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal setup metadata: %w", err)
	}
	return atomicWriteFile(s.path, content, 0600)
}

func (s *FileSecretStore) LoadFlowSecrets(providerID, flowID, ref string) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	path := s.secretPath(providerID, flowID, ref)
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read stored secrets: %w", err)
	}

	var secrets map[string]any
	if err := json.Unmarshal(data, &secrets); err != nil {
		return nil, fmt.Errorf("failed to parse stored secrets: %w", err)
	}
	return secrets, nil
}

func (s *FileSecretStore) SaveFlowSecrets(providerID, flowID, ref string, secrets map[string]any) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	path := s.secretPath(providerID, flowID, ref)
	if err := ensurePrivateDir(filepath.Dir(path)); err != nil {
		return err
	}

	content, err := json.MarshalIndent(secrets, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal flow secrets: %w", err)
	}
	return atomicWriteFile(path, content, 0600)
}

func (s *FileSecretStore) DeleteFlowSecrets(providerID, flowID, ref string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	path := s.secretPath(providerID, flowID, ref)
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to delete stored secrets: %w", err)
	}
	return nil
}

func (s *FileSecretStore) secretPath(providerID, flowID, ref string) string {
	return filepath.Join(s.root, providerID, flowID, ref+".json")
}

func ensurePrivateDir(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return fmt.Errorf("failed to create directory %q: %w", path, err)
	}
	return os.Chmod(path, 0700)
}

func atomicWriteFile(path string, data []byte, mode os.FileMode) error {
	tmpPath := path + ".tmp"
	if err := os.WriteFile(tmpPath, data, mode); err != nil {
		return fmt.Errorf("failed to write temp file %q: %w", tmpPath, err)
	}
	if err := os.Chmod(tmpPath, mode); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to set permissions on %q: %w", tmpPath, err)
	}
	if err := os.Rename(tmpPath, path); err != nil {
		_ = os.Remove(tmpPath)
		return fmt.Errorf("failed to rename %q to %q: %w", tmpPath, path, err)
	}
	return nil
}
