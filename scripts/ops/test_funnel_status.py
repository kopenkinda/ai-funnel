"""Unit tests for the read-only Funnel ops inspector."""

import tempfile
import unittest
from pathlib import Path

from funnel_key_quota import usage_from_hourly
from funnel_status import (
    key_summary,
    load_env,
    matching_quota,
    quota_window_start,
)


class FunnelStatusTests(unittest.TestCase):
    def test_load_env_is_not_shell_evaluated(self):
        with tempfile.TemporaryDirectory() as directory:
            path = Path(directory) / ".env"
            path.write_text("export HOST=IT\nTOKEN='value with spaces'\n# comment\n", encoding="utf-8")
            self.assertEqual(load_env(path), {"HOST": "IT", "TOKEN": "value with spaces"})

    def test_weekly_quota_and_window_start(self):
        quota = {"label": "7d", "remaining": 69, "resetsAt": "2026-12-21T22:57:01Z"}
        self.assertEqual(matching_quota({"quotas": [quota]}), quota)
        self.assertEqual(
            quota_window_start(quota).isoformat(),
            "2026-12-14T22:57:01+00:00",
        )

    def test_hourly_key_usage_filters_provider_window(self):
        data = {
            "hourly": {
                "2026-12-14T22:00:00Z|codex|key": {"requests": 2, "tokens": {"total": 10}},
                "2026-12-14T23:00:00Z|codex|key": {"requests": 3, "tokens": {"total": 20}},
                "2026-12-14T23:00:00Z|custom|key": {"requests": 99, "tokens": {"total": 99}},
            }
        }
        result = usage_from_hourly(data, "codex", "key", None)
        self.assertEqual(result, {"requests": 5, "tokens": 30})

    def test_key_summary_filters_connection_without_exposing_secret(self):
        state = {
            "keys": [
                {
                    "id": "one",
                    "name": "Public",
                    "prefix": "sk-af-ab",
                    "hash": "must-not-be-returned",
                    "enabled": True,
                    "grants": [{"connectionId": "codex", "accountIds": None, "models": None}],
                },
                {
                    "id": "two",
                    "name": "Other",
                    "prefix": "sk-af-cd",
                    "enabled": True,
                    "grants": [{"connectionId": "custom", "accountIds": None, "models": None}],
                },
            ]
        }
        result = key_summary(state, "codex")
        self.assertEqual([item["id"] for item in result], ["one"])
        self.assertNotIn("hash", result[0])


if __name__ == "__main__":
    unittest.main()