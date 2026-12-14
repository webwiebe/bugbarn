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


def duration(value: float | int | datetime.timedelta | str | None, name: str) -> str | None:
    """Format an interval or grace as the Go duration string the server parses."""
    if value is None:
        return None
    if isinstance(value, str):
        return value or None
    seconds = value.total_seconds() if isinstance(value, datetime.timedelta) else float(value)
    if seconds <= 0:
        raise ValueError(f"{name} must be positive")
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
) -> CheckIn:
    """Validate the arguments of ``check_in`` and shape the request body."""
    if status not in CHECK_IN_STATUSES:
        raise ValueError(f"status must be one of {CHECK_IN_STATUSES}, got {status!r}")
    if interval is not None and schedule:
        raise ValueError("pass interval or schedule, not both")
    if timezone and not schedule:
        raise ValueError("timezone needs a schedule")
    body: dict[str, Any] = {"status": status}
    interval_text = duration(interval, "interval")
    grace_text = duration(grace, "grace")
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
