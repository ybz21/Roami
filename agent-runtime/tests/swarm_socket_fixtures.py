import httpx

from roami_agent.server.swarm_socket_auth import CONNECTION_ID, PEER_PID, SwarmSocketAuth


def peer_transport(app, pid=123, connection="socket-fixture"):
    async def dispatch(scope, receive, send):
        scope.update({PEER_PID: pid, CONNECTION_ID: connection})
        await app(scope, receive, send)

    return httpx.ASGITransport(dispatch)


def host_transport(factory, runtime, **options):
    app = factory(runtime, socket_auth=SwarmSocketAuth(parent_pid=123), **options)
    return peer_transport(app)
