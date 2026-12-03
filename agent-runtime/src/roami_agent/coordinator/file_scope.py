"""Bind Main file reads to the workspace registered by its scope provider."""

from roami_agent.protocol.errors import DomainError


class FileScope:
    def __init__(self, scopes, coordination):
        self.scopes, self.coordination = scopes, coordination

    async def admit(self, tool, args, binding, *, after=False):
        args, binding = await self.coordination.admit(tool, args, binding, after=after)
        if (
            self.scopes is None
            or tool.name != "file_read"
            or binding.get("role") != "main"
            or binding.get("taskId")
            or binding.get("executionRunId")
            or not binding.get("owner")
            or not binding.get("conversation")
        ):
            return args, binding
        previous = binding.get("scopeFileRead")
        if binding.get("workspace") and previous is None:
            return args, binding
        scope = await self.scopes.bound_scope(binding)
        if scope is None:
            if previous is not None:
                raise DomainError("PROJECT_FILE_SCOPE_CHANGED", 409)
            return args, binding
        workspace = await self.scopes.workspace(scope)
        if await self.scopes.bound_scope(binding) != scope:
            raise DomainError("PROJECT_FILE_SCOPE_CHANGED", 409)
        # The second admission and post-read check must retain the original scope.
        if previous is not None and (
            previous != workspace or binding.get("workspace") != workspace
        ):
            raise DomainError("PROJECT_FILE_SCOPE_CHANGED", 409)
        return args, {**binding, "workspace": workspace, "scopeFileRead": workspace}
