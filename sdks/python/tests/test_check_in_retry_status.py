from __future__ import annotations

import io
import unittest
import urllib.error
from contextlib import redirect_stderr
from unittest import mock

from bugbarn.client import CheckIn, Transport


def _http_error(code: int) -> urllib.error.HTTPError:
    return urllib.error.HTTPError("http://x/", code, "status", {}, io.BytesIO(b""))  # type: ignore[arg-type]


class _Response:
    def __enter__(self) -> "_Response":
        return self

    def __exit__(self, *exc) -> None:
        return None

    def read(self) -> bytes:
        return b""


def _transport() -> Transport:
    transport = Transport(api_key="k", endpoint="http://127.0.0.1:9/api/v1/events")
    transport.check_in_retry_delays = (0.0, 0.0, 0.0)
    return transport


class CheckInRetryStatusTest(unittest.TestCase):
    def _attempts(self, answers: list[object]) -> int:
        transport = _transport()
        calls = []

        def urlopen(request, timeout=None):
            calls.append(request)
            answer = answers[len(calls) - 1]
            if isinstance(answer, BaseException):
                raise answer
            return answer

        with mock.patch("urllib.request.urlopen", urlopen), redirect_stderr(io.StringIO()):
            transport._send_check_in(CheckIn(slug="a", body={"status": "ok"}))
        transport.close()
        return len(calls)

    def test_a_503_is_retried_until_the_ingest_answers(self) -> None:
        self.assertEqual(self._attempts([_http_error(503), _http_error(429), _Response()]), 3)

    def test_a_permanent_refusal_is_not_retried(self) -> None:
        self.assertEqual(self._attempts([_http_error(403)]), 1)

    def test_a_503_that_never_clears_stops_after_the_last_attempt(self) -> None:
        self.assertEqual(self._attempts([_http_error(503)] * 3), 3)


if __name__ == "__main__":
    unittest.main()
