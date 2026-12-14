"""The process-wide client: ``init``, ``capture_exception``, ``check_in`` and the exit hooks.

Payload shape lives in ``envelope``, delivery in ``transport`` and check-in bodies in
``checkin``. This module only holds the one transport and the settings every event shares.
"""

from __future__ import annotations

import atexit
import datetime
import sys
import threading
from typing import Any, Optional

from .checkin import CHECK_IN_STATUSES, CheckIn, build_check_in
from .envelope import SDK_NAME, SDK_VERSION, Envelope, StackFrame, build_event
from .transport import DEFAULT_ENDPOINT, Transport

__all__ = [
    "CHECK_IN_STATUSES",
    "DEFAULT_ENDPOINT",
    "SDK_NAME",
    "SDK_VERSION",
    "CheckIn",
    "Envelope",
    "StackFrame",
    "Transport",
    "capture_exception",
    "check_in",
    "dropped_count",
    "flush",
    "init",
    "shutdown",
]

_transport: Transport | None = None
_install_hook = False
_atexit_registered = False
_default_attributes: dict[str, Any] = {}


def _excepthook(exc_type, exc, tb) -> None:
    capture_exception(exc)
    # The interpreter exits right after this hook, so drain now; the daemon
    # transport thread would otherwise take the event down with it.
    flush(timeout=2.0)
    sys.__excepthook__(exc_type, exc, tb)


def _install_threading_hook() -> None:
    previous = threading.excepthook

    def hook(args) -> None:
        if args.exc_value is not None and args.exc_type is not SystemExit:
            capture_exception(args.exc_value)
        previous(args)

    threading.excepthook = hook


def init(
    *,
    api_key: str,
    endpoint: str = DEFAULT_ENDPOINT,
    install_excepthook: bool = False,
    transport: Transport | None = None,
    project: str | None = None,
    environment: str | None = None,
    release: str | None = None,
) -> None:
    """Start reporting. *project* is sent as the X-BugBarn-Project header (needed by
    setup keys); *environment* and *release* become attributes on every event."""
    global _transport, _install_hook, _atexit_registered, _default_attributes
    _transport = transport or Transport(api_key=api_key, endpoint=endpoint, project=project)
    _default_attributes = {
        key: value
        for key, value in (("environment", environment), ("release", release))
        if value
    }
    if install_excepthook and not _install_hook:
        sys.excepthook = _excepthook
        _install_threading_hook()
        _install_hook = True
    if not _atexit_registered:
        atexit.register(lambda: shutdown(timeout=2.0))
        _atexit_registered = True


def flush(timeout: float = 2.0) -> bool:
    """Drain all queued events within *timeout* seconds. Returns True if fully drained."""
    if _transport is None:
        return True
    return _transport.flush(timeout=timeout)


def dropped_count() -> int:
    """How many messages the SDK refused because its queue was full. 0 before init."""
    return 0 if _transport is None else int(getattr(_transport, "dropped", 0))


def shutdown(timeout: float = 2.0) -> bool:
    """Flush queued events, stop the background worker, and detach the global transport."""
    global _transport
    if _transport is None:
        return True
    drained = _transport.close(timeout=timeout)
    _transport = None
    return drained


def capture_exception(
    exc: BaseException | str | object,
    *,
    attributes: Optional[dict[str, Any]] = None,
    tags: Optional[dict[str, Any]] = None,
    extra: Optional[dict[str, Any]] = None,
) -> bool:
    if _transport is None:
        return False
    return _transport.submit(
        build_event(
            exc, defaults=_default_attributes, attributes=attributes, tags=tags, extra=extra
        )
    )


def check_in(
    slug: str,
    status: str = "ok",
    *,
    interval: float | int | datetime.timedelta | str | None = None,
    grace: float | int | datetime.timedelta | str | None = None,
    schedule: str | None = None,
    timezone: str | None = None,
    message: str | None = None,
) -> bool:
    """Report that a scheduled job ran. *status* is ``"ok"`` or ``"error"``.

    Pass *interval* (seconds, a ``timedelta`` or a duration string such as ``"1h"``) the
    first time to create the monitor; BugBarn raises an issue when the next check-in is
    late by more than *grace*. Jobs that run at fixed times pass *schedule* instead, a
    5-field cron expression, with *timezone* as an IANA name such as ``"Europe/Amsterdam"``
    (UTC when left out). Use *interval* or *schedule* on a monitor, not both. Delivery is
    asynchronous like events: call ``flush()`` before a short-lived process exits. Returns
    False, and sends nothing, when the client is not initialised, the queue is full, the
    transport cannot carry check-ins, the status is unknown, *interval* and *schedule* are
    both given, *timezone* has no *schedule* or a duration is not positive.
    """
    item = build_check_in(
        slug, status, interval=interval, grace=grace, schedule=schedule, timezone=timezone, message=message
    )
    if item is None or _transport is None:
        return False
    submit = getattr(_transport, "submit_check_in", None)
    if submit is None:
        return False
    return bool(submit(item))
