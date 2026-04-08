package llm

import (
	"context"
	"sync"

	"github.com/entrhq/forge/pkg/types"
)

// SwappableProvider keeps a stable provider reference while allowing the
// underlying provider implementation to be replaced during runtime reload.
type SwappableProvider struct {
	mu       sync.RWMutex
	provider Provider
}

func NewSwappableProvider(provider Provider) *SwappableProvider {
	return &SwappableProvider{provider: provider}
}

func (p *SwappableProvider) SetProvider(provider Provider) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.provider = provider
}

func (p *SwappableProvider) current() Provider {
	p.mu.RLock()
	defer p.mu.RUnlock()
	return p.provider
}

func (p *SwappableProvider) StreamCompletion(ctx context.Context, messages []*types.Message) (<-chan *StreamChunk, error) {
	return p.current().StreamCompletion(ctx, messages)
}

func (p *SwappableProvider) Complete(ctx context.Context, messages []*types.Message) (*types.Message, error) {
	return p.current().Complete(ctx, messages)
}

func (p *SwappableProvider) AnalyzeDocument(ctx context.Context, fileData []byte, mediaType string, prompt string) (string, error) {
	return p.current().AnalyzeDocument(ctx, fileData, mediaType, prompt)
}

func (p *SwappableProvider) GetModelInfo() *types.ModelInfo {
	return p.current().GetModelInfo()
}

func (p *SwappableProvider) GetModel() string {
	return p.current().GetModel()
}

func (p *SwappableProvider) GetBaseURL() string {
	return p.current().GetBaseURL()
}

func (p *SwappableProvider) CloneWithModel(model string) Provider {
	current := p.current()
	if cloner, ok := current.(ModelCloner); ok {
		return cloner.CloneWithModel(model)
	}
	return current
}
