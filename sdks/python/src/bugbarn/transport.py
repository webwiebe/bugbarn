"""Delivery: a queue and one worker thread that posts events and check-ins to the ingest."""

from __future__ import annotations

import json
import queue
import sys
import threading
import urllib.error
import urllib.parse
import urllib.request
from typing import Any

from .checkin import CheckIn
from .envelope import SDK_VERSION, Envelope

DEFAULT_ENDPOINT = "/api/v1/events"


class Transport:
    # A monitor check-in is the one message whose loss raises an alert, so it gets a
    # longer read limit than an event and is retried when the ingest is slow or
    # unreachable. Seconds to wait before each attempt.
    check_in_timeout: float = 10.0
    check_in_retry_delays: tuple[float, ...] = (0.0, 2.0, 5.0)

    def __init__(
        self,
        api_key: str,
        endpoint: str = DEFAULT_ENDPOINT,
        maxsize: int = 256,
        project: str | None = None,
    ) -> None:
        self.api_key = api_key
        self.project = project
        if endpoint and "/api/" not in endpoint:
            self.endpoint = endpoint.rstrip("/") + DEFAULT_ENDPOINT
        else:
            self.endpoint = endpoint
        self.queue: "queue.Queue[Envelope | CheckIn]" = queue.Queue(maxsize=maxsize)
        self._closed = threading.Event()
        self._warned: set[str] = set()
        self._dropped = 0
        self._dropped_lock = threading.Lock()
        self._worker = threading.Thread(target=self._run, name="bugbarn-transport", daemon=True)
        self._worker.start()

    @property
    def dropped(self) -> int:
        """Messages refused because the queue was full, since this transport started."""
        with self._dropped_lock:
            return self._dropped

    def _count_drop(self) -> None:
        with self._dropped_lock:
            self._dropped += 1

    def submit(self, event: Envelope) -> bool:
        try:
            self.queue.put_nowait(event)
            return True
        except queue.Full:
            self._count_drop()
            # The class method is called directly because a subclass may override
            # _warn_once with another signature, and a raise here would reach the caller.
            Transport._warn_once(self, "event", "queue full")
            return False

    def submit_check_in(self, check_in: CheckIn) -> bool:
        try:
            self.queue.put_nowait(check_in)
            return True
        except queue.Full:
            self._count_drop()
            # Same direct call as submit(): a subclass may override _warn_once.
            Transport._warn_once(self, "check-in", f"queue full, {check_in.slug} not sent")
            return False

    def flush(self, timeout: float = 2.0) -> bool:
        """Drain the in-flight queue within *timeout* seconds. Returns True if drained."""
        joiner = threading.Thread(target=self.queue.join, daemon=True)
        joiner.start()
        joiner.join(timeout=timeout)
        return not joiner.is_alive()

    def close(self, timeout: float = 2.0) -> bool:
        """Flush remaining events then stop the transport thread."""
        drained = self.flush(timeout=timeout)
        self._closed.set()
        self._worker.join(timeout=0.1)
        return drained

    def _run(self) -> None:
        while not self._closed.is_set():
            try:
                event = self.queue.get(timeout=0.1)
            except queue.Empty:
                continue
            try:
                self._send(event)
            except Exception as err:
                # This thread is the only sender, so anything that escapes here loses
                # every later message with no further sign. The class method is called
                # directly because a subclass may override _warn_once with another
                # signature, and a raise from this handler would end the thread too.
                what = "check-in" if isinstance(event, CheckIn) else "event"
                Transport._warn_once(self, what, f"send failed: {type(err).__name__}")
            finally:
                self.queue.task_done()

    def _send(self, event: Envelope | CheckIn) -> None:
        if isinstance(event, CheckIn):
            self._send_check_in(event)
        else:
            self._post(self.endpoint, event.to_payload(), "event")

    def _check_in_url(self, slug: str) -> str:
        """Check-ins live next to the events endpoint: the text before ``/api/`` is the server."""
        base = self.endpoint.split("/api/", 1)[0] if "/api/" in self.endpoint else self.endpoint.rstrip("/")
        return f"{base}/api/v1/monitors/{urllib.parse.quote(slug, safe='')}/check-ins"

    def _send_check_in(self, check_in: CheckIn) -> None:
        url = self._check_in_url(check_in.slug)
        last = len(self.check_in_retry_delays) - 1
        for attempt, delay in enumerate(self.check_in_retry_delays):
            if delay and self._closed.wait(delay):
                return
            if self._post(url, check_in.body, "check-in", timeout=self.check_in_timeout, warn=attempt == last):
                return

    def _post(self, url: str, body: dict[str, Any], what: str, *, timeout: float = 2, warn: bool = True) -> bool:
        """Send one request. True when the ingest gave a final answer, even a permanent
        HTTP refusal; False when the request did not get through or the ingest said to
        try again (429 or a 5xx), which is worth a retry. *warn* False holds the
        warning back for a caller that will try again."""
        payload = json.dumps(body).encode("utf-8")
        headers = {
            "content-type": "application/json",
            # urllib's default agent is blocked by Cloudflare browser-signature rules (error 1010).
            "user-agent": f"bugbarn-python/{SDK_VERSION}",
            "x-bugbarn-api-key": self.api_key,
        }
        if self.project:
            headers["x-bugbarn-project"] = self.project
        request = urllib.request.Request(url, data=payload, method="POST", headers=headers)

        try:
            with urllib.request.urlopen(request, timeout=timeout) as response:
                response.read()
        except urllib.error.HTTPError as err:
            retryable = err.code == 429 or err.code >= 500
            if warn or not retryable:
                self._warn_once(what, f"ingest answered HTTP {err.code}")
            return not retryable
        except urllib.error.URLError as err:
            if warn:
                self._warn_once(what, f"ingest unreachable: {reason_name(err)}")
            return False
        except OSError as err:
            # A read timeout or a reset connection after the request went out is not a
            # URLError. Letting it escape ends the transport thread for good.
            if warn:
                self._warn_once(what, f"ingest failed: {type(err).__name__}")
            return False
        return True

    def _warn_once(self, what: str, reason: str) -> None:
        key = f"{what}:{reason}"
        if key in self._warned or len(self._warned) >= 20:
            return
        self._warned.add(key)
        print(f"bugbarn: {what} dropped, {reason} ({self.endpoint})", file=sys.stderr)


def reason_name(err: urllib.error.URLError) -> str:
    """The type name of what stopped a request. The reason's text can hold addresses or URLs."""
    reason = err.reason
    return type(reason if isinstance(reason, BaseException) else err).__name__
