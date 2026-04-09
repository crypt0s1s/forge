# 0055. Provider Backend and Runtime Selection Model

**Status:** Proposed
**Date:** 2026-04-08
**Deciders:** Core Team
**Technical Story:** Refactor Forge so provider configuration, model selection, auth interpretation, and provider construction are separated behind a single caller-facing interface.

---

## Context

Forge currently mixes several concepts that should evolve independently:

- provider configuration such as provider id, endpoint, and provider-specific options
- model selection such as model id and model-specific runtime options
- auth interpretation such as API keys, bearer tokens, or provider-owned login material
- provider construction

This creates two problems:

1. callers such as TUI startup, TUI reload, and headless mode need to know too much about provider-specific details
2. model changes risk getting coupled to setup/auth state in ways that do not scale

We want the caller to interact with one unified interface when it needs an `llm.Provider`. The caller should not know how OpenAI or any future provider interprets auth material.

### Problem Statement

**How should Forge model provider configuration and model selection so callers can build a provider through one unified interface while allowing each provider to own auth interpretation and provider construction?**

### Goals

- Keep provider configuration separate from model selection
- Give callers one unified interface for obtaining an `llm.Provider`
- Let provider backends own auth interpretation and provider construction
- Keep auth material opaque to callers
- Make the design extensible for multiple providers
- Support both interactive TUI runtimes and headless runtimes through the same backend contract

### Non-Goals

- Define the TUI bootstrap flow in this ADR
- Define the OpenAI ChatGPT/Codex login flow in this ADR
- Define secret storage in this ADR

---

## Decision Drivers

* **Scalability:** The architecture should support more than one provider cleanly
* **Separation of concerns:** Provider config, model config, auth, and bootstrap should not collapse into one concept
* **Caller simplicity:** Startup, reload, and headless mode should use one interface
* **Provider autonomy:** Each provider should own auth behavior and provider construction

---

## Considered Options

### Option 1: Keep a Single Target Object for Provider, Model, and Setup

**Description:** Keep one cross-cutting target model and let setup/provider code interpret it.

**Pros:**
- Smallest immediate change
- Simple on paper

**Cons:**
- Conflates provider config and model selection
- Makes setup/auth state too sensitive to model churn
- Pushes provider-specific rules back into generic callers

### Option 2: Expose Generic Credentials and Let Callers Build Providers

**Description:** Setup returns generic credentials and callers construct providers directly.

**Pros:**
- Keeps setup/provider layers loosely coupled at first glance
- Smaller initial refactor than a backend seam

**Cons:**
- Callers still need provider-specific auth knowledge
- Generic credentials become a leaky abstraction
- Does not scale well across different providers

### Option 3: Introduce Provider Backends and Runtime Selection

**Description:** Separate provider config from model selection, introduce a provider backend abstraction, and require callers to obtain providers through that backend.

**Pros:**
- Clean unified caller-facing interface
- Provider owns auth interpretation and provider construction
- Scales naturally to multiple providers
- Keeps model changes separate from provider/auth changes

**Cons:**
- Bigger refactor than incremental patches
- Requires registry/discovery plumbing

---

## Decision

Adopt **Option 3: Introduce Provider Backends and Runtime Selection**.

**Chosen Option:** Option 3 - Introduce Provider Backends and Runtime Selection

### Rationale

The key design rule is:

**Callers should only need one interface to get an `llm.Provider`.**

To make that work, Forge should explicitly separate provider configuration from model selection and let each provider backend own:

- auth interpretation
- provider construction

This ADR applies to the main chat runtime used by:

- TUI startup
- TUI reload
- headless mode

It does not change the existing Forge-owned override fields such as `summarization_model` and `browser_analysis_model`. Those remain generic config values that continue to use the existing `llm.Provider` and `llm.ModelCloner` behavior rather than becoming provider-owned setup state.

### Core Models

Representative shape:

```go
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
```

`ModelSelection` is intentionally minimal in the first implementation. Forge does not currently require a dedicated model config field for thinking or reasoning controls in order to support the existing runtime.

Provider-specific runtime options beyond `ProviderID` and `BaseURL` are intentionally out of scope for the first implementation of this ADR. Forge does not currently need a generic field for deployment identifiers, API versions, organization or project routing, or backend-specific headers in order to support the initial runtime/backend split.

If future backends require additional runtime-selection inputs that must participate in backend construction or auth-scope identity, Forge may extend `ProviderConfig` in a later ADR rather than introducing side channels or hidden global lookups.

### Provider Backend

Representative shape:

```go
type AuthResolution interface {
	MethodID() string
	TryAPIKey() (string, bool)
}

type ProviderBackend interface {
	ID() string

	AuthScopeKey(provider ProviderConfig) (string, error)
	Build(ctx context.Context, selection RuntimeSelection, auth AuthResolution) (llm.Provider, error)
}
```

`AuthResolution` is the resolved auth result produced by setup/bootstrap and passed unchanged into `ProviderBackend.Build(...)`. Generic callers should treat it as opaque except for the narrow `MethodID()` and `TryAPIKey()` accessors defined by this ADR.

`AuthScopeKey(...)` defines the identity used for setup-state reuse and invalidation. It must include only auth-relevant provider configuration such as provider id and canonicalized base URL. It must not include the selected model or Forge-owned overrides such as `summarization_model` and `browser_analysis_model`.

`Build(...)` is the only backend method callers need in order to obtain an `llm.Provider`. It consumes the same `AuthResolution` object returned by the setup/bootstrap layer, so the generic runtime layer does not need to translate resolved auth into a second backend-specific auth type. Backend implementations may validate the selected model during build when possible. If a provider cannot validate the model until the first request, the resulting API error remains the user-visible failure mode. Forge therefore continues to support freeform model entry rather than requiring model discovery.

### Provider Identity

`ProviderID` identifies how Forge handles runtime construction, auth interpretation, and setup-state identity for a selection. It is not intended to identify a specific vendor endpoint by URL alone.

Examples of distinct backend ids include:

- `openai`
- `openrouter`
- `azure_openai`
- `ollama`
- `openai_compatible`

Backends that share an HTTP protocol may still need distinct `ProviderID` values when they differ in auth semantics, setup behavior, model naming, or runtime construction.

`openai_compatible` is a first-class backend identity in its own right. It represents the generic OpenAI-compatible handling path, regardless of which concrete endpoint is configured in `BaseURL`.

`ProviderID` may be provided explicitly by CLI flags, environment, or config when those surfaces support it. If no explicit `ProviderID` is present, Forge derives it only through the default selection rules defined by this ADR.

Distinct runtime identities such as `openrouter`, `azure_openai`, and `ollama` remain explicit backend selections. Forge must not guess those identities from arbitrary custom base URLs, because endpoint strings alone do not reliably determine auth semantics, setup behavior, or provider-specific runtime construction.

### Runtime Selection Precedence

Forge must derive the effective `RuntimeSelection` before backend resolution starts.

For both interactive reload and headless activation, the effective runtime selection is resolved in this order:

1. explicit CLI provider, base URL, and model inputs
2. environment-provided provider, base URL, and model inputs
3. config-file provider, base URL, and model inputs
4. legacy derivation rules for installations that do not yet have explicit provider selection
5. backend or product defaults for fields that still remain unset

That precedence applies independently to provider-selection inputs and model-selection inputs. Backend lookup must use the fully merged `RuntimeSelection`, not a partially resolved intermediate state.

If `ProviderID` is explicitly set by any higher-precedence source, lower-precedence sources must not silently replace it by inferring a different backend from `BaseURL`.

After runtime-selection merge, Forge resolves the backend from the effective `ProviderID`. For the initial OpenAI-family backends in this ADR, `BaseURL` is endpoint configuration consumed by the selected backend, not a signal that reclassifies the backend into a different provider identity.

If `ProviderID` is not explicitly set after applying precedence, Forge derives it from the effective legacy provider fields as follows:

- empty `BaseURL` resolves to `openai`
- any non-empty `BaseURL` resolves to `openai_compatible`

This derivation is intentional. Forge currently uses `BaseURL` presence only to decide whether to use the default OpenAI handling path or the generic OpenAI-compatible handling path. It does not attempt to infer more specific backend identities such as `openrouter`, `azure_openai`, or `ollama` from endpoint strings.

### Auth Flow Scope

This ADR does not define a backend auth-flow discovery interface.

- provider-specific auth flows still exist
- their orchestration and selection belong to the setup/bootstrap layer defined by related ADRs
- this ADR only defines the runtime-selection and provider-build seam used after auth has been resolved or selected

That means downstream setup ADRs must define how provider-owned auth flows are surfaced without expanding the `ProviderBackend` runtime interface in this ADR.

### Setup Boundary

Interactive login remains outside the runtime build step.

- TUI sessions may trigger interactive auth flows through `/setup`
- non-TUI users should eventually have a dedicated setup entry point such as `forge setup`, but that command is out of scope for this ADR and will be delivered in a later project
- headless runs only perform non-interactive auth resolution against previously configured state

If a headless run starts without usable auth material, it must fail with actionable guidance rather than trying to perform an inline interactive login flow.

### Auth Resolution Precedence

When more than one auth source is present, Forge should resolve them in this order:

1. explicit CLI credentials or auth flags
2. environment-provided credentials
3. config-file credentials
4. persisted setup/login state

Explicit credentials always win over stored setup state. Stored setup state is only used when no higher-precedence explicit credential source is present.

If persisted setup state does not match the current `AuthScopeKey(...)`, it must not be used silently. Forge should surface a `method_mismatch`-style setup error with guidance to re-run setup for the current provider configuration.

### Auth Scope Stability Contract

Because `AuthScopeKey(...)` governs persisted setup-state reuse and mismatch errors, its normalization rules are part of Forge's durable storage contract.

Backends must apply the following stability rules when computing the key:

- use the canonical `ProviderID` selected by runtime-selection precedence
- treat an empty `BaseURL` as the backend's default endpoint identity rather than as a distinct empty-string scope
- parse `BaseURL` as a URL and normalize scheme and host casing to lowercase
- remove default ports such as `:80` for `http` and `:443` for `https`
- remove query strings and fragments
- normalize the path by removing trailing slashes while preserving any non-root path segments that are semantically part of the endpoint

If Forge later extends `ProviderConfig` with additional auth-relevant runtime options, those fields must be added to this canonicalization contract in a backward-compatible way.

Backends must keep `AuthScopeKey(...)` backward compatible for equivalent configurations across releases. If a backend ever needs to change its canonicalization behavior in a way that would change stored scope keys for equivalent configurations, that change requires an explicit migration path rather than silent invalidation.

### Headless Runtime Flow

Headless mode follows this contract:

1. load config and derive `RuntimeSelection`
2. resolve the backend from `ProviderConfig.ProviderID`
3. resolve auth non-interactively from CLI flags, environment, config, and persisted setup state into `AuthResolution`
4. build the provider from `RuntimeSelection` plus `AuthResolution`, then start the run

Headless mode never launches a browser or prompts for interactive login during the run itself.

### Provider Inspection Migration

The current `llm.Provider` surface still exposes API-key-oriented inspection such as `GetAPIKey()`. That does not fit the long-term opaque-auth model for login-backed providers.

This ADR therefore requires an explicit migration away from provider-instance credential inspection.

Generic callers should continue to treat auth as opaque. However, a small number of subsystems may need to reuse API-key-style auth material explicitly, for example embedding clients that can share the same API key as the main runtime.

For that case, Forge should expose a narrow reuse capability on the resolved auth/setup side rather than on `llm.Provider`.

`TryAPIKey()` is optional capability access, not a guarantee. It returns `(key, true)` only when the resolved auth method is genuinely API-key-backed and the key is intentionally reusable for that purpose. Login-backed or otherwise opaque auth methods return `("", false)`.

This ADR does not adopt a broader generic capability-discovery framework. The single narrow API-key reuse hook is sufficient for the first implementation and can be generalized later if new reuse cases appear.

This ADR therefore requires an explicit migration:

1. settings and bootstrap code stop treating the live `llm.Provider` instance as the source of truth for credential inspection
2. persisted config state and setup state become the inspection source of truth for configured auth method when not overridden by higher-precedence runtime inputs such as CLI flags or environment variables
3. subsystems that need API-key reuse must obtain it from resolved auth via `TryAPIKey()` or equivalent setup-owned contract, not from the live provider instance
4. `GetAPIKey()` is treated as transitional API-key-era surface and should be removed once callers are migrated

Until that migration is complete, callers must not assume every provider can expose a meaningful API key string.

### Headless Error Behavior

When headless mode cannot resolve usable auth, it should exit before runtime activation with a structured setup/runtime failure and actionable guidance.

Target failure classes for the first implementation include:

- `missing_config`
  - no API key, login state, or other auth material is configured for the selected provider
  - guidance should direct the user to configure credentials or complete setup interactively before retrying headless mode
- `expired`
  - stored login-backed auth exists but is expired and cannot be refreshed non-interactively
  - guidance should direct the user to reauthenticate through interactive setup before retrying headless mode
- `invalid`
  - stored auth material is malformed, rejected, revoked, or otherwise unusable
  - guidance should direct the user to repair credentials or re-run interactive setup
- `method_mismatch`
  - stored setup state exists but does not apply to the selected provider config or auth scope
  - guidance should direct the user to select a compatible auth method or re-run setup for the current provider configuration
- `unavailable`
  - the selected provider or auth flow is not available in the current build
  - guidance should direct the user to choose a supported provider/auth path

Validation failures that occur after auth resolution should also stop headless activation with explicit errors, for example:

- selected model is not available for the resolved account
- provider construction fails due to rejected credentials or incompatible endpoint configuration

### Flow

```mermaid
flowchart TD
    A["RuntimeSelection"] --> B["Resolve ProviderBackend"]
    B --> C["Resolve auth through setup/bootstrap layer"]
    C --> D["ProviderBackend.Build(...)"]
    D --> E["llm.Provider"]
```

---

## Consequences

### Positive

- Callers stop carrying provider-specific auth logic
- Provider backends own support rules and auth interpretation
- Model changes do not automatically imply setup-state invalidation
- The design scales to multiple providers more cleanly
- The same backend seam works for both interactive and headless runtime activation
- The first implementation stays close to Forge's existing provider/base URL/model configuration shape

### Negative

- Requires a broader refactor than incremental auth patches
- Introduces new registry/backend plumbing
- Invalid model strings may still surface as provider/API errors rather than early local validation

### Neutral

- Setup/bootstrap still remains a separate concern
- Secret storage still remains a separate concern
- Model discovery and provider-owned advanced config remain out of scope for this ADR

---

## Implementation

### High-Level Changes

- Introduce `ProviderConfig`, `ModelSelection`, and `RuntimeSelection`
- Introduce `ProviderBackend`
- Replace direct provider construction in callers with backend dispatch
- Move provider-specific auth interpretation behind backend implementations
- Key setup-state reuse from backend-defined auth scope rather than selected model
- Keep Forge-owned override models outside provider setup state and runtime-selection invalidation
- Add explicit precedence rules for CLI, environment, config, and stored setup state
- Replace `llm.Provider.GetAPIKey()` with a narrow setup-owned API-key reuse hook for the few subsystems that require it

### Migration Path

1. Introduce the new models alongside current transitional types
2. Map existing config with no explicit `ProviderID` as follows:
   - empty `base_url` or the default OpenAI base URL maps to `openai`
   - any other existing custom `base_url` maps conservatively to `openai_compatible`
3. Add explicit provider-selection fields to CLI, environment, and config surfaces over time
4. Add provider backend registry
5. Move OpenAI provider construction behind the backend interface
6. Update startup, reload, and headless mode to resolve a fully merged `RuntimeSelection` before backend lookup
7. Update startup, reload, and headless mode to use the backend seam
8. Migrate settings/bootstrap code away from provider-instance credential inspection and toward config/setup-state inspection
9. Migrate embedding and any similar API-key-reuse paths to `TryAPIKey()` or equivalent setup-owned auth-resolution access
10. Remove `GetAPIKey()` once callers no longer depend on it

---

## Related Decisions

- [ADR-0056](0056-setup-gated-runtime-bootstrap.md) - Defines the setup-gated bootstrap flow that uses this backend model
- [ADR-0057](0057-openai-chatgpt-codex-login-flow.md) - Defines the OpenAI-specific login flow exposed through the backend
- [ADR-0058](0058-login-secret-storage.md) - Defines secret storage for login-backed auth material

**Last Updated:** 2026-04-08
