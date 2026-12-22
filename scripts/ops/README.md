# Funnel ops

Read-only operational commands for a Funnel deployment. The script uses a local
`.env` file, reads the dashboard token over SSH from the configured container,
and never prints or passes the token as a command-line argument.

## Setup

```powershell
Copy-Item scripts/ops/.env.example scripts/ops/.env
# Edit scripts/ops/.env if the SSH alias, container, or local tunnel differs.
```

The local SSH tunnel must expose the Funnel dashboard, for example:

```powershell
ssh -NT -L 127.0.0.1:4310:127.0.0.1:4310 IT
```

The default config expects `FUNNEL_SSH_HOST=IT`, the container name from the
IT deployment, and `FUNNEL_BASE_URL=http://127.0.0.1:4310`.

## Commands

```powershell
pnpm ops:funnel
pnpm ops:funnel --refresh
pnpm ops:funnel --json
python scripts/ops/funnel_status.py --connection codex --account '<account-id>'
```

`--refresh` asks the native provider for a fresh quota snapshot before reading
state. It does not change account credentials, keys, grants, or usage data.

The report contains:

- the selected account's provider quota and `quotaUsedPercent`;
- client keys granted to the selected connection, with secret values omitted;
- the current-window usage split across enabled keys;
- the share of retained request-log rows and tokens whose model matches the
  Sol regex.

The provider reports Codex quota at account level and does not attribute it to
client keys. The key percentages are therefore a split of Funnel's retained
request-log tokens/requests. The report also prints an estimated account-quota
share by distributing the provider's used percentage proportionally by tokens;
it is not a provider-reported per-key value. If the provider does not expose a
model-specific window, the Sol request/token shares are likewise local-log
ratios, not an exact provider-reported percentage of the account quota.

Use `--json` for automation. The JSON shape is intentionally stable enough for
shell scripts, but new fields may be added. `FUNNEL_ADMIN_TOKEN` is supported
for environments without SSH; keep it only in the ignored `scripts/ops/.env`.

## Key quota estimates

Use `pnpm ops:key --key example-client` or configure `FUNNEL_KEY_NAME` in `.env`. Use `pnpm ops:keys --json` for all enabled keys. Add `--refresh` to request a provider sync. Per-key shares are estimates based on hourly usage, not quotas reported by the provider.
