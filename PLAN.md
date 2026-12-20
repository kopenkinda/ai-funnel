# ai-funnel plan

## Scope

A personal account pool shared across the owner's devices inside a tailnet. One Go service embeds CLIProxyAPI and serves the existing React dashboard. Codex and Claude subscription accounts log in directly to this service. Custom providers forward to any OpenAI-compatible service using the upstream keys it issued. There is no restriction on providers: the ones the dashboard lists as unsupported are only not implemented yet, and can be added.

The owner selected the embedded Go service on 29 October 2026 and removed the codex-lb migration requirement. Start with empty local pools. Leave the existing codex-lb service and its account files untouched. Do not import the old companion database or imply its account restrictions carry over.

## Required behavior

- Separate provider URLs preserve native formats, errors, tool calls, and HTTP streaming. No silent cross-provider fallback.
- Account selection, model access, key expiry, pause, and request caps are owned by this service. Every SDK selection and retry remains within the key's provider and account grant.
- OAuth login and refresh are handled by the embedded CLIProxyAPI SDK, pinned to v8.1.21. Credentials persist in an encrypted local store.
- Custom providers bypass the SDK. Request bodies pass through unchanged to the upstream's Responses or Chat Completions API, rotating through the connection's upstream keys, with no format translation and no retry. They have no quotas, sign-in or routing settings.
- Raw SDK management and inference routes are unavailable externally. Dashboard authentication is separate from device API keys.
- Display provider-reported quota windows, percentages, reset times, and freshness. Keep unknown distinct from exhausted. Do not combine allowances across providers.
- Extend **Quota management** with a provider-level view that calculates how much of each provider/account quota is available through client keys granted access to it. Include each key's configured limits, remaining allowance, and usage for the matching quota window; distinguish allocated key budgets from the provider's reported allowance so overlapping grants or limits are not mistaken for extra provider capacity. Forecast whether current usage and key limits are likely to exhaust the provider quota before its next reset, and show actionable adjustments when they are.
- When adding or editing a client key's limits, show a one-line recommendation for token and USD caps that would let the provider quota last until its reported reset time (for example, **Recommended: 10M tokens / $200**). Base it on the provider's remaining quota, time until reset, existing access-granted keys and their remaining limits, and observed consumption pace. Refresh the recommendation as grants, limits, usage, or reset time change; mark it unavailable when quota, reset, or usage data is unknown or stale instead of presenting false precision.
- Allow client-key usage budgets to be reset manually and optionally reset automatically when a provider quota window for an account granted to that key resets. Key budgets are currently shared across providers, so either reset clears the shared usage budget for that key; make this scope explicit in the UI. Keep configured caps unchanged, preserve in-flight reservations in the period where they were created, record resets for audit, show the last reset, and require confirmation for a manual reset.
- Support read-only shareable widgets for provider quotas as well as client-key usage. A provider quota widget shows the remaining allowance for each selected provider quota window, its reset time, and data freshness; it must not imply that per-key limits increase the provider's actual quota.
- Shared keys can select whole pools or specific accounts. Existing device key strings can be registered with newly selected local permissions.
- No teams, billing portal, or public account sharing.

## Frontend

Keep the completed first design pass: shadcn preset `b13HF9dX9O`, top navbar, light/dark themes, local provider logos, compact usage bars, account details on hover, and dense provider-grouped account tables. Omit workspace branding, badges, demo data, and setup notes.

Account setup offers OAuth, a subscription auth token, or JSON credential import for Codex and Claude. Normalize native Codex auth.json, flat CLIProxyAPI credentials, and Claude Code credential JSON into encrypted account records. Preserve refresh credentials, existing account assignments, and pause state on re-import. Support pasting the localhost callback URL when signing in from a different device. Keep account pause/resume and client configuration in connection details. Unknown accounts are omitted from usage charts and tables, while account access controls still list them.

The **Quota management** page groups provider quota windows with the client keys that can consume them, showing quota remaining, key-level limits/remaining budgets, usage pace, reset countdown, and a depletion forecast. Key limit forms show the corresponding recommended token and USD caps inline, with a short explanation when a reliable recommendation cannot be calculated. Per-key controls include an opt-in checkbox to reset the key's shared usage budget when a granted provider quota window resets, and a confirmed **Reset usage** action for manual resets; configured token and USD caps remain unchanged.

Allow creating a revocable, read-only provider quota widget from **Quota management**. The owner can choose which providers and quota windows it reveals; the widget displays remaining limits, reset countdowns, and freshness without exposing accounts, credentials, or client-key details.

## Verification

Use isolated encrypted state and controlled SDK executors to test routing, streaming, provider/account isolation, revocation, concurrency, and persistence. Browser checks cover authenticated setup, keys, direct sign-in controls, persistence, and narrow layout. Build and smoke-test the single-process container.

Live quota reads, a Codex Responses probe, and Claude Code greeting requests through the proxy have been verified locally. Claude subscription smoke tests use the actual Claude Code client. Record legacy model failures and client remapping separately from exact-model successes. Browser-based OAuth completion, real token refresh, and tailnet deployment still require operational verification. Do not claim that mocked requests prove those behaviors. Codex supports HTTP/SSE and WebSockets, verified with the native CLI. Claude Code uses HTTP/SSE.
