"""Small model-facing tools over the existing CLI-backed application operations."""

import hashlib
import json
import re
import shlex
from copy import deepcopy
from dataclasses import replace
from pathlib import Path, PurePath

from roami_agent.protocol.errors import DomainError
from roami_agent.protocol.serialization import encoded
from roami_agent.protocol.skill_names import SKILL_ALIASES, skill_location
from roami_agent.protocol.tools import Tool, object_schema
from roami_agent.tools.command_families import (
    COMMANDS,
    INTERNAL,
    command_argv,
    operation_kind,
    option_name,
    public_operation,
)
from roami_agent.tools.process import execute

FOUNDATIONS = (
    "read",
    "bash",
    "edit",
    "write",
    "tool_list",
    "delegate",
    "ask_user",
    "conversation_history",
    "task_reply",
    "task_queue_reply",
    "reply",
)
WORKER_FOUNDATIONS = set(FOUNDATIONS) - {
    "ask_user",
    "delegate",
    "conversation_history",
    "task_reply",
    "task_queue_reply",
    "reply",
}
FILE_OPERATIONS = {"file_read", "file_write", "file_patch", "shell", "skill_read"}


def is_help_argv(argv, command_paths):
    return (
        len(argv) >= 2
        and argv[0] == "roami"
        and argv[-1] in {"help", "--help"}
        and (
            argv[1:-1] in ([], ["chrome"])
            or any(path[: len(argv) - 2] == argv[1:-1] for path in command_paths.values())
        )
    )


def command_strings(entry):
    entry = deepcopy(entry)
    if entry.get("argv"):
        entry["command"] = shlex.join(entry.pop("argv"))
    if "commands" in entry:
        entry["commands"] = [command_strings(item) for item in entry["commands"]]
    return entry


class ToolDirectory:
    def __init__(self, registry, settings, *, command_paths=COMMANDS, data_root=None):
        self.registry, self.settings = registry, settings
        self.command_paths = dict(command_paths)
        self.data_root = data_root
        self._plugin_cache = (None, [])

    def plugin_command_entries(self):
        if not self.data_root:
            return []
        snap_path = Path(self.data_root) / "plugins" / "agent-capabilities.json"
        try:
            st = snap_path.stat()
        except OSError:
            self._plugin_cache = (None, [])
            return []
        if self._plugin_cache[0] == st.st_mtime_ns:
            return deepcopy(self._plugin_cache[1])
        try:
            raw = json.loads(snap_path.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            return []
        entries = []
        for plugin in raw.get("plugins") or []:
            pid = str(plugin.get("pluginId") or "").strip()
            for cmd in plugin.get("commands") or []:
                name = str(cmd.get("name") or "").strip()
                cli = [
                    str(part) for part in (cmd.get("cli") or []) if isinstance(part, str) and part
                ]
                if not pid or not name or not cli:
                    continue
                schema = (
                    cmd.get("inputSchema")
                    if isinstance(cmd.get("inputSchema"), dict)
                    else {"type": "object", "properties": {}}
                )
                terms = [str(t) for t in (cmd.get("searchTerms") or []) if isinstance(t, str) and t]
                terms.extend([name, " ".join(cli), pid])
                entries.append(
                    {
                        "id": f"cli:plugin:{pid}:{name}",
                        "kind": "cli",
                        "name": name,
                        "description": str(cmd.get("description") or ""),
                        "source": f"plugin:{pid}",
                        "mutable": False,
                        "enabled": True,
                        "argv": cli,
                        "inputSchema": schema,
                        "effect": str(cmd.get("effect") or "write"),
                        "searchTerms": terms,
                    }
                )
        self._plugin_cache = (st.st_mtime_ns, entries)
        return deepcopy(entries)

    def operations(self, role, *, allowed=None):
        project = self.registry.scoped_operation if allowed is not None else None
        return [
            project(tool) if project is not None else tool
            for tool in self.registry.registry.values()
            if tool.name not in FOUNDATIONS
            and tool.name not in FILE_OPERATIONS
            and tool.name != "web_research"
            and (allowed is None or tool.name in allowed)
            and (role != "main" or tool.main or tool.name == "artifact_read")
        ]

    def skill_entries(self):
        if {"read", "skill_read"} & self.registry.disabled_tools:
            return []
        return [
            {
                "id": "skill:" + name,
                "kind": "skill",
                "name": name,
                "description": value["description"],
                "version": value["version"],
                "location": "skill://" + name,
            }
            for name, value in self.registry.skills.items()
            if name not in self.registry.disabled_skills
        ]

    def list(self, query="", kind="all", limit=10, role="main", offset=0, *, allowed=None):
        limit, offset = min(max(limit, 1), 20), max(offset, 0)
        entries = self.skill_entries()
        if "bash" not in self.registry.disabled_tools:
            entries.extend(self.command_entries(role, allowed=allowed))
            if allowed is None:
                entries.extend(self.plugin_command_entries())
            for tool in self.operations(role, allowed=allowed):
                if (
                    tool.name in self.registry.disabled_tools
                    or tool.source == "builtin"
                    and (
                        tool.name in self.command_paths
                        or tool.name in INTERNAL
                        or tool.name.startswith("browser_")
                    )
                ):
                    continue
                category = operation_kind(tool)
                entries.append(
                    {
                        "id": category + ":" + tool.name,
                        "kind": category,
                        "name": tool.name,
                        "description": tool.description,
                        "source": tool.source,
                        "mutable": tool.source == "external",
                        "enabled": True,
                        "argv": [
                            "roami",
                            "agent",
                            "capability",
                            "call",
                            tool.name,
                            "--input",
                            "JSON",
                        ],
                        "inputSchema": deepcopy(tool.model_schema or tool.schema),
                        "effect": tool.effect,
                    }
                )
        version = hashlib.sha256(encoded(entries).encode()).hexdigest()
        if query and "bash" not in self.registry.disabled_tools:
            commands = self.command_entries(role, query=query, allowed=allowed)
            if commands and commands[0]["name"] in self.command_paths:
                entries = [item for item in entries if item["id"] != "cli:roami"] + commands
        normalize = lambda value: re.sub(r"[-_\s]+", " ", value.casefold()).strip()
        words = normalize(query).split()
        if query in {**SKILL_ALIASES, "web_research": "browser_use"}:
            words = normalize({**SKILL_ALIASES, "web_research": "browser_use"}[query]).split()
        aliases = {
            "团队": "swarm",
            "群聊": "swarm post",
            "看板": "swarm status",
            "会话": "session target",
            "项目": "project workspace target",
            "派活": "session delegate",
            "消息": "send session",
            "浏览器": "browser web",
            "网页": "browser web",
            "截图": "chrome screenshot",
            "录屏": "chrome recording",
            "标签页": "chrome browser",
            "记忆": "memory",
            "提醒": "reminder",
            "任务": "task",
            "技能": "skill roami",
            "能力": "capability overview",
            "市场": "market capability search install",
            "安装": "market install",
            "联网": "web research browser",
            "天气": "web research weather forecast",
            "股价": "web research stock quote",
            "新闻": "web research news",
            "统计": "workspace overview",
            "总量": "workspace overview",
            "取消": "task cancel reminder",
        }
        search = [set(words)]
        for word, alternatives in aliases.items():
            if word in query:
                search.append(set(alternatives.split()))
        terms = set().union(*search)
        if allowed is not None and words and normalize(query) != "roami":
            entries = self.filter_scoped_command_group(entries, search, normalize)
        ranked = []
        for item in entries:
            name, description = (
                normalize(item["name"]),
                normalize(item["description"] + " " + " ".join(item.get("searchTerms", []))),
            )
            if allowed is not None and words and item["id"] == "cli:roami":
                description += " " + normalize(" ".join(c["description"] for c in item["commands"]))
            name_score = sum(
                term in (name + " " + normalize(" ".join(item.get("searchTerms", [])))).split()
                for term in terms
            )
            if item["name"] == "capability_overview" and query and not name_score:
                continue
            score = name_score * 20 + sum(term in description for term in terms)
            if normalize(query) == name:
                score += 1000
            if not query or score:
                ranked.append((score, name_score, item))
        ranked.sort(key=lambda entry: (-entry[0], entry[2]["id"]))
        selected = [entry for entry in ranked if kind == "all" or entry[2]["kind"] == kind]
        alternatives = [entry for entry in ranked if kind != "all" and entry[2]["kind"] != kind]
        if (
            alternatives
            and alternatives[0][1]
            and not any(entry[1] for entry in selected)
            and not any(
                normalize(query) in normalize(entry[2]["name"] + " " + entry[2]["description"])
                for entry in selected
            )
        ):
            selected = []
        result = {
            "scope": "current_coordination" if allowed is not None else "current_role",
            "hint": (
                "This project's current coordination operations and readable Skill instructions. "
                "Skill instructions do not grant permission to execute their workflows. "
                "Use the listed command or its registered name with the signed native capability call. "
                "Shell and unrelated operations are unavailable."
                if allowed is not None
                else "Local capabilities callable in this role only, not web search results. Zero matches "
                "do not prove a worker lacks integrations or external services are unavailable. "
                "For external facts, use the requested enabled MCP or an appropriate delegated browser lookup."
            ),
            "catalogVersion": version,
            "items": [item for _, _, item in selected[offset : offset + limit]],
            "total": len(selected),
            "offset": offset,
            "nextOffset": offset + limit if offset + limit < len(selected) else None,
            "totals": {
                category: sum(item["kind"] == category for item in entries)
                for category in ("mcp", "skill", "cli", "tool")
            },
            "truncated": offset + limit < len(selected),
        }
        if not selected and alternatives:
            result["suggestions"] = [item for _, _, item in alternatives[:3]]
            result["hint"] += (
                " "
                "No matching "
                + kind
                + " operation. Follow the suggested workflow or capability instead of repeating the same search."
            )
            if allowed is None and any(
                item["name"] == "browser_use" for item in result["suggestions"]
            ):
                result["hint"] += (
                    ' browser_use guides public research. Main can delegate with executor="native" '
                    "for bounded browser work or the configured default for complex investigations."
                )
        return result

    @staticmethod
    def filter_scoped_command_group(entries, search, normalize):
        filtered = []
        for item in entries:
            if item["id"] != "cli:roami":
                filtered.append(item)
                continue
            commands = []
            for command in item["commands"]:
                tokens = set(normalize(command["name"] + " " + command["description"]).split())
                if any(words <= tokens for words in search):
                    commands.append(command)
            if commands:
                filtered.append(
                    {**item, "commands": commands, "searchTerms": [cmd["name"] for cmd in commands]}
                )
        return filtered

    def command_entries(self, role, *, query="", allowed=None):
        available = {
            tool.name: tool
            for tool in self.operations(role, allowed=allowed)
            if tool.name not in self.registry.disabled_tools
        }
        normalized = re.sub(r"[-_\s]+", " ", query.casefold()).strip()
        named = [
            {
                "id": "cli:" + name,
                "kind": "cli",
                "name": name,
                "description": available[name].description,
                "argv": command_argv(path, available[name].model_schema or available[name].schema),
                "inputSchema": deepcopy(available[name].model_schema or available[name].schema),
                "options": {
                    option_name(field): deepcopy(spec)
                    for field, spec in (available[name].model_schema or available[name].schema)
                    .get("properties", {})
                    .items()
                },
                "effect": available[name].effect,
                "source": "builtin",
                "mutable": False,
                "enabled": True,
                "searchTerms": [name, " ".join(["roami", *path])],
            }
            for name, path in self.command_paths.items()
            if name in available
            and normalized in {name.replace("_", " "), " ".join(["roami", *path])}
        ]
        if named:
            return named
        entries = []
        commands = [
            {
                **(
                    {"name": name, "description": available[name].description}
                    if allowed is not None
                    else {}
                ),
                "argv": command_argv(path, available[name].model_schema or available[name].schema),
                "inputSchema": deepcopy(available[name].model_schema or available[name].schema),
                "options": {
                    option_name(field): deepcopy(spec)
                    for field, spec in (available[name].model_schema or available[name].schema)
                    .get("properties", {})
                    .items()
                },
                "effect": available[name].effect,
            }
            for name, path in self.command_paths.items()
            if name in available
        ]
        if commands:
            entries.append(
                {
                    "id": "cli:roami",
                    "kind": "cli",
                    "name": "roami",
                    "skill": "roami",
                    "description": (
                        "Registered operations for this project's current coordination batch. "
                        "Use the exact listed command and input schema."
                        if allowed is not None
                        else "Roami projects, sessions, tasks, executors, reminders, memory, local host process CPU/memory/load diagnostics and capability marketplace search/install. Use ordinary --kebab-case options for scalar arguments; --input JSON remains available for structured arguments. Omit options for parameterless commands."
                    ),
                    "argv": ["roami", "help"],
                    "commands": commands,
                    "searchTerms": list(self.command_paths)
                    if allowed is None
                    else [name for name in self.command_paths if name in available],
                    "effect": "mixed",
                    "source": "builtin",
                    "mutable": False,
                    "enabled": True,
                }
            )
        if "browser_open" in available:
            browser_commands = [
                ["new", "URL"],
                ["observe"],
                ["screenshot"],
                ["goto", "URL"],
            ]
            browser_commands.extend(
                [
                    ["observe", "--target", "TARGET_ID"],
                    ["click", "SELECTOR"],
                    ["fill", "SELECTOR", "TEXT"],
                    ["type", "SELECTOR", "TEXT"],
                    ["press", "KEY"],
                ]
            )
            entries.append(
                {
                    "id": "cli:roami chrome",
                    "kind": "cli",
                    "name": "roami chrome",
                    "skill": "browser_use",
                    "description": "Browser navigation, observation, web research, screenshots and page interactions through Roami Chrome.",
                    "argv": ["roami", "chrome", "help"],
                    "commands": [{"argv": ["roami", "chrome", *args]} for args in browser_commands],
                    "searchTerms": [
                        "browser_open",
                        "browser_observe",
                        "browser_act",
                        "chrome",
                        "recording",
                        "tabs",
                    ],
                    "effect": "mixed",
                    "source": "builtin",
                    "mutable": False,
                    "enabled": True,
                }
            )
        return entries

    def groups(self):
        entries = self.command_entries("worker")
        for item in entries:
            item["schema"] = {"commands": item["commands"]}
        for tool in self.operations("worker"):
            if tool.source == "external" and operation_kind(tool) == "cli":
                entries.append(
                    {
                        "name": tool.name,
                        "description": tool.description,
                        "source": tool.source,
                        "enabled": tool.name not in self.registry.disabled_tools,
                        "mutable": True,
                        "schema": deepcopy(tool.schema),
                        "effect": tool.effect,
                    }
                )
        return [{"name": "commands", "commands": entries}]

    def help_command(self, argv, role):
        family = "roami chrome" if argv[1:2] == ["chrome"] else "roami"
        entries = [entry for entry in self.command_entries(role) if entry["name"] == family]
        if not entries:
            raise DomainError("TOOL_UNAVAILABLE")

        entry = deepcopy(entries[0])
        prefix = argv[1:-1]
        if family == "roami" and prefix:
            entry["commands"] = [
                item for item in entry["commands"] if item["argv"][1 : len(prefix) + 1] == prefix
            ]
            if not entry["commands"]:
                raise DomainError("TOOL_UNAVAILABLE")
            entry["name"] = "roami " + " ".join(prefix)

        async def help_command(args, binding):
            allowed = await self.registry.binding_scope(binding)
            if allowed is None:
                return command_strings(entry)
            scoped = [
                item
                for group in self.command_entries(role, allowed=allowed)
                if group["name"] == family
                for item in group["commands"]
                if not prefix or item["argv"][1 : len(prefix) + 1] == prefix
            ]
            if not scoped:
                raise DomainError("TOOL_UNAVAILABLE")
            return command_strings(
                {
                    **entry,
                    "description": "Commands admitted for the current coordination batch.",
                    "commands": scoped,
                    "searchTerms": [],
                }
            )

        return replace(self.registry.registry["bash"], handler=help_command, effect="read"), {
            "argv": ["roami", *argv[1:]]
        }

    def argv(self, args):
        if "argv" in args:
            return args["argv"]
        try:
            lexer = shlex.shlex(args["command"], posix=True)
            lexer.whitespace_split = True
            lexer.commenters = ""
            first = next(lexer, None)
            if first is None:
                return []
            # Shell programs and heredoc bodies are not CLI argument lists.
            if first not in {"roami", self.settings.cli_bin}:
                return [first]
            return shlex.split(args["command"])
        except ValueError:
            raise DomainError("INVALID_TOOL_ARGUMENTS") from None

    def operation(self, argv):
        if (
            len(argv) >= 4
            and argv[0] in {"roami", self.settings.cli_bin}
            and argv[1:4] == ["agent", "capability", "call"]
        ):
            if len(argv) != 7 or argv[5] != "--input":
                raise DomainError("INVALID_CLI_ARGUMENTS")
            try:
                return argv[4], json.loads(argv[6])
            except ValueError:
                raise DomainError("INVALID_CLI_ARGUMENTS") from None
        if argv and argv[0] in {"roami", self.settings.cli_bin}:
            return public_operation(
                argv[1:],
                {
                    name: tool.model_schema or tool.schema
                    for name, tool in self.registry.registry.items()
                },
                self.command_paths,
            )
        return None

    def command_hint(self, args, role):
        wrapped = self.wrapped_command(args)
        if wrapped:
            args = {"argv": wrapped}
        try:
            argv = self.argv(args)
        except (DomainError, KeyError):
            return {}
        if not argv or argv[0] not in {"roami", self.settings.cli_bin}:
            return {}
        path = next(
            (path for path in self.command_paths.values() if argv[1 : len(path) + 1] == path), None
        )
        if path is None:
            return {}
        for entry in self.command_entries(role):
            for command in entry["commands"]:
                if command["argv"][1 : len(path) + 1] == path:
                    return {"expectedCommand": command_strings(command)}
        return {}

    def wrapped_command(self, args, depth=0):
        if "command" not in args or depth > 3:
            return None
        paths = [*self.command_paths.values(), ["agent", "capability", "call"]]
        try:
            if self.operation(self.argv(args)) is not None:
                return None
        except DomainError:
            pass
        try:
            lexer = shlex.shlex(args["command"], posix=False, punctuation_chars=";&|<>()\n")
            lexer.whitespace = " \t\r"
            tokens = []
            for token in lexer:
                # Stop before parsing heredoc data as shell words.
                if token.startswith("<<"):
                    return None
                tokens.append(token)
        except ValueError:
            try:
                words = shlex.split(args["command"])
            except ValueError:
                return None
            for offset, word in enumerate(words):
                if word in {"roami", self.settings.cli_bin} and any(
                    words[offset + 1 : offset + len(path) + 1] == path for path in paths
                ):
                    return words[offset:]
            return None
        boundaries = {";", "&&", "||", "|", "&", "\n", "("}
        for start in range(len(tokens)):
            if start and tokens[start - 1] not in boundaries:
                continue
            end = next(
                (
                    i
                    for i in range(start, len(tokens))
                    if tokens[i] in boundaries | {">", ">>", "<", ")"}
                ),
                len(tokens),
            )
            segment, opaque = [], False
            for token in tokens[start:end]:
                try:
                    if token.startswith(("'", '"')):
                        word = shlex.split(token)[0]
                    else:
                        word = token
                        opaque = opaque or any(char in token for char in "'\"\\")
                except ValueError:
                    word, opaque = token, True
                segment.append(word)
            if opaque:
                # Quoted shell data can span lexer tokens; ambiguous managed calls stay rejected.
                for offset, word in enumerate(segment):
                    if word in {"roami", self.settings.cli_bin} and any(
                        segment[offset + 1 : offset + len(path) + 1] == path for path in paths
                    ):
                        return segment[offset:]
            offset = 0
            while offset < len(segment) and (
                re.fullmatch(r"[A-Za-z_][A-Za-z_0-9]*=.*", segment[offset])
                or segment[offset] in {"env", "command", "exec"}
            ):
                offset += 1
            candidate = segment[offset:]
            if (
                len(candidate) >= 3
                and PurePath(candidate[0]).name in {"sh", "bash"}
                and candidate[1] in {"-c", "-lc"}
            ):
                nested = self.wrapped_command({"command": "env " + candidate[2]}, depth + 1)
                if nested:
                    return nested
            if not candidate or candidate[0] not in {"roami", self.settings.cli_bin}:
                continue
            if any(candidate[1 : len(path) + 1] == path for path in paths) and (
                start or offset or end != len(tokens)
            ):
                return candidate
        return None

    def resolve(self, tool, args, role):
        if tool.name == "read":
            path = args["path"]
            byte_read = args.get("paginationUnit") == "bytes"
            if byte_read and not path.startswith("artifact://"):
                raise DomainError("INVALID_TOOL_ARGUMENTS")
            if path.startswith("skill://"):
                skill, _separator, reference = path.removeprefix("skill://").partition("/")
                skill, reference = skill_location(skill, reference)
                name, args = "skill_read", {"name": skill}
                if reference:
                    args["reference"] = reference
            elif path.startswith("artifact://"):
                original = self.registry.registry["artifact_read"]
                args = {
                    "id": path.removeprefix("artifact://"),
                    **{
                        key: value
                        for key, value in args.items()
                        if key not in {"path", "paginationUnit"}
                    },
                }

                async def read_artifact(arguments, binding):
                    return await original.handler(
                        arguments, dict(binding, fileReadLines=not byte_read)
                    )

                return replace(original, main=True, handler=read_artifact), args
            else:
                original = self.registry.registry["file_read"]

                async def read_lines(arguments, binding):
                    image = PurePath(arguments["path"]).suffix.lower() in {
                        ".png",
                        ".jpg",
                        ".jpeg",
                        ".webp",
                        ".gif",
                    }
                    if image and arguments.get("offset") == 1:
                        arguments = {
                            key: value for key, value in arguments.items() if key != "offset"
                        }
                    return await original.handler(arguments, dict(binding, fileReadLines=not image))

                return replace(
                    original, main=True, model_schema=tool.model_schema, handler=read_lines
                ), args
        elif tool.name in {"edit", "write"}:
            name = "file_patch" if tool.name == "edit" else "file_write"
            return replace(
                self.registry.registry[name], main=True, model_schema=tool.model_schema
            ), args
        elif tool.name == "bash":
            if self.wrapped_command(args):
                raise DomainError("INVALID_CLI_ARGUMENTS")
            argv = self.argv(args)
            if (
                argv
                and argv[0] in {"roami", self.settings.cli_bin}
                and is_help_argv(["roami", *argv[1:]], self.command_paths)
            ):
                return self.help_command(argv, role)
            operation = self.operation(argv)
            if operation is not None:
                args = {key: value for key, value in args.items() if key not in {"scope", "cwd"}}
            if args.get("scope") == "host":
                if role in self.registry.shell_disabled_roles:
                    raise DomainError("TOOL_UNAVAILABLE")
                if role != "main":
                    raise DomainError("HOST_SCOPE_UNAVAILABLE")
                if "cwd" in args:
                    raise DomainError("HOST_SCOPE_CWD_NOT_ALLOWED")
                return tool, args
            if operation is None:
                if role in self.registry.shell_disabled_roles:
                    raise DomainError("TOOL_UNAVAILABLE")
                argv = self.argv(args)
                if (
                    argv
                    and argv[0] in {"roami", self.settings.cli_bin}
                    and tuple(argv[1:3])
                    in {
                        ("project", "ls"),
                        ("project", "show"),
                        ("project", "sessions"),
                        ("session", "ls"),
                        ("session", "resolve"),
                    }
                ):
                    return replace(tool, effect="read"), args
                return tool, args
            name, args = operation
            if name not in {item.name for item in self.operations(role)}:
                raise DomainError("TOOL_UNAVAILABLE")
        else:
            return tool, args
        original = self.registry.registry.get(name)
        if not original or name in self.registry.disabled_tools:
            raise DomainError("TOOL_DISABLED" if original else "TOOL_UNAVAILABLE")
        original.validate(args)
        return original, args


def register_foundations(registry, settings, *, command_paths=COMMANDS, data_root=None):
    directory = ToolDirectory(registry, settings, command_paths=command_paths, data_root=data_root)
    registry.directory = directory

    async def list_tools(args, binding):
        allowed = await registry.binding_scope(binding)
        result = directory.list(
            args.get("query", ""),
            args.get("kind", "all"),
            args.get("limit", settings.tool_directory_page_size),
            binding.get("role", "main"),
            args.get("offset", 0),
            allowed=allowed,
        )
        if allowed is None:
            result["availability"] = await registry.registry["capability_overview"].handler(
                {}, binding
            )
        for field in ("items", "suggestions"):
            if field in result:
                result[field] = [command_strings(item) for item in result[field]]
        return result

    async def bash(args, binding):
        argv = directory.argv(args)
        if not argv:
            raise DomainError("INVALID_TOOL_ARGUMENTS")
        if argv[0] in {"roami", settings.cli_bin}:
            allowed = {
                ("project", "ls"),
                ("project", "show"),
                ("project", "sessions"),
                ("session", "ls"),
                ("session", "resolve"),
            }
            help_only = argv[1:] in (["--help"], ["help"], ["agent", "capability", "--help"])
            if tuple(argv[1:3]) in allowed or help_only:
                return await execute(
                    [settings.cli_bin, *argv[1:]],
                    timeout=args.get("timeout") or None,
                    excluded_env=settings.provider_key_environments(),
                )
        if "shell" in registry.disabled_tools:
            raise DomainError("TOOL_DISABLED")
        shell_args = {key: value for key, value in args.items() if key != "command"}
        shell_args["argv"] = ["bash", "-c", args["command"]] if "command" in args else argv
        if (
            "scope" not in shell_args
            and "cwd" not in shell_args
            and binding.get("role") == "main"
            and not binding.get("workspace")
            and not binding.get("taskId")
        ):
            shell_args["scope"] = "host"
        return await registry.registry["shell"].handler(shell_args, binding)

    async def resolved_only(args, binding):
        raise DomainError("INVALID_TOOL_ARGUMENTS")

    # Built-in tools are supplied directly; tool_list discovers extra capabilities.
    registry.add(
        Tool(
            "tool_list",
            "Discover extra Skills, MCP and CLI capabilities; built-in tools are already supplied. "
            "Filter by name/intent/category and paginate. Returns skill:// paths or exact bash command strings and schemas. "
            "Known operations can run directly. This is a local capability directory, not web results or service pricing.",
            object_schema(
                {
                    "query": {"type": "string", "maxLength": 1000},
                    "kind": {"enum": ["all", "mcp", "skill", "cli", "tool"]},
                    "limit": {"type": "integer", "minimum": 1, "maximum": 20},
                    "offset": {"type": "integer", "minimum": 0},
                },
            ),
            list_tools,
            main=True,
        )
    )
    registry.add(
        Tool(
            "read",
            "Read files within bound/configured roots, skill://NAME[/references/FILE.md] or artifact://ID. Project Main reads known paths relative to its registered project root. Load relevant references only. Text pages return nextRead arguments; apply them to the same path until null. A truncated line restarts byte paging at offset 0; never treat its preview as complete. First-page local images reach Main or Worker when that role is configured for image input; other roles receive metadata.",
            {
                **registry.registry["file_read"].schema,
                "properties": {
                    **registry.registry["file_read"].schema["properties"],
                    "paginationUnit": {"type": "string", "enum": ["bytes"]},
                },
            },
            resolved_only,
            main=True,
        )
    )
    registry.add(
        Tool(
            "edit",
            "Apply one exact file replacement after checking expectedSha256. Use read first; ambiguous or changed files are rejected.",
            registry.registry["file_patch"].schema,
            resolved_only,
            main=True,
            effect="write",
        )
    )
    registry.add(
        Tool(
            "write",
            "Atomically write a workspace file. New file: prefer expectedSha256 as JSON null (unquoted). Existing file: use the exact sha256 returned by read. Never overwrite unrelated changes.",
            registry.registry["file_write"].schema,
            resolved_only,
            main=True,
            effect="write",
        )
    )
    argv_schema = {
        "type": "array",
        "items": {"type": "string"},
        "minItems": 1,
    }
    schema = object_schema(
        {
            "argv": argv_schema,
            "command": {"type": "string", "minLength": 1, "maxLength": 100000},
            "cwd": {"type": "string"},
            "scope": {
                "enum": ["workspace", "host"],
                "default": "workspace",
                "description": "Host scope is for user-authorized local machine operations in Main, without cwd or a task workspace. It is general execution, not a read-only sandbox. Workspace scope preserves configured roots and bound task directories.",
            },
            "timeout": {"type": "integer", "minimum": 0},
        }
    )
    schema["oneOf"] = [
        {"required": ["argv"], "not": {"required": ["command"]}},
        {"required": ["command"], "not": {"required": ["argv"]}},
    ]
    registry.add(
        Tool(
            "bash",
            "Execute Roami CLI or shell with write effects, cancellation and receipts. Workspace uses a bound directory or configured-root cwd. Main scope=host needs user-authorized machine work and no cwd; its temporary cwd is not a sandbox. Use registered commands for managed resources. Calls reap process groups: test temporary server/client in one call; clean up captured child PIDs, not command patterns.",
            schema,
            bash,
            main=True,
            effect="write",
            cancellation_stops_execution=True,
        )
    )

    from roami_agent.tools.model_inputs import register_model_inputs

    register_model_inputs(registry)
