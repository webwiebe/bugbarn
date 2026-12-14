"""The shared check-in contract, sdks/check-in-contract.json, run against this SDK.

The Go and TypeScript SDKs run the same cases, so the three copies of the URL, body and
refusal rules cannot drift apart.
"""

from __future__ import annotations

import json
import pathlib
import re
import unittest

from bugbarn.checkin import build_check_in
from bugbarn.transport import Transport

CONTRACT = json.loads((pathlib.Path(__file__).resolve().parents[2] / "check-in-contract.json").read_text())


def wire_seconds(text: str) -> float:
    """Read a duration text in any SDK's spelling (3600s, 1h, 1h0m0s) as seconds."""
    parts = re.findall(r"(\d+(?:\.\d+)?)([hms])", text)
    assert parts, f"not a duration: {text}"
    return sum(float(n) * {"h": 3600, "m": 60, "s": 1}[unit] for n, unit in parts)


class CheckInContractTests(unittest.TestCase):
    def test_urls_follow_the_contract(self) -> None:
        for case in CONTRACT["urls"]:
            transport = Transport(api_key="k", endpoint=case["endpoint"])
            try:
                self.assertEqual(transport._check_in_url(case["slug"]), case["url"], case)
            finally:
                transport.close(timeout=0.1)

    def test_bodies_follow_the_contract(self) -> None:
        for case in CONTRACT["bodies"]:
            options = {key: case[key] for key in ("interval", "grace", "schedule", "timezone", "message") if key in case}
            body = dict(build_check_in("job", case["status"], **options).body)
            for key in ("interval", "grace"):
                if key in body:
                    body[key] = wire_seconds(body[key])
            self.assertEqual(body, case["wire"], case["name"])

    def test_refused_check_ins_return_none_and_raise_nothing(self) -> None:
        for case in CONTRACT["refused"]:
            options = {key: case[key] for key in ("interval", "schedule", "timezone") if key in case}
            self.assertIsNone(build_check_in("job", case["status"], **options), case["name"])


if __name__ == "__main__":
    unittest.main()
