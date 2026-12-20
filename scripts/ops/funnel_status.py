#!/usr/bin/env python3
"""Read-only operational inspection for an AI Funnel deployment.

The script deliberately fetches the dashboard token over SSH when possible and
never prints it. It reports provider quota, keys granted to a connection, and
an observed model split from the retained request log.
"""

from __future__ import annotations

import argparse
import concurrent.futures
import json
import os
import re
import subprocess
import sys
from datetime import datetime, timedelta, timezone
from pathlib import Path
from typing import Any
from urllib.error import HTTPError, URLError
from urllib.parse import quote, urlencode, urljoin
from urllib.request import Request, urlopen


ROOT = Path(__file__).resolve().parents[2]
DEFAULT_ENV_FILE = ROOT / "scripts" / "ops" / ".env"


class OpsError(RuntimeError):
    """A user-actionable operational error."""


def load_env(path: Path) -> dict[str, str]:
    """Load a small dotenv file without executing it or expanding values."""
    values: dict[str, str] = {}
    if not path.exists():
        return values
    for number, raw in enumerate(path.read_text(encoding="utf-8").splitlines(), 1):
        line = raw.strip()
        if not line or line.startswith("#"):
            continue
        if line.startswith("export "):
            line = line[7:].lstrip()
        if "=" not in line:
            raise OpsError(f"Invalid dotenv line {number} in {path}")
        key, value = line.split("=", 1)
        key = key.strip()
        value = value.strip()
        if not re.fullmatch(r"[A-Za-z_][A-Za-z0-9_]*", key):
            raise OpsError(f"Invalid dotenv variable {key!r} on line {number}")
        if len(value) >= 2 and value[0] == value[-1] and value[0] in "'\"":
            value = value[1:-1]
        values[key] = value
    return values


def env_value(values: dict[str, str], name: str, default: str | None = None) -> str | None:
    return os.environ.get(name, values.get(name, default))


def required(values: dict[str, str], name: str) -> str:
    value = env_value(values, name)
    if not value:
        raise OpsError(f"Missing {name}. Copy scripts/ops/.env.example to scripts/ops/.env.")
    return value


def bool_value(values: dict[str, str], name: str, default: bool = False) -> bool:
    raw = env_value(values, name)
    if raw is None:
        return default
    return raw.strip().lower() in {"1", "true", "yes", "on"}


def int_value(values: dict[str, str], name: str, default: int) -> int:
    raw = env_value(values, name)
    if raw is None:
        return default
    try:
        value = int(raw)
    except ValueError as exc:
        raise OpsError(f"{name} must be an integer") from exc
    if value <= 0:
        raise OpsError(f"{name} must be positive")
    return value


def fetch_admin_token(values: dict[str, str], timeout: int) -> str:
    direct = env_value(values, "FUNNEL_ADMIN_TOKEN")
    if direct:
        return direct
    host = required(values, "FUNNEL_SSH_HOST")
    container = required(values, "FUNNEL_CONTAINER")
    path = env_value(values, "FUNNEL_ADMIN_TOKEN_PATH", "/app/data/admin-token")
    command = [
        "ssh",
        "-o",
        "BatchMode=yes",
        "-o",
        f"ConnectTimeout={min(timeout, 15)}",
        host,
        "docker",
        "exec",
        container,
        "cat",
        path or "/app/data/admin-token",
    ]
    try:
        result = subprocess.run(
            command,
            check=True,
            capture_output=True,
            text=True,
            timeout=timeout + 5,
        )
    except FileNotFoundError as exc:
        raise OpsError("ssh is not available on PATH") from exc
    except subprocess.TimeoutExpired as exc:
        raise OpsError(f"Timed out reading the Funnel token from SSH host {host}") from exc
    except subprocess.CalledProcessError as exc:
        detail = (exc.stderr or "").strip()[-300:]
        raise OpsError(f"Could not read the Funnel token from {host}: {detail}") from exc
    token = result.stdout.strip()
    if not token:
        raise OpsError("The Funnel admin-token file was empty")
    return token


def api_json(base_url: str, token: str, path: str, timeout: int, method: str = "GET") -> Any:
    base = base_url.rstrip("/") + "/"
    url = urljoin(base, "api/" + path.lstrip("/"))
    request = Request(
        url,
        method=method,
        headers={
            "Authorization": f"Bearer {token}",
            "Accept": "application/json",
            "User-Agent": "ai-funnel-ops/1.0",
        },
    )
    try:
        with urlopen(request, timeout=timeout) as response:
            raw = response.read()
    except HTTPError as exc:
        body = exc.read().decode("utf-8", errors="replace")[:300]
        raise OpsError(f"Funnel API returned HTTP {exc.code}: {body}") from exc
    except URLError as exc:
        raise OpsError(f"Cannot reach Funnel at {base_url}: {exc.reason}") from exc
    try:
        return json.loads(raw)
    except json.JSONDecodeError as exc:
        raise OpsError(f"Funnel returned invalid JSON for /api/{path}") from exc


def parse_time(value: Any) -> datetime | None:
    if not isinstance(value, str) or not value:
        return None
    try:
        return datetime.fromisoformat(value.replace("Z", "+00:00")).astimezone(timezone.utc)
    except ValueError:
        return None


def quota_window_start(quota: dict[str, Any]) -> datetime | None:
    reset = parse_time(quota.get("resetsAt"))
    if reset is None:
        return None
    label = str(quota.get("label", "")).lower()
    if "5h" in label:
        return reset - timedelta(hours=5)
    if "30d" in label:
        return reset - timedelta(days=30)
    if "7d" in label or "week" in label:
        return reset - timedelta(days=7)
    return None


def selected_account(connection: dict[str, Any], requested_id: str | None) -> dict[str, Any]:
    accounts = connection.get("accounts") or []
    if requested_id:
        for account in accounts:
            if account.get("id") == requested_id:
                return account
        raise OpsError(f"Account {requested_id!r} was not found in connection {connection.get('id')}")
    for account in accounts:
        if account.get("status") == "active":
            return account
    if accounts:
        return accounts[0]
    raise OpsError(f"Connection {connection.get('id')} has no accounts")


def matching_quota(account: dict[str, Any]) -> dict[str, Any] | None:
    quotas = [q for q in account.get("quotas") or [] if isinstance(q, dict)]
    if not quotas:
        return None
    # Prefer the broad weekly allowance for the account-level percentage.
    return next((q for q in quotas if str(q.get("label", "")).lower() in {"7d", "weekly"}), quotas[0])


def key_summary(state: dict[str, Any], connection_id: str) -> list[dict[str, Any]]:
    result = []
    for key in state.get("keys") or []:
        for grant in key.get("grants") or []:
            if grant.get("connectionId") != connection_id:
                continue
            result.append(
                {
                    "id": key.get("id"),
                    "name": key.get("name"),
                    "prefix": key.get("prefix"),
                    "enabled": key.get("enabled"),
                    "archived": key.get("archived", False),
                    "accountIds": grant.get("accountIds"),
                    "models": grant.get("models"),
                    "dailyLimit": key.get("dailyLimit"),
                    "weeklyTokenLimit": key.get("weeklyTokenLimit"),
                    "weeklyCostLimitUSD": key.get("weeklyCostLimitUSD"),
                    "expiresAt": key.get("expiresAt"),
                }
            )
            break
    return result


def request_page(
    base_url: str,
    token: str,
    connection: dict[str, Any],
    account_id: str,
    page: int,
    timeout: int,
    model: str | None = None,
    key_id: str | None = None,
) -> dict[str, Any]:
    query_values = {
        "provider": connection.get("provider", "codex"),
        "account": account_id,
        "page": str(page),
    }
    if model:
        query_values["model"] = model
    if key_id:
        query_values["key"] = key_id
    query = urlencode(query_values)
    result = api_json(base_url, token, f"requests?{query}", timeout)
    if not isinstance(result, dict):
        raise OpsError("Funnel returned an unexpected request-log response")
    return result


def request_log_usage(
    base_url: str,
    token: str,
    state: dict[str, Any],
    connection: dict[str, Any],
    account_id: str,
    timeout: int,
    sol_pattern: re.Pattern[str],
    exact: bool = False,
) -> dict[str, Any]:
    first = request_page(base_url, token, connection, account_id, 1, timeout)
    quota = matching_quota(selected_account(connection, account_id))
    start = quota_window_start(quota) if quota else None

    def in_window(row: dict[str, Any]) -> bool:
        at = parse_time(row.get("at"))
        return at is not None and (start is None or at >= start)

    models = [str(model) for model in first.get("models") or [] if sol_pattern.search(str(model))]
    sol_rows: list[dict[str, Any]] = []
    def fetch_model_page(model: str, page: int) -> dict[str, Any]:
        return request_page(base_url, token, connection, account_id, page, timeout, model)

    model_pages: list[tuple[str, int]] = []
    for model in models:
        model_first = request_page(base_url, token, connection, account_id, 1, timeout, model)
        sol_rows.extend(row for row in model_first.get("items") or [] if in_window(row))
        model_pages.extend((model, page) for page in range(2, int(model_first.get("pages") or 1) + 1))
    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
        for model_page in pool.map(lambda item: fetch_model_page(*item), model_pages):
            sol_rows.extend(row for row in model_page.get("items") or [] if in_window(row))

    def token_total(items: list[dict[str, Any]]) -> int:
        return sum(int((row.get("tokens") or {}).get("total") or 0) for row in items)

    if exact:
        all_rows = list(first.get("items") or [])
        pages = range(2, int(first.get("pages") or 1) + 1)
        with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
            for page in pool.map(
                lambda number: request_page(base_url, token, connection, account_id, number, timeout),
                pages,
            ):
                all_rows.extend(page.get("items") or [])
        all_rows = [row for row in all_rows if in_window(row)]
        total_requests = len(all_rows)
        total_tokens = token_total(all_rows)
        denominator_source = "request-log"
    else:
        # The state endpoint already contains cheap provider/day totals. This avoids
        # downloading every retained request just to calculate the denominator.
        total_requests = 0
        total_tokens = 0
        today = datetime.now(timezone.utc).date()
        for key, usage in (state.get("daily") or {}).items():
            day_text, separator, provider = str(key).partition("|")
            if not separator or provider != connection.get("provider", "codex"):
                continue
            try:
                day = datetime.strptime(day_text, "%Y-%m-%d").date()
            except ValueError:
                continue
            if start is not None and day < start.date():
                continue
            if day > today or not isinstance(usage, dict):
                continue
            total_requests += int(usage.get("requests") or 0)
            total_tokens += int((usage.get("tokens") or {}).get("total") or 0)
        denominator_source = "daily-provider-totals"
        if not total_requests and not total_tokens:
            fallback = [row for row in first.get("items") or [] if in_window(row)]
            total_requests = len(fallback)
            total_tokens = token_total(fallback)
            denominator_source = "first-request-page"

    sol_requests = len(sol_rows)
    sol_tokens = token_total(sol_rows)
    return {
        "windowStart": start.isoformat().replace("+00:00", "Z") if start else None,
        "requestLogTotalForAccount": int(first.get("total") or 0),
        "requestLogPages": int(first.get("pages") or 1),
        "denominatorSource": denominator_source,
        "exactWindow": exact,
        "requests": total_requests,
        "solRequests": sol_requests,
        "tokens": total_tokens,
        "solTokens": sol_tokens,
        "solRequestSharePercent": round(sol_requests * 100 / total_requests, 2) if total_requests else None,
        "solTokenSharePercent": round(sol_tokens * 100 / total_tokens, 2) if total_tokens else None,
        "models": sorted({str(row.get("model")) for row in sol_rows if row.get("model")}),
    }


def key_window_usage(
    base_url: str,
    token: str,
    connection: dict[str, Any],
    account_id: str,
    key_id: str,
    start: datetime | None,
    timeout: int,
    sol_pattern: re.Pattern[str],
) -> dict[str, Any]:
    first = request_page(base_url, token, connection, account_id, 1, timeout, key_id=key_id)

    def in_window(row: dict[str, Any]) -> bool:
        at = parse_time(row.get("at"))
        return at is not None and (start is None or at >= start)

    rows = [row for row in first.get("items") or [] if in_window(row)]
    pages = range(2, int(first.get("pages") or 1) + 1)
    with concurrent.futures.ThreadPoolExecutor(max_workers=8) as pool:
        responses = pool.map(
            lambda page: request_page(
                base_url, token, connection, account_id, page, timeout, key_id=key_id
            ),
            pages,
        )
        for response in responses:
            rows.extend(row for row in response.get("items") or [] if in_window(row))

    tokens = sum(int((row.get("tokens") or {}).get("total") or 0) for row in rows)
    sol_rows = [row for row in rows if sol_pattern.search(str(row.get("model", "")))]
    sol_tokens = sum(int((row.get("tokens") or {}).get("total") or 0) for row in sol_rows)
    return {
        "requests": len(rows),
        "tokens": tokens,
        "solRequests": len(sol_rows),
        "solTokens": sol_tokens,
        "requestLogTotal": int(first.get("total") or 0),
    }


def build_report(
    state: dict[str, Any],
    connection_id: str,
    account_id: str | None,
    sol_pattern: re.Pattern[str],
    base_url: str,
    token: str,
    timeout: int,
    exact: bool = False,
) -> dict[str, Any]:
    connections = state.get("connections") or []
    connection = next((item for item in connections if item.get("id") == connection_id), None)
    if connection is None:
        raise OpsError(f"Connection {connection_id!r} was not found")
    account = selected_account(connection, account_id)
    quota = matching_quota(account)
    remaining = quota.get("remaining") if quota else None
    used_percent = None
    if isinstance(remaining, (int, float)) and 0 <= remaining <= 100:
        used_percent = round(100 - remaining, 2)
    observed = request_log_usage(
        base_url, token, state, connection, account.get("id", ""), timeout, sol_pattern, exact
    )
    key_usage = []
    for key in key_summary(state, connection_id):
        if not key.get("enabled"):
            continue
        allowed_accounts = key.get("accountIds")
        if allowed_accounts is not None and account.get("id") not in allowed_accounts:
            continue
        usage = key_window_usage(
            base_url, token, connection, account.get("id", ""), str(key.get("id")),
            quota_window_start(quota) if quota else None, timeout, sol_pattern,
        )
        key_usage.append({**key, **usage})
    total_key_tokens = sum(int(item.get("tokens") or 0) for item in key_usage)
    total_key_requests = sum(int(item.get("requests") or 0) for item in key_usage)
    for item in key_usage:
        item["tokenSharePercent"] = round(item["tokens"] * 100 / total_key_tokens, 2) if total_key_tokens else None
        item["requestSharePercent"] = round(item["requests"] * 100 / total_key_requests, 2) if total_key_requests else None
        item["estimatedAccountQuotaUsedPercent"] = (
            round(used_percent * item["tokenSharePercent"] / 100, 2)
            if isinstance(used_percent, (int, float)) and isinstance(item["tokenSharePercent"], (int, float))
            else None
        )
    return {
        "checkedAt": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
        "connection": {
            "id": connection.get("id"),
            "name": connection.get("name"),
            "provider": connection.get("provider"),
            "syncedAt": connection.get("syncedAt"),
            "modelsMatchingSol": [m for m in connection.get("models") or [] if sol_pattern.search(str(m))],
        },
        "account": {
            "id": account.get("id"),
            "name": account.get("name"),
            "email": account.get("email"),
            "plan": account.get("plan"),
            "status": account.get("status"),
            "quota": quota,
            "quotaUsedPercent": used_percent,
            "quotaNote": "Provider quota is account-level; Funnel does not expose an exact per-model Sol slice.",
        },
        "keys": key_summary(state, connection_id),
        "keyUsage": {
            "basis": "retained request log in the current provider quota window",
            "totalTokens": total_key_tokens,
            "totalRequests": total_key_requests,
            "items": key_usage,
        },
        "observedRequestUsage": observed,
    }


def print_report(report: dict[str, Any]) -> None:
    connection = report["connection"]
    account = report["account"]
    quota = account.get("quota") or {}
    print(f"Funnel: {connection.get('name')} ({connection.get('id')})")
    print(f"Account: {account.get('email') or account.get('name')} [{account.get('plan')}, {account.get('status')}]")
    if quota:
        used = account.get("quotaUsedPercent")
        used_text = f"{used:.2f}% used" if isinstance(used, (int, float)) else "used percentage unavailable"
        print(f"Quota {quota.get('label')}: {used_text}; remaining {quota.get('remaining')}%; resets {quota.get('resetsAt')}")
    else:
        print("Quota: unavailable")
    print("\nKeys with access:")
    for key in report["keys"]:
        scope = "all accounts" if key.get("accountIds") is None else ",".join(key.get("accountIds") or [])
        models = "all models" if key.get("models") is None else ",".join(key.get("models") or [])
        state = "enabled" if key.get("enabled") else "disabled"
        print(f"- {key.get('name')} ({key.get('prefix')}, {state}); accounts: {scope}; models: {models}")
    key_usage = report["keyUsage"]
    print("\nUsage split across enabled keys in the current quota window:")
    for item in key_usage["items"]:
        print(
            f"- {item.get('name')}: {item.get('tokenSharePercent')}% of observed tokens, "
            f"{item.get('requestSharePercent')}% of requests; estimated "
            f"{item.get('estimatedAccountQuotaUsedPercent')}% of the provider's used quota"
        )
    observed = report["observedRequestUsage"]
    print("\nObserved retained request log in the current quota window:")
    print(f"- Sol requests: {observed['solRequests']}/{observed['requests']} ({observed['solRequestSharePercent']}%)")
    print(f"- Sol tokens: {observed['solTokens']:,}/{observed['tokens']:,} ({observed['solTokenSharePercent']}%)")
    print(f"- Denominator: {observed['denominatorSource']} (exact={observed['exactWindow']})")
    print("- Exact provider quota usage is account-level; the Sol shares above are local-log ratios, not a provider-reported Sol quota percentage.")


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--env-file", type=Path, default=DEFAULT_ENV_FILE)
    parser.add_argument("--connection", default=None, help="Connection id, default FUNNEL_CONNECTION_ID or codex")
    parser.add_argument("--account", default=None, help="Account id, default FUNNEL_ACCOUNT_ID or first active account")
    parser.add_argument("--sol-regex", default=None, help="Regex for Sol models, default FUNNEL_SOL_PATTERN or (?i)sol")
    parser.add_argument("--refresh", action="store_true", help="Refresh the selected native account quota before reading state")
    parser.add_argument("--json", action="store_true", help="Print machine-readable JSON")
    parser.add_argument("--exact", action="store_true", help="Download every retained request row for an exact window denominator")
    args = parser.parse_args(argv)

    try:
        values = load_env(args.env_file)
        base_url = required(values, "FUNNEL_BASE_URL")
        timeout = int_value(values, "FUNNEL_TIMEOUT_SECONDS", 15)
        connection_id = args.connection or env_value(values, "FUNNEL_CONNECTION_ID", "codex") or "codex"
        account_id = args.account or env_value(values, "FUNNEL_ACCOUNT_ID")
        pattern_text = args.sol_regex or env_value(values, "FUNNEL_SOL_PATTERN", "(?i)sol") or "(?i)sol"
        try:
            sol_pattern = re.compile(pattern_text)
        except re.error as exc:
            raise OpsError(f"Invalid Sol regex: {exc}") from exc
        token = fetch_admin_token(values, timeout)
        if args.refresh:
            # Read state first so account selection follows the current deployment.
            state = api_json(base_url, token, "state", timeout)
            connection = next((item for item in state.get("connections", []) if item.get("id") == connection_id), None)
            if connection is None:
                raise OpsError(f"Connection {connection_id!r} was not found")
            account = selected_account(connection, account_id)
            sync_path = quote(str(account.get("id", "")), safe="") + "/sync"
            api_json(base_url, token, f"accounts/{sync_path}", timeout, method="POST")
        state = api_json(base_url, token, "state", timeout)
        report = build_report(state, connection_id, account_id, sol_pattern, base_url, token, timeout, args.exact)
        if args.json:
            print(json.dumps(report, ensure_ascii=False, indent=2))
        else:
            print_report(report)
        return 0
    except OpsError as exc:
        print(f"ops: {exc}", file=sys.stderr)
        return 2


if __name__ == "__main__":
    raise SystemExit(main())