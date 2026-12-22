#!/usr/bin/env python3
"""Fast per-key Codex quota estimate using the Funnel usage endpoints."""

from __future__ import annotations

import argparse
import json
import sys
from datetime import datetime, timezone
from pathlib import Path
from urllib.parse import quote

from funnel_status import (
    DEFAULT_ENV_FILE,
    OpsError,
    api_json,
    env_value,
    fetch_admin_token,
    key_summary,
    load_env,
    matching_quota,
    quota_window_start,
    required,
    selected_account,
    int_value,
)


def parse_time(value: str) -> datetime | None:
    try:
        return datetime.fromisoformat(value.replace("Z", "+00:00")).astimezone(timezone.utc)
    except (TypeError, ValueError):
        return None


def usage_from_hourly(data: dict, connection_id: str, key_id: str, start: datetime | None) -> dict:
    requests = 0
    tokens = 0
    for key, row in (data.get("hourly") or {}).items():
        parts = str(key).split("|", 2)
        if len(parts) != 3:
            continue
        hour_text, provider, row_key_id = parts
        if provider != connection_id or row_key_id != key_id or not isinstance(row, dict):
            continue
        hour = parse_time(hour_text)
        if hour is None or (start is not None and hour < start):
            continue
        requests += int(row.get("requests") or 0)
        tokens += int((row.get("tokens") or {}).get("total") or 0)
    return {"requests": requests, "tokens": tokens}


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--env-file", type=Path, default=DEFAULT_ENV_FILE)
    parser.add_argument("--key", help="Key name, defaults to FUNNEL_KEY_NAME")
    parser.add_argument("--key-id", help="Use an exact key id instead of the name")
    parser.add_argument("--connection", default=None)
    parser.add_argument("--account", default=None)
    parser.add_argument("--refresh", action="store_true")
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--all", action="store_true", help="Report every enabled key with access to the connection")
    args = parser.parse_args(argv)

    try:
        values = load_env(args.env_file)
        args.key = args.key or env_value(values, "FUNNEL_KEY_NAME")
        if not (args.key or args.key_id or args.all):
            raise OpsError("Specify --key, --key-id, --all or FUNNEL_KEY_NAME")
        base_url = required(values, "FUNNEL_BASE_URL")
        timeout = int_value(values, "FUNNEL_TIMEOUT_SECONDS", 15)
        connection_id = args.connection or env_value(values, "FUNNEL_CONNECTION_ID", "codex") or "codex"
        account_id = args.account or env_value(values, "FUNNEL_ACCOUNT_ID")
        token = fetch_admin_token(values, timeout)
        state = api_json(base_url, token, "state", timeout)
        connection = next((item for item in state.get("connections", []) if item.get("id") == connection_id), None)
        if connection is None:
            raise OpsError(f"Connection {connection_id!r} was not found")
        account = selected_account(connection, account_id)
        if args.refresh:
            sync_path = quote(str(account.get("id", "")), safe="") + "/sync"
            api_json(base_url, token, f"accounts/{sync_path}", timeout, method="POST")
            state = api_json(base_url, token, "state", timeout)
            connection = next(item for item in state.get("connections", []) if item.get("id") == connection_id)
            account = selected_account(connection, account_id)
        quota = matching_quota(account)
        start = quota_window_start(quota) if quota else None
        all_keys = [key for key in key_summary(state, connection_id) if key.get("enabled")]
        selected = None if args.all else next(
            (
                key
                for key in all_keys
                if (args.key_id and key.get("id") == args.key_id)
                or (not args.key_id and str(key.get("name", "")).lower() == args.key.lower())
            ),
            None,
        )
        if selected is None and not args.all:
            raise OpsError(f"Enabled key {args.key_id or args.key!r} was not found on {connection_id}")
        usage_by_key = []
        for key in all_keys:
            allowed = key.get("accountIds")
            if allowed is not None and account.get("id") not in allowed:
                continue
            data = api_json(base_url, token, f"keys/{quote(str(key['id']), safe='')}/usage", timeout)
            usage = usage_from_hourly(data, connection_id, str(key["id"]), start)
            usage_by_key.append({**key, **usage})
        total_tokens = sum(item["tokens"] for item in usage_by_key)
        total_requests = sum(item["requests"] for item in usage_by_key)
        used_percent = 100 - quota["remaining"] if quota and isinstance(quota.get("remaining"), (int, float)) else None
        for item in usage_by_key:
            item["tokenSharePercent"] = round(item["tokens"] * 100 / total_tokens, 2) if total_tokens else None
            item["requestSharePercent"] = round(item["requests"] * 100 / total_requests, 2) if total_requests else None
            item["estimatedAccountQuotaUsedPercent"] = (
                round(used_percent * item["tokenSharePercent"] / 100, 2)
                if isinstance(used_percent, (int, float)) and isinstance(item["tokenSharePercent"], (int, float))
                else None
            )
        selected_usage = next((item for item in usage_by_key if selected and item["id"] == selected["id"]), None)
        report = {
            "checkedAt": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
            "connection": connection_id,
            "account": account.get("email") or account.get("name"),
            "quota": quota,
            "quotaUsedPercent": used_percent,
            "windowStart": start.isoformat().replace("+00:00", "Z") if start else None,
            "key": selected_usage,
            "allEnabledKeys": usage_by_key,
            "basis": "Funnel hourly key usage in the current provider quota window",
            "note": "Provider Codex does not expose an exact per-client-key quota attribution; estimatedAccountQuotaUsedPercent is proportional to logged tokens.",
        }
        if args.json:
            print(json.dumps(report, ensure_ascii=False, indent=2))
        else:
            if args.all:
                print(f"All enabled keys for {connection_id}:")
                for item in usage_by_key:
                    print(
                        f"- {item['name']}: ~{item['estimatedAccountQuotaUsedPercent']}% of full Codex quota "
                        f"({item['tokenSharePercent']}% tokens, {item['requestSharePercent']}% requests)"
                    )
            else:
                print(f"{selected_usage['name']}: ~{selected_usage['estimatedAccountQuotaUsedPercent']}% of full Codex provider quota")
                print(f"Share among enabled keys: {selected_usage['tokenSharePercent']}% tokens, {selected_usage['requestSharePercent']}% requests")
            print(f"Account quota: {used_percent}% used, {quota.get('remaining') if quota else 'unknown'}% remaining")
            print("This is a proportional Funnel estimate; Codex does not report per-key quota attribution.")
        return 0
    except OpsError as exc:
        print(f"ops: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())
