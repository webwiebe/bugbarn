"""Monitor check-ins: the heartbeat a scheduled job sends so BugBarn can tell when it goes quiet."""

from __future__ import annotations

import datetime
from dataclasses import dataclass
from typing import Any

CHECK_IN_STATUSES = ("ok", "error")


@dataclass
class CheckIn:
    """A heartbeat for a check-in monitor, delivered through the transport queue."""

    slug: str
    body: dict[str, Any]


def duration(value: float | int | datetime.timedelta | str | None) -> str | None:
    """Format an interval or grace as the Go duration string the server parses.

    Raises ValueError for a number that is not positive.
    """
    if value is None:
        return None
    if isinstance(value, str):
        return value or None
    seconds = value.total_seconds() if isinstance(value, datetime.timedelta) else float(value)
    if seconds <= 0:
        raise ValueError("a duration must be positive")
    return f"{int(seconds)}s" if seconds == int(seconds) else f"{seconds}s"


def build_check_in(
    slug: str,
    status: str = "ok",
    *,
    interval: float | int | datetime.timedelta | str | None = None,
    grace: float | int | datetime.timedelta | str | None = None,
    schedule: str | None = None,
    timezone: str | None = None,
    message: str | None = None,
) -> CheckIn | None:
    """Validate the arguments of ``check_in`` and shape the request body.

    Returns None for a check-in the server would answer 400, and never raises: a
    monitoring call must not break the job it reports on (sdks/check-in-contract.json,
    "refused").
    """
    if status not in CHECK_IN_STATUSES:
        return None
    if (interval is not None and schedule) or (timezone and not schedule):
        return None
    body: dict[str, Any] = {"status": status}
    try:
        interval_text = duration(interval)
        grace_text = duration(grace)
    except ValueError:
        return None
    if interval_text:
        body["interval"] = interval_text
    if grace_text:
        body["grace"] = grace_text
    if schedule:
        body["schedule"] = schedule
    if timezone:
        body["timezone"] = timezone
    if message:
        body["message"] = message
    return CheckIn(slug=slug, body=body)
