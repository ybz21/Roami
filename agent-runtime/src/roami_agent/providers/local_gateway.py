"""Route configured model calls through the host's private Go accounting socket."""

import os
from datetime import UTC, datetime

import httpx

from roami_agent.protocol.errors import ModelAdmissionRejected
from roami_agent.protocol.local_ipc import LocalEndpointTransport
from roami_agent.providers.request_receipts import GATEWAY_EXTENSION


class LocalGatewayTransport(httpx.AsyncBaseTransport):
    def __init__(self, socket, role, route_id=None):
        self.transport = LocalEndpointTransport(socket) if socket else None
        self.role, self.route_id = role, route_id

    async def handle_async_request(self, request):
        if self.transport is None:
            raise ModelAdmissionRejected("MODEL_GATEWAY_REQUIRED", 503)
        headers = dict(request.headers)
        for key in list(headers):
            if key in {"authorization", "x-api-key", "api-key"} or key.startswith("x-roami-"):
                headers.pop(key)
        if self.route_id:
            headers["X-Roami-Model-Route"] = self.route_id
        headers["X-Roami-Model-Role"] = self.role
        forwarded = httpx.Request(
            request.method,
            "http://roami-model/v1/chat/completions",
            headers=headers,
            stream=request.stream,
            extensions=request.extensions,
        )
        response = await self.transport.handle_async_request(forwarded)
        response.extensions[GATEWAY_EXTENSION] = True
        code = response.headers.get("x-roami-model-error")
        if response.status_code >= 400 and code in {
            "MODEL_PROXY_DAILY_LIMIT",
            "MODEL_PROXY_USAGE_PENDING",
            "MODEL_PROXY_USAGE_UNKNOWN",
            "MODEL_GATEWAY_STORAGE_FAILED",
            "MODEL_GATEWAY_UNAVAILABLE",
            "MODEL_GATEWAY_REQUIRED",
            "MODEL_GATEWAY_KEY_DISABLED",
            "MODEL_GATEWAY_UNAUTHORIZED",
            "MODEL_NOT_CONFIGURED",
            "MODEL_ROUTE_DISABLED",
            "MODEL_ROUTE_NO_AVAILABLE_MEMBER",
            "INVALID_MODEL_PROTOCOL",
            "MODEL_GATEWAY_ROUTE_CHANGED",
            "MODEL_GATEWAY_CONFIGURATION_INVALID",
            "INVALID_MODEL_CONFIG",
        }:
            retry_after = (
                route_retry_after(response.headers)
                if code == "MODEL_ROUTE_NO_AVAILABLE_MEMBER" and response.status_code == 503
                else None
            )
            await response.aclose()
            raise ModelAdmissionRejected(code, response.status_code, retry_after=retry_after)
        return response

    async def aclose(self):
        if self.transport is not None:
            await self.transport.aclose()


def route_retry_after(headers):
    delay = headers.get("retry-after", "")
    if 0 < len(delay) <= 8 and delay.isascii() and delay.isdecimal():
        return int(delay)
    ready_at = headers.get("x-roami-model-next-available-at", "")
    if ready_at.endswith("Z"):
        try:
            ready = datetime.fromisoformat(ready_at)
        except ValueError:
            return None
        return max(0, (ready - datetime.now(UTC)).total_seconds())
    return None


def gateway_socket(socket=None):
    return socket or os.environ.get("ROAMI_MODEL_GATEWAY_SOCKET")


def local_gateway_client(role, timeout, *, socket=None, route_id=None):
    return httpx.AsyncClient(
        transport=LocalGatewayTransport(gateway_socket(socket), role, route_id),
        timeout=httpx.Timeout(timeout or None, connect=10),
        follow_redirects=False,
    )
