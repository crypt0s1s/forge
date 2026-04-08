package runtime

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"strings"

	"github.com/entrhq/forge/pkg/config"
	"github.com/entrhq/forge/pkg/llm"
	"github.com/entrhq/forge/pkg/llm/openai"
)

const (
	ProviderOpenAI           = "openai"
	ProviderOpenAICompatible = "openai_compatible"

	AuthMethodAPIKey = "api_key"

	ErrorCodeMissingConfig  = "missing_config"
	ErrorCodeInvalid        = "invalid"
	ErrorCodeMethodMismatch = "method_mismatch"
	ErrorCodeUnavailable    = "unavailable"
)

type ProviderConfig struct {
	ProviderID string
	BaseURL    string
}

type ModelSelection struct {
	ModelID string
}

type RuntimeSelection struct {
	Provider ProviderConfig
	Model    ModelSelection
}

type AuthResolution interface {
	MethodID() string
	TryAPIKey() (string, bool)
}

type ProviderBackend interface {
	ID() string
	AuthScopeKey(provider ProviderConfig) (string, error)
	Build(ctx context.Context, selection RuntimeSelection, auth AuthResolution) (llm.Provider, error)
}

type ResolvedRuntime struct {
	Selection RuntimeSelection
	Backend   ProviderBackend
	Auth      AuthResolution
	Provider  llm.Provider
}

type SelectionOptions struct {
	ExplicitProviderID *string
	ExplicitBaseURL    *string
	ExplicitModelID    *string
	DefaultModel       string
}

type SetupError struct {
	Code     string
	Message  string
	Guidance string
}

func (e *SetupError) Error() string {
	if e == nil {
		return ""
	}
	if e.Guidance == "" {
		return e.Message
	}
	return e.Message + ": " + e.Guidance
}

func FormatActivationError(err error) string {
	if err == nil {
		return ""
	}

	var setupErr *SetupError
	if !errors.As(err, &setupErr) {
		return err.Error()
	}

	msg := fmt.Sprintf("runtime setup failure [%s]: %s", setupErr.Code, setupErr.Message)
	if setupErr.Guidance != "" {
		msg += ". Guidance: " + setupErr.Guidance
	}
	return msg
}

type APIKeyAuth struct {
	Key string
}

func (a APIKeyAuth) MethodID() string {
	return AuthMethodAPIKey
}

func (a APIKeyAuth) TryAPIKey() (string, bool) {
	if a.Key == "" {
		return "", false
	}
	return a.Key, true
}

type openAIBackend struct {
	id                 string
	allowCustomBaseURL bool
}

func Build(ctx context.Context, selection RuntimeSelection, auth AuthResolution) (*ResolvedRuntime, error) {
	backend, err := ResolveBackend(selection.Provider.ProviderID)
	if err != nil {
		return nil, err
	}

	provider, err := backend.Build(ctx, selection, auth)
	if err != nil {
		return nil, fmt.Errorf("failed to build provider for %q: %w", backend.ID(), err)
	}

	return &ResolvedRuntime{
		Selection: selection,
		Backend:   backend,
		Auth:      auth,
		Provider:  provider,
	}, nil
}

func ResolveSelection(opts SelectionOptions) (RuntimeSelection, error) {
	llmCfg := config.GetLLM()

	providerID, _ := mergeString(
		opts.ExplicitProviderID,
		envValue("FORGE_PROVIDER"),
		configValue(llmCfg, (*config.LLMSection).GetProvider),
	)
	baseURL, _ := mergeString(
		opts.ExplicitBaseURL,
		envValue("FORGE_BASE_URL"),
		envValue("OPENAI_BASE_URL"),
		configValue(llmCfg, (*config.LLMSection).GetBaseURL),
	)
	modelID, _ := mergeString(
		opts.ExplicitModelID,
		envValue("FORGE_MODEL"),
		configValue(llmCfg, (*config.LLMSection).GetModel),
	)

	if modelID == "" {
		modelID = opts.DefaultModel
	}

	if providerID == "" {
		derivedID, err := deriveProviderID(baseURL)
		if err != nil {
			return RuntimeSelection{}, err
		}
		providerID = derivedID
	}

	return RuntimeSelection{
		Provider: ProviderConfig{
			ProviderID: providerID,
			BaseURL:    baseURL,
		},
		Model: ModelSelection{
			ModelID: modelID,
		},
	}, nil
}

func ResolveBackend(providerID string) (ProviderBackend, error) {
	switch providerID {
	case ProviderOpenAI:
		return openAIBackend{id: ProviderOpenAI}, nil
	case ProviderOpenAICompatible:
		return openAIBackend{id: ProviderOpenAICompatible, allowCustomBaseURL: true}, nil
	case "":
		return nil, fmt.Errorf("provider id cannot be empty")
	default:
		return nil, &SetupError{
			Code:     ErrorCodeUnavailable,
			Message:  fmt.Sprintf("provider %q is not available in this build", providerID),
			Guidance: fmt.Sprintf("choose %q or %q", ProviderOpenAI, ProviderOpenAICompatible),
		}
	}
}

func (b openAIBackend) ID() string {
	return b.id
}

func (b openAIBackend) AuthScopeKey(provider ProviderConfig) (string, error) {
	canonicalURL, err := canonicalizeBaseURL(provider.BaseURL, openai.DefaultBaseURL)
	if err != nil {
		return "", err
	}

	defaultURL, err := canonicalizeBaseURL("", openai.DefaultBaseURL)
	if err != nil {
		return "", err
	}

	if b.allowCustomBaseURL {
		if canonicalURL == defaultURL {
			return "", fmt.Errorf("provider %q requires a non-default base_url", b.id)
		}
	} else if canonicalURL != defaultURL {
		return "", fmt.Errorf("provider %q only supports the default OpenAI base_url", b.id)
	}

	return b.id + "|" + canonicalURL, nil
}

func (b openAIBackend) Build(_ context.Context, selection RuntimeSelection, auth AuthResolution) (llm.Provider, error) {
	if _, err := b.AuthScopeKey(selection.Provider); err != nil {
		return nil, err
	}

	apiKey, ok := auth.TryAPIKey()
	if !ok || apiKey == "" {
		return nil, &SetupError{
			Code:     ErrorCodeInvalid,
			Message:  fmt.Sprintf("provider %q requires API-key-backed auth", b.id),
			Guidance: "configure a usable API key and retry",
		}
	}

	opts := []openai.ProviderOption{}
	if selection.Model.ModelID != "" {
		opts = append(opts, openai.WithModel(selection.Model.ModelID))
	}
	if selection.Provider.BaseURL != "" {
		opts = append(opts, openai.WithBaseURL(selection.Provider.BaseURL))
	}

	provider, err := openai.NewProvider(apiKey, opts...)
	if err != nil {
		return nil, err
	}
	return provider, nil
}

func deriveProviderID(baseURL string) (string, error) {
	canonicalURL, err := canonicalizeBaseURL(baseURL, openai.DefaultBaseURL)
	if err != nil {
		return "", err
	}
	defaultURL, err := canonicalizeBaseURL("", openai.DefaultBaseURL)
	if err != nil {
		return "", err
	}
	if canonicalURL == defaultURL {
		return ProviderOpenAI, nil
	}
	return ProviderOpenAICompatible, nil
}

func canonicalizeBaseURL(rawBaseURL string, defaultBaseURL string) (string, error) {
	baseURL := strings.TrimSpace(rawBaseURL)
	if baseURL == "" {
		baseURL = defaultBaseURL
	}

	parsed, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("invalid base_url %q: %w", rawBaseURL, err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid base_url %q: must include scheme and host", rawBaseURL)
	}

	parsed.Scheme = strings.ToLower(parsed.Scheme)
	host := strings.ToLower(parsed.Hostname())
	port := parsed.Port()
	if (parsed.Scheme == "http" && port == "80") || (parsed.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		parsed.Host = net.JoinHostPort(host, port)
	} else {
		parsed.Host = host
	}

	parsed.RawQuery = ""
	parsed.Fragment = ""

	path := strings.TrimRight(parsed.EscapedPath(), "/")
	if path == "" {
		path = "/"
	}
	parsed.Path = path
	parsed.RawPath = path

	return parsed.String(), nil
}

type stringValue struct {
	value string
	set   bool
}

func envValue(key string) stringValue {
	value, ok := os.LookupEnv(key)
	return stringValue{value: value, set: ok}
}

func configValue[T any](cfg *config.LLMSection, getter func(*config.LLMSection) T) stringValue {
	if cfg == nil {
		return stringValue{}
	}
	value, ok := any(getter(cfg)).(string)
	if !ok || value == "" {
		return stringValue{}
	}
	return stringValue{value: value, set: true}
}

func mergeString(explicit *string, values ...stringValue) (string, bool) {
	if explicit != nil {
		return *explicit, true
	}
	for _, value := range values {
		if value.set {
			return value.value, true
		}
	}
	return "", false
}
