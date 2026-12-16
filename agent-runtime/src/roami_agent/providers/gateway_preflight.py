"""Trusted route preflight over the private Go model gateway socket."""

import hashlib

import httpx

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.local_ipc import LocalEndpointTransport
from roami_agent.providers.local_gateway import gateway_socket


def configured_route(settings, role):
    route = settings.route(role)
    return {
        "role": role,
        "model": route.name,
        "routeId": hashlib.sha256(
            (route.endpoint.rstrip("/") + "\0" + route.name).encode()
        ).hexdigest(),
    }


async def check_route(settings, route):
    socket = gateway_socket(settings.model_gateway_socket)
    if not socket:
        raise DomainError("MODEL_GATEWAY_REQUIRED", 503)
    try:
        async with httpx.AsyncClient(
            transport=LocalEndpointTransport(socket),
            timeout=28,
        ) as client:
            response = await client.post("http://roami-model/internal/route-preflight", json=route)
            response.raise_for_status()
            evidence = response.json()["data"]
        if not isinstance(evidence, list) or not 1 <= len(evidence) <= 3:
            raise ValueError
        for step, (layer, statuses) in zip(
            evidence,
            (
                ("configuration", {"ok", "blocked"}),
                ("cache", {"hit", "miss"}),
                ("admission", {"ok", "blocked"}),
            ),
            strict=False,
        ):
            if (
                not isinstance(step, dict)
                or step.get("layer") != layer
                or step.get("status") not in statuses
            ):
                raise ValueError
        if len(evidence) == 2 or (len(evidence) == 1 and evidence[0]["status"] != "blocked"):
            raise ValueError
    except httpx.TimeoutException as exc:
        raise DomainError("MODEL_GATEWAY_TIMEOUT", 503) from exc
    except httpx.HTTPStatusError as exc:
        status_code = exc.response.status_code
        if status_code == 429:
            raise DomainError("MODEL_GATEWAY_RATE_LIMITED", 429) from exc
        if status_code in {408, 502, 503, 504}:
            raise DomainError("MODEL_GATEWAY_UNAVAILABLE", 503) from exc
        if status_code in {401, 403}:
            raise DomainError("MODEL_GATEWAY_UNAUTHORIZED", status_code) from exc
        if status_code == 404:
            raise DomainError("MODEL_GATEWAY_ENDPOINT_UNSUPPORTED", 404) from exc
        if status_code in {400, 422}:
            raise DomainError("MODEL_GATEWAY_REQUEST_INVALID", status_code) from exc
        if status_code >= 500:
            raise DomainError("MODEL_GATEWAY_PREFLIGHT_FAILED", 503) from exc
        raise DomainError("MODEL_GATEWAY_PREFLIGHT_REJECTED", status_code) from exc
    except (httpx.ConnectError, httpx.NetworkError, httpx.RemoteProtocolError) as exc:
        raise DomainError("MODEL_GATEWAY_UNAVAILABLE", 503) from exc
    except (httpx.HTTPError, ValueError, TypeError, KeyError) as exc:
        raise DomainError("MODEL_GATEWAY_PREFLIGHT_UNCONFIRMED", 503) from exc
    return evidence
