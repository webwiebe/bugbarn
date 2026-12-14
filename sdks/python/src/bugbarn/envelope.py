"""The event payload: what one captured error looks like on the wire."""

from __future__ import annotations

import datetime
import traceback
from dataclasses import dataclass, field
from typing import Any, List, Optional

from .breadcrumbs import Breadcrumb, get_breadcrumbs
from .user import UserContext, get_user

SDK_NAME = "bugbarn.python"
SDK_VERSION = "1.4.5"


@dataclass
class StackFrame:
    function: str | None = None
    file: str | None = None
    line: int | None = None
    column: int | None = None
    module: str | None = None


@dataclass
class Envelope:
    timestamp: str
    severityText: str
    body: str
    exception_type: str
    exception_message: str
    stacktrace: list[StackFrame] | None = None
    attributes: dict[str, Any] = field(default_factory=dict)
    tags: dict[str, Any] = field(default_factory=dict)
    extra: dict[str, Any] = field(default_factory=dict)
    sender: dict[str, Any] = field(
        default_factory=lambda: {"sdk": {"name": SDK_NAME, "version": SDK_VERSION}}
    )
    user: Optional[UserContext] = None
    breadcrumbs: Optional[List[Breadcrumb]] = None
    trace_id: Optional[str] = None

    def to_payload(self) -> dict[str, Any]:
        payload: dict[str, Any] = {
            "timestamp": self.timestamp,
            "severityText": self.severityText,
            "body": self.body,
            "exception": {
                "type": self.exception_type,
                "message": self.exception_message,
            },
            "attributes": self.attributes,
            "tags": self.tags,
            "extra": self.extra,
            "sender": self.sender,
        }
        if self.stacktrace:
            payload["exception"]["stacktrace"] = [frame.__dict__ for frame in self.stacktrace]
        if self.trace_id:
            payload["traceId"] = self.trace_id
        if self.user:
            payload["user"] = self.user.to_dict()
        if self.breadcrumbs:
            payload["breadcrumbs"] = [c.to_dict() for c in self.breadcrumbs]
        return payload



def with_environment(attributes: dict[str, Any]) -> dict[str, Any]:
    """Mirror the environment into ``deployment.environment``, the OpenTelemetry key
    the server turns into the environment facet. A caller-set ``deployment.environment``
    wins, and a per-call ``environment`` flows into the mirror like the TypeScript SDK."""
    environment = attributes.get("environment")
    if environment and "deployment.environment" not in attributes:
        attributes["deployment.environment"] = environment
    return attributes


def normalize_exception(exc: BaseException | str | object) -> BaseException:
    if isinstance(exc, BaseException):
        return exc
    if isinstance(exc, str):
        return Exception(exc)
    return Exception("Unknown error")


def extract_stacktrace(tb) -> list[StackFrame] | None:
    if tb is None:
        return None

    frames: list[StackFrame] = []
    for frame in traceback.extract_tb(tb):
        module = frame.filename.rsplit("/", 1)[-1] if frame.filename else None
        frames.append(
            StackFrame(
                function=frame.name or None,
                file=frame.filename or None,
                line=frame.lineno or None,
                column=None,
                module=module,
            )
        )
    return frames or None


def current_trace_id() -> str | None:
    """Trace id of the active OpenTelemetry span, when opentelemetry is installed."""
    try:
        from opentelemetry import trace
    except ImportError:
        return None
    try:
        ctx = trace.get_current_span().get_span_context()
    except Exception:
        return None
    if not ctx.is_valid:
        return None
    return format(ctx.trace_id, "032x")


def now_iso() -> str:
    return datetime.datetime.now(datetime.timezone.utc).isoformat()


def build_event(
    exc: BaseException | str | object,
    *,
    defaults: Optional[dict[str, Any]] = None,
    attributes: Optional[dict[str, Any]] = None,
    tags: Optional[dict[str, Any]] = None,
    extra: Optional[dict[str, Any]] = None,
) -> Envelope:
    normalized = normalize_exception(exc)
    crumbs = get_breadcrumbs()
    return Envelope(
        timestamp=now_iso(),
        severityText="ERROR",
        body=str(normalized),
        exception_type=type(normalized).__name__,
        exception_message=str(normalized),
        stacktrace=extract_stacktrace(normalized.__traceback__),
        attributes=with_environment({**(defaults or {}), **(attributes or {})}),
        tags=tags or {},
        extra=extra or {},
        user=get_user(),
        breadcrumbs=crumbs if crumbs else None,
        trace_id=current_trace_id(),
    )
