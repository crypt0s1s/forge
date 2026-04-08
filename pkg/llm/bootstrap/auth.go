package bootstrap

import (
	"context"
	"fmt"

	"github.com/entrhq/forge/pkg/llm/openaiauth"
	llmruntime "github.com/entrhq/forge/pkg/llm/runtime"
	"github.com/entrhq/forge/pkg/llm/setupstate"
)

type RuntimeOptions struct {
	Selection      llmruntime.SelectionOptions
	ExplicitAPIKey *string
	Interactive    bool
}

type SelectionOptions = llmruntime.SelectionOptions

type Coordinator struct {
	metadataStore setupstate.MetadataStore
	secretStore   setupstate.SecretStore
}

func NewCoordinator(metadataStore setupstate.MetadataStore, secretStore setupstate.SecretStore) *Coordinator {
	return &Coordinator{
		metadataStore: metadataStore,
		secretStore:   secretStore,
	}
}

func NewDefaultCoordinator() (*Coordinator, error) {
	metadataStore, err := setupstate.NewDefaultMetadataStore()
	if err != nil {
		return nil, err
	}
	secretStore, err := setupstate.NewDefaultSecretStore()
	if err != nil {
		return nil, err
	}
	return NewCoordinator(metadataStore, secretStore), nil
}

// ResolveRuntime gives callers one interface for obtaining an llm.Provider.
func ResolveRuntime(ctx context.Context, opts RuntimeOptions) (*llmruntime.ResolvedRuntime, error) {
	coordinator, err := NewDefaultCoordinator()
	if err != nil {
		return nil, err
	}
	return coordinator.ResolveRuntime(ctx, opts)
}

func (c *Coordinator) ResolveRuntime(ctx context.Context, opts RuntimeOptions) (*llmruntime.ResolvedRuntime, error) {
	selection, err := llmruntime.ResolveSelection(opts.Selection)
	if err != nil {
		return nil, err
	}
	auth, err := c.Resolve(ctx, selection, opts.Interactive, opts)
	if err != nil {
		return nil, err
	}
	return llmruntime.Build(ctx, selection, auth)
}

// Resolve is the non-interactive auth resolution path used by runtime
// activation. Interactive flow selection remains future work behind /setup.
func (c *Coordinator) Resolve(ctx context.Context, selection llmruntime.RuntimeSelection, interactive bool, opts RuntimeOptions) (llmruntime.AuthResolution, error) {
	if interactive {
		return nil, &llmruntime.SetupError{
			Code:     llmruntime.ErrorCodeUnavailable,
			Message:  "interactive setup flows are not available in this build",
			Guidance: "use non-interactive credentials or update Forge once /setup is implemented",
		}
	}

	switch selection.Provider.ProviderID {
	case llmruntime.ProviderOpenAI, llmruntime.ProviderOpenAICompatible:
		return openaiauth.ResolveAuth(ctx, selection, c.metadataStore, c.secretStore, openaiauth.Options{
			ExplicitAPIKey: opts.ExplicitAPIKey,
		})
	default:
		return nil, &llmruntime.SetupError{
			Code:     llmruntime.ErrorCodeUnavailable,
			Message:  fmt.Sprintf("provider %q has no auth resolver in this build", selection.Provider.ProviderID),
			Guidance: "choose a supported provider or update Forge",
		}
	}
}
