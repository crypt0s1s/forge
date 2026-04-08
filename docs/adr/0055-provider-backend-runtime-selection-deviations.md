# ADR 0055 Deviation Report

Review scope: current working tree compared to `docs/adr/0055-provider-backend-runtime-selection.md`.

Date: 2026-04-08

## Conclusion

No deviations from ADR 0055 were found in the current working tree.

## Confirmed Alignment

- Runtime/provider/model selection is split into `ProviderConfig`, `ModelSelection`, and `RuntimeSelection` in `pkg/llm/runtime/runtime.go`.
- The caller-facing seam is unified through `llmbootstrap.ResolveRuntime(...)` in `pkg/llm/bootstrap/auth.go`, and that seam is now used by TUI startup, TUI reload, and both headless entry points.
- Runtime-selection precedence follows the ADR ordering for provider, base URL, and model inputs in `pkg/llm/runtime/runtime.go`.
- Backend resolution and auth-scope reuse are keyed from the effective `ProviderID` plus canonicalized base URL, with scope mismatches surfaced as `method_mismatch` in `pkg/llm/openaiauth/resolve.go`.
- Activation failures now preserve structured setup/runtime guidance through `llmruntime.SetupError` and `llmruntime.FormatActivationError(...)`.
- Runtime consumers that need reusable API-key material now read it from `resolvedRuntime.Auth.TryAPIKey()` rather than from the live provider instance.
- `GetAPIKey()` has been removed from the core `llm.Provider` surface in `pkg/llm/provider.go`, and the OpenAI provider no longer exposes it in `pkg/llm/openai/openai.go`.

## Out-of-Scope But Aligned Additions

- `pkg/llm/bootstrap`, `pkg/llm/openaiauth`, and `pkg/llm/setupstate` introduce bootstrap/setup-state plumbing that is consistent with ADR 0055 and appears to be the implementation vehicle for the related ADRs referenced at the end of 0055.
- `docs/adr/0056-setup-gated-runtime-bootstrap.md`, `docs/adr/0057-openai-chatgpt-codex-login-flow.md`, and `docs/adr/0058-login-secret-storage.md` extend the design area beyond 0055, but they do not introduce contradictions with the 0055 runtime/backend split.

## Residual Risk

- `pkg/llm/openaiauth` and `pkg/llm/setupstate` do not currently have direct package-level tests. The reviewed behavior is covered indirectly through `pkg/llm/bootstrap` and `pkg/llm/runtime` tests.

## Verification

```bash
go test ./pkg/llm/runtime ./pkg/llm/bootstrap ./pkg/llm/openaiauth ./pkg/llm/setupstate ./pkg/executor/tui/overlay ./cmd/forge ./cmd/forge-headless
```
