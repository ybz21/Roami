"""Only the host's private model relay may supply relayed request receipts."""

from roami_agent.protocol.local_ipc import LocalEndpointTransport
from roami_agent.providers.request_receipts import BRIDGE_EXTENSION


class PrivateModelBridgeTransport(LocalEndpointTransport):
    def __init__(self, socket):
        super().__init__(socket)

    async def handle_async_request(self, request):
        response = await super().handle_async_request(request)
        response.extensions[BRIDGE_EXTENSION] = True
        return response
