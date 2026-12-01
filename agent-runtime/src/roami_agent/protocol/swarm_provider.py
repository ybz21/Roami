"""Validate a public provider summary against its member binding."""

from roami_agent.protocol.errors import DomainError


def provider_summary(provider, member):
    if provider and (
        provider["executor"] != member["executor"] or provider["model"] != member["model"]
    ):
        raise DomainError("SWARM_PROVIDER_BINDING_CONFLICT", 409)
    return provider
