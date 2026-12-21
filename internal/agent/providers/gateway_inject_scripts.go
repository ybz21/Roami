package agentproviders

// DefaultGatewayInjectScript returns the built-in executable script that dynamically
// queries the Roami model gateway (/v1/models) and merges the gateway configuration
// into the agent's native config file(s) while preserving user settings.
func DefaultGatewayInjectScript(kind string) string {
	return nativeAgentSpecs[kind].defaultScript
}

const claudeDefaultInjectScript = `#!/usr/bin/env bash
set -euo pipefail

# Query live gateway /v1/models to verify availability and list published models.
MODELS_JSON="$(curl --noproxy '*' -fsS -H "Authorization: Bearer ${ROAMI_GATEWAY_API_KEY}" "${ROAMI_GATEWAY_MODELS_URL}")"

python3 - "$ROAMI_AGENT_CONFIG_PATH" "$MODELS_JSON" <<'PY'
import json, os, pathlib, sys

cfg_path = pathlib.Path(sys.argv[1])
models_payload = json.loads(sys.argv[2] or "{}")
model_ids = [m.get("id") for m in models_payload.get("data", []) if isinstance(m, dict) and m.get("id")]

data = {}
if cfg_path.exists():
    raw = cfg_path.read_text(encoding="utf-8").strip()
    if raw:
        data = json.loads(raw)
if not isinstance(data, dict):
    raise SystemExit("settings.json root must be a JSON object")

env = data.get("env")
if not isinstance(env, dict):
    env = {}
data["env"] = env

default_model = os.environ.get("ROAMI_GATEWAY_DEFAULT_MODEL") or "roami-default"
base_url = os.environ["ROAMI_GATEWAY_BASE_URL"]
api_key = os.environ["ROAMI_GATEWAY_API_KEY"]
auth_mode = os.environ.get("ROAMI_GATEWAY_AUTH_MODE") or "api-key"
sync_mode = os.environ.get("ROAMI_GATEWAY_SYNC_MODE") or "full"

# Claude Code supports dynamic gateway model discovery via prefix allowlist.
data["availableModels"] = ["roami"]
env["CLAUDE_CODE_ENABLE_GATEWAY_MODEL_DISCOVERY"] = "1"
if sync_mode != "models_only":
    if default_model == "roami-default":
        data.pop("model", None)
    else:
        data["model"] = default_model

    env.pop("ANTHROPIC_MODEL", None)
    env["ANTHROPIC_DEFAULT_MODEL"] = default_model
    for k in (
        "ANTHROPIC_DEFAULT_SONNET_MODEL",
        "ANTHROPIC_DEFAULT_OPUS_MODEL",
        "ANTHROPIC_DEFAULT_HAIKU_MODEL",
        "ANTHROPIC_DEFAULT_FABLE_MODEL",
    ):
        env.pop(k, None)

    data.pop("apiKeyHelper", None)
    data.pop("modelPicker", None)
    env["ROAMI_MODEL_MANAGED"] = "1"
    env["ANTHROPIC_BASE_URL"] = base_url
    if auth_mode == "bearer":
        env["ANTHROPIC_AUTH_TOKEN"] = api_key
        env.pop("ANTHROPIC_API_KEY", None)
    else:
        env["ANTHROPIC_API_KEY"] = api_key
        env.pop("ANTHROPIC_AUTH_TOKEN", None)

cfg_path.parent.mkdir(parents=True, exist_ok=True)
cfg_path.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
print(f"claude: synced gateway discovery ({len(model_ids)} models available, default={default_model})")
PY
`

const codexDefaultInjectScript = `#!/usr/bin/env bash
set -euo pipefail

# Query live gateway /v1/models to verify availability before updating config.toml.
MODELS_JSON="$(curl --noproxy '*' -fsS -H "Authorization: Bearer ${ROAMI_GATEWAY_API_KEY}" "${ROAMI_GATEWAY_MODELS_URL}")"

python3 - "$ROAMI_AGENT_CONFIG_PATH" "$MODELS_JSON" <<'PY'
import json, os, pathlib, re, sys, urllib.parse

cfg_path = pathlib.Path(sys.argv[1])
models_payload = json.loads(sys.argv[2] or "{}")
model_ids = [m.get("id") for m in models_payload.get("data", []) if isinstance(m, dict) and m.get("id")]

provider_id = os.environ["ROAMI_GATEWAY_PROVIDER_ID"]
origin = os.environ.get("ROAMI_GATEWAY_ORIGIN", "").rstrip("/")
base_url = os.environ["ROAMI_GATEWAY_BASE_URL"].rstrip("/")
models_url = os.environ["ROAMI_GATEWAY_MODELS_URL"]
api_key = os.environ["ROAMI_GATEWAY_API_KEY"]
default_model = os.environ.get("ROAMI_GATEWAY_DEFAULT_MODEL") or "roami-default"
effort = os.environ.get("ROAMI_GATEWAY_REASONING_EFFORT", "").strip()
sync_mode = os.environ.get("ROAMI_GATEWAY_SYNC_MODE") or "full"

def norm_endpoint(raw: str) -> str:
    s = str(raw or "").strip()
    if not s:
        return ""
    u = urllib.parse.urlsplit(s)
    if u.scheme not in ("http", "https") or not u.netloc:
        return ""
    host = u.netloc.split("@")[-1]
    return f"{u.scheme}://{host}{u.path}".rstrip("/")

gateway_endpoints = {ep for ep in (norm_endpoint(origin), norm_endpoint(origin + "/v1") if origin else "", norm_endpoint(base_url)) if ep}

raw = cfg_path.read_text(encoding="utf-8") if cfg_path.exists() else ""
lines = raw.splitlines()

def toml_str(val: str) -> str:
    return json.dumps(val, ensure_ascii=False)

def toml_key(key: str) -> str:
    if re.match(r"^[A-Za-z0-9_-]+$", key):
        return key
    return toml_str(key)

def parse_toml_header(header: str):
    inner = header.strip()
    if not (inner.startswith("[") and inner.endswith("]") and not inner.startswith("[[")):
        return None
    inner = inner[1:-1].strip()
    parts = []
    i, n = 0, len(inner)
    while i < n:
        while i < n and inner[i].isspace():
            i += 1
        if i >= n:
            break
        if inner[i] == '"':
            m = re.match(r'"(?:\\.|[^"\\])*"', inner[i:])
            if not m:
                return None
            try:
                parts.append(str(json.loads(m.group(0))))
            except Exception:
                parts.append(m.group(0)[1:-1])
            i += m.end()
        elif inner[i] == "'":
            m = re.match(r"'[^']*'", inner[i:])
            if not m:
                return None
            parts.append(m.group(0)[1:-1])
            i += m.end()
        else:
            m = re.match(r"[A-Za-z0-9_-]+", inner[i:])
            if not m:
                return None
            parts.append(m.group(0))
            i += m.end()
        while i < n and inner[i].isspace():
            i += 1
        if i < n:
            if inner[i] != ".":
                return None
            i += 1
    return parts or None

# Split into top-level lines and [table] sections while preserving comments and formatting.
top = []
sections = []
current_header = None
current_body = []
for line in lines:
    stripped = line.strip()
    if stripped.startswith("[") and stripped.endswith("]") and not stripped.startswith("[["):
        if current_header is None:
            top = current_body
        else:
            sections.append((current_header, current_body))
        current_header = stripped
        current_body = []
    else:
        current_body.append(line)
if current_header is None:
    top = current_body
else:
    sections.append((current_header, current_body))

def upsert_key(block, key, rendered):
    ek = re.escape(key)
    pat = re.compile(rf"""^\s*(?:{ek}|"{ek}"|'{ek}')\s*=""")
    out = []
    replaced = False
    for ln in block:
        if pat.match(ln):
            if not replaced and rendered is not None:
                out.append(f"{key} = {rendered}")
                replaced = True
        else:
            out.append(ln)
    if not replaced and rendered is not None:
        out.append(f"{key} = {rendered}")
    return out

def section_targets_gateway(body):
    pat = re.compile(r"""^\s*(?:base_url|"base_url"|'base_url')\s*=\s*(.+)$""")
    for ln in body:
        m = pat.match(ln)
        if m:
            raw_val = re.sub(r"\s+#.*$", "", m.group(1)).strip()
            if len(raw_val) >= 2 and raw_val[0] == raw_val[-1] and raw_val[0] in ('"', "'"):
                raw_val = raw_val[1:-1]
            if norm_endpoint(raw_val) in gateway_endpoints:
                return True
    return False

target_path = ["model_providers", provider_id]
section_header = f"[model_providers.{toml_key(provider_id)}]"
provider_body = [
    f'name = {toml_str("Roami Gateway")}',
    f"base_url = {toml_str(base_url)}",
    f'wire_api = {toml_str("responses")}',
    f"model_catalog_url = {toml_str(models_url)}",
    f"experimental_bearer_token = {toml_str(api_key)}",
]

if sync_mode == "models_only":
    updated_sections = []
    for hdr, body in sections:
        parsed_hdr = parse_toml_header(hdr)
        if parsed_hdr and len(parsed_hdr) == 2 and parsed_hdr[0] == "model_providers" and section_targets_gateway(body):
            updated_sections.append((hdr, upsert_key(body, "model_catalog_url", toml_str(models_url))))
        else:
            updated_sections.append((hdr, body))
else:
    top = upsert_key(top, "model_provider", toml_str(provider_id))
    top = upsert_key(top, "model", toml_str(default_model))
    top = upsert_key(top, "model_catalog_json", None)
    if effort:
        top = upsert_key(top, "model_reasoning_effort", toml_str(effort))

    updated_sections = []
    found = False
    for hdr, body in sections:
        parsed_hdr = parse_toml_header(hdr)
        if parsed_hdr == target_path:
            if not found:
                updated_sections.append((section_header, provider_body))
                found = True
        elif parsed_hdr and len(parsed_hdr) == 2 and parsed_hdr[0] == "model_providers" and section_targets_gateway(body):
            updated_sections.append((hdr, upsert_key(body, "model_catalog_url", toml_str(models_url))))
        else:
            updated_sections.append((hdr, body))
    if not found:
        updated_sections.append((section_header, provider_body))

out_lines = list(top)
while out_lines and out_lines[-1].strip() == "":
    out_lines.pop()
for hdr, body in updated_sections:
    if out_lines:
        out_lines.append("")
    out_lines.append(hdr)
    trimmed = list(body)
    while trimmed and trimmed[-1].strip() == "":
        trimmed.pop()
    out_lines.extend(trimmed)

cfg_path.parent.mkdir(parents=True, exist_ok=True)
cfg_path.write_text("\n".join(out_lines) + "\n", encoding="utf-8")
print(f"codex: synced gateway catalog_url ({len(model_ids)} models available, default={default_model})")
PY
`

const opencodeDefaultInjectScript = `#!/usr/bin/env bash
set -euo pipefail

# Dynamically fetch live models from Roami Gateway /v1/models.
MODELS_JSON="$(curl --noproxy '*' -fsS -H "Authorization: Bearer ${ROAMI_GATEWAY_API_KEY}" "${ROAMI_GATEWAY_MODELS_URL}")"

python3 - "$ROAMI_AGENT_CONFIG_PATH" "$MODELS_JSON" <<'PY'
import json, os, pathlib, re, sys, urllib.parse

cfg_path = pathlib.Path(sys.argv[1])
models_payload = json.loads(sys.argv[2] or "{}")
rows = [m for m in models_payload.get("data", []) if isinstance(m, dict) and m.get("id")]

def norm_endpoint(raw: str) -> str:
    s = str(raw or "").strip()
    if not s:
        return ""
    u = urllib.parse.urlsplit(s)
    if u.scheme not in ("http", "https") or not u.netloc:
        return ""
    host = u.netloc.split("@")[-1]
    return f"{u.scheme}://{host}{u.path}".rstrip("/")

def strip_jsonc(text: str) -> str:
    out, i, n = [], 0, len(text)
    in_str, esc = False, False
    while i < n:
        ch = text[i]
        if in_str:
            out.append(ch)
            if esc:
                esc = False
            elif ch == "\\":
                esc = True
            elif ch == '"':
                in_str = False
            i += 1
        elif ch == '"':
            in_str = True
            out.append(ch)
            i += 1
        elif ch == "/" and i + 1 < n and text[i + 1] == "/":
            i += 2
            while i < n and text[i] not in "\r\n":
                i += 1
        elif ch == "/" and i + 1 < n and text[i + 1] == "*":
            i += 2
            while i + 1 < n and not (text[i] == "*" and text[i + 1] == "/"):
                i += 1
            i += 2
        else:
            out.append(ch)
            i += 1
    return re.sub(r",(\s*[}\]])", r"\1", "".join(out))

data = {}
if cfg_path.exists():
    raw = cfg_path.read_text(encoding="utf-8").strip()
    if raw:
        data = json.loads(strip_jsonc(raw))
if not isinstance(data, dict):
    raise SystemExit("opencode config root must be a JSON object")

provider_id = os.environ["ROAMI_GATEWAY_PROVIDER_ID"]
origin = os.environ.get("ROAMI_GATEWAY_ORIGIN", "").rstrip("/")
base_url = os.environ["ROAMI_GATEWAY_BASE_URL"]
api_key = os.environ["ROAMI_GATEWAY_API_KEY"]
default_model = os.environ.get("ROAMI_GATEWAY_DEFAULT_MODEL") or "roami-default"
protocol = os.environ.get("ROAMI_GATEWAY_PROTOCOL") or "openai-completions"
major = int(os.environ.get("ROAMI_OPENCODE_MAJOR") or "2")
sync_mode = os.environ.get("ROAMI_GATEWAY_SYNC_MODE") or "full"
gateway_endpoints = {ep for ep in (norm_endpoint(origin), norm_endpoint(origin + "/v1") if origin else "", norm_endpoint(base_url)) if ep}

models = {}
for m in rows:
    mid = str(m["id"])
    models[mid] = {"name": str(m.get("name") or mid)}
if sync_mode != "models_only" and default_model not in models:
    models[default_model] = {"name": default_model}

should_write = True
if sync_mode == "models_only":
    should_write = False
    for key_name, opt_key in (("providers", "settings"), ("provider", "options")):
        providers = data.get(key_name)
        if not isinstance(providers, dict):
            continue
        for pid, pval in providers.items():
            if isinstance(pval, dict):
                opts = pval.get(opt_key)
                if isinstance(opts, dict) and norm_endpoint(opts.get("baseURL")) in gateway_endpoints:
                    if pval.get("models") != models:
                        pval["models"] = models
                        should_write = True
else:
    data["model"] = f"{provider_id}/{default_model}"
    if major == 1:
        pkg_map = {
            "openai-responses": "@ai-sdk/openai",
            "openai-completions": "@ai-sdk/openai-compatible",
            "anthropic-messages": "@ai-sdk/anthropic",
        }
        providers = data.get("provider")
        if not isinstance(providers, dict):
            providers = {}
            data["provider"] = providers
        providers[provider_id] = {
            "name": "Roami Gateway",
            "npm": pkg_map.get(protocol, "@ai-sdk/openai-compatible"),
            "options": {"baseURL": base_url, "apiKey": api_key},
            "models": models,
        }
        for pid, pval in providers.items():
            if pid != provider_id and isinstance(pval, dict):
                opts = pval.get("options")
                if isinstance(opts, dict) and norm_endpoint(opts.get("baseURL")) in gateway_endpoints:
                    pval["models"] = models
    else:
        pkg_map = {
            "openai-responses": "@opencode/ai/providers/openai-compatible/responses",
            "openai-completions": "@opencode/ai/providers/openai-compatible",
            "anthropic-messages": "@opencode/ai/providers/anthropic-compatible",
        }
        providers = data.get("providers")
        if not isinstance(providers, dict):
            providers = {}
            data["providers"] = providers
        providers[provider_id] = {
            "name": "Roami Gateway",
            "package": pkg_map.get(protocol, "@opencode/ai/providers/openai-compatible"),
            "settings": {"baseURL": base_url, "apiKey": api_key},
            "models": models,
        }
        for pid, pval in providers.items():
            if pid != provider_id and isinstance(pval, dict):
                opts = pval.get("settings")
                if isinstance(opts, dict) and norm_endpoint(opts.get("baseURL")) in gateway_endpoints:
                    pval["models"] = models

if should_write:
    cfg_path.parent.mkdir(parents=True, exist_ok=True)
    cfg_path.write_text(json.dumps(data, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
print(f"opencode: injected {len(models)} live models (default={default_model})")
PY
`

const piDefaultInjectScript = `#!/usr/bin/env bash
set -euo pipefail

# Dynamically fetch live models from Roami Gateway /v1/models.
MODELS_JSON="$(curl --noproxy '*' -fsS -H "Authorization: Bearer ${ROAMI_GATEWAY_API_KEY}" "${ROAMI_GATEWAY_MODELS_URL}")"

python3 - "$ROAMI_AGENT_CONFIG_PATH" "$ROAMI_AGENT_MODELS_PATH" "$MODELS_JSON" <<'PY'
import json, os, pathlib, sys, urllib.parse

settings_path = pathlib.Path(sys.argv[1])
models_path = pathlib.Path(sys.argv[2])
models_payload = json.loads(sys.argv[3] or "{}")
rows = [m for m in models_payload.get("data", []) if isinstance(m, dict) and m.get("id")]

def norm_endpoint(raw: str) -> str:
    s = str(raw or "").strip()
    if not s:
        return ""
    u = urllib.parse.urlsplit(s)
    if u.scheme not in ("http", "https") or not u.netloc:
        return ""
    host = u.netloc.split("@")[-1]
    return f"{u.scheme}://{host}{u.path}".rstrip("/")

provider_id = os.environ["ROAMI_GATEWAY_PROVIDER_ID"]
origin = os.environ.get("ROAMI_GATEWAY_ORIGIN", "").rstrip("/")
base_url = os.environ["ROAMI_GATEWAY_BASE_URL"]
api_key = os.environ["ROAMI_GATEWAY_API_KEY"]
default_model = os.environ.get("ROAMI_GATEWAY_DEFAULT_MODEL") or "roami-default"
protocol = os.environ.get("ROAMI_GATEWAY_PROTOCOL") or "openai-completions"
sync_mode = os.environ.get("ROAMI_GATEWAY_SYNC_MODE") or "full"
gateway_endpoints = {ep for ep in (norm_endpoint(origin), norm_endpoint(origin + "/v1") if origin else "", norm_endpoint(base_url)) if ep}

settings = {}
if settings_path.exists():
    raw = settings_path.read_text(encoding="utf-8").strip()
    if raw:
        settings = json.loads(raw)
if not isinstance(settings, dict):
    raise SystemExit("settings.json root must be a JSON object")

models_doc = {}
if models_path.exists():
    raw = models_path.read_text(encoding="utf-8").strip()
    if raw:
        models_doc = json.loads(raw)
if not isinstance(models_doc, dict):
    raise SystemExit("models.json root must be a JSON object")

providers = models_doc.get("providers")
if not isinstance(providers, dict):
    providers = {}
    models_doc["providers"] = providers

model_list = [{"id": str(m["id"]), "name": str(m.get("name") or m["id"])} for m in rows]
if sync_mode != "models_only" and not any(item["id"] == default_model for item in model_list):
    model_list.insert(0, {"id": default_model, "name": default_model})

if sync_mode == "models_only":
    for pid, pval in providers.items():
        if isinstance(pval, dict) and norm_endpoint(pval.get("baseUrl")) in gateway_endpoints:
            pval["models"] = model_list
else:
    settings["defaultProvider"] = provider_id
    settings["defaultModel"] = default_model
    providers[provider_id] = {
        "name": "Roami Gateway",
        "baseUrl": base_url,
        "apiKey": api_key,
        "api": protocol,
        "models": model_list,
    }
    for pid, pval in providers.items():
        if pid != provider_id and isinstance(pval, dict) and norm_endpoint(pval.get("baseUrl")) in gateway_endpoints:
            pval["models"] = model_list

if sync_mode != "models_only":
    settings_path.parent.mkdir(parents=True, exist_ok=True)
    settings_path.write_text(json.dumps(settings, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
models_path.parent.mkdir(parents=True, exist_ok=True)
models_path.write_text(json.dumps(models_doc, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
print(f"pi: injected {len(model_list)} live models (default={default_model})")
PY
`

const mcodeDefaultInjectScript = `#!/usr/bin/env bash
set -euo pipefail

# Dynamically fetch live models from Roami Gateway /v1/models and merge into ~/.minimax/config.yaml
# while preserving user settings (such as permissionMode, logLevel, memory, and provider.minimax).
MODELS_JSON="$(curl --noproxy '*' -fsS -H "Authorization: Bearer ${ROAMI_GATEWAY_API_KEY}" "${ROAMI_GATEWAY_MODELS_URL}")"

python3 - "$ROAMI_AGENT_CONFIG_PATH" "$MODELS_JSON" <<'PY'
import json, os, pathlib, re, sys, urllib.parse

cfg_path = pathlib.Path(sys.argv[1])
models_payload = json.loads(sys.argv[2] or "{}")
rows = [m for m in models_payload.get("data", []) if isinstance(m, dict) and m.get("id")]

def norm_endpoint(raw: str) -> str:
    s = str(raw or "").strip()
    if not s:
        return ""
    u = urllib.parse.urlsplit(s)
    if u.scheme not in ("http", "https") or not u.netloc:
        return ""
    host = u.netloc.split("@")[-1]
    return f"{u.scheme}://{host}{u.path}".rstrip("/")

provider_id = os.environ["ROAMI_GATEWAY_PROVIDER_ID"]
origin = os.environ.get("ROAMI_GATEWAY_ORIGIN", "").rstrip("/")
base_url = os.environ["ROAMI_GATEWAY_BASE_URL"]
api_key = os.environ["ROAMI_GATEWAY_API_KEY"]
default_model = os.environ.get("ROAMI_GATEWAY_DEFAULT_MODEL") or "roami-default"
protocol = os.environ.get("ROAMI_GATEWAY_PROTOCOL") or "openai-completions"
sync_mode = os.environ.get("ROAMI_GATEWAY_SYNC_MODE") or "full"
gateway_endpoints = {ep for ep in (norm_endpoint(origin), norm_endpoint(origin + "/v1") if origin else "", norm_endpoint(base_url)) if ep}

models = {}
for m in rows:
    mid = str(m["id"])
    models[mid] = {"name": str(m.get("name") or mid)}
if sync_mode != "models_only" and default_model not in models:
    models[default_model] = {"name": default_model}

provider_entry = {
    "name": "Roami Gateway",
    "api": protocol,
    "enabled": True,
    "options": {"baseURL": base_url, "apiKey": api_key},
    "models": models,
}

def yaml_scalar(val):
    if isinstance(val, bool):
        return "true" if val else "false"
    if isinstance(val, (int, float)):
        return str(val)
    s = str(val)
    if s == "" or any(c in s for c in ":#{}[]&*!|>'\"%@?\n\r\t" + chr(96)) or s[0] in "- " or s[-1] == " " or s.lower() in ("true", "false", "null", "yes", "no", "on", "off"):
        return json.dumps(s, ensure_ascii=False)
    return s

YAML_RESERVED = {"true", "false", "null", "~", "yes", "no", "on", "off", ".inf", "+.inf", "-.inf", ".nan"}

def yaml_key(k):
    s = str(k)
    if (
        s == ""
        or any(c in s for c in ":#{}[]&*!|>'\"%@?,\n\r\t " + chr(96))
        or s[0] in "-+."
        or s.lower() in YAML_RESERVED
        or re.match(r"^[+-]?(\d|\.\d)", s)
    ):
        return json.dumps(s, ensure_ascii=False)
    return s

def dump_yaml_map(obj, indent=0):
    pad = " " * indent
    out = []
    for k, v in obj.items():
        if isinstance(v, dict):
            out.append(f"{pad}{yaml_key(k)}:")
            out.extend(dump_yaml_map(v, indent + 2))
        elif isinstance(v, list):
            out.append(f"{pad}{yaml_key(k)}:")
            for item in v:
                out.append(f"{pad}  - {yaml_scalar(item)}")
        else:
            out.append(f"{pad}{yaml_key(k)}: {yaml_scalar(v)}")
    return out

def parse_yaml_map_key(line):
    if not line or line[0] == "\t":
        return None
    stripped = line.lstrip(" ")
    if not stripped or stripped.startswith("#") or stripped.startswith("- "):
        return None
    indent = len(line) - len(stripped)
    if stripped[0] == '"':
        m = re.match(r'^("(?:\\.|[^"\\])*")\s*:(?:\s+(.*)|$)', stripped)
        if not m:
            return None
        try:
            key = str(json.loads(m.group(1)))
        except Exception:
            key = m.group(1)[1:-1]
        return indent, key, (m.group(2) or "").strip()
    if stripped[0] == "'":
        m = re.match(r"^'((?:''|[^'])*)'\s*:(?:\s+(.*)|$)", stripped)
        if not m:
            return None
        return indent, m.group(1).replace("''", "'"), (m.group(2) or "").strip()
    m = re.match(r"^(.+?)\s*:(?:\s+(.*)|$)", stripped)
    if not m:
        return None
    return indent, m.group(1).strip(), (m.group(2) or "").strip()

def build_provider_block(indent, pid=None):
    pad = " " * indent
    return [f"{pad}{yaml_key(provider_id if pid is None else pid)}:"] + dump_yaml_map(provider_entry, indent + 2)

def block_targets_gateway(block_lines):
    for bln in block_lines:
        p = parse_yaml_map_key(bln)
        if p and p[1] == "baseURL":
            val = re.sub(r"\s+#.*$", "", p[2]).strip()
            if len(val) >= 2 and val[0] == val[-1] and val[0] in ('"', "'"):
                val = val[1:-1]
            if norm_endpoint(val) in gateway_endpoints:
                return True
    return False

def replace_models_in_block(header_line, body_lines, sub_indent):
    prop_indent = None
    for bln in body_lines:
        p = parse_yaml_map_key(bln)
        if p and p[0] > sub_indent:
            prop_indent = p[0]
            break
    if prop_indent is None:
        prop_indent = sub_indent + 2
    models_section = [f"{' ' * prop_indent}models:"] + dump_yaml_map(models, prop_indent + 2)
    res = [header_line]
    j = 0
    replaced = False
    while j < len(body_lines):
        bln = body_lines[j]
        p = parse_yaml_map_key(bln)
        if p and p[0] == prop_indent and p[1] == "models":
            if not replaced:
                res.extend(models_section)
                replaced = True
            j += 1
            while j < len(body_lines) and (body_lines[j].strip() == "" or (len(body_lines[j]) - len(body_lines[j].lstrip(" "))) > prop_indent):
                j += 1
            continue
        res.append(bln)
        j += 1
    if not replaced:
        res.extend(models_section)
    return res

raw = cfg_path.read_text(encoding="utf-8") if cfg_path.exists() else ""

# Update only defaultModel and custom_provider.<provider_id> in place so YAML 1.2 scalars
# like "permissionMode: off", user comments, and unrelated sections stay untouched.
lines = raw.splitlines()
drop_top = {"defaultModel", "defaultModelVariant", "defaultModelThinking", "defaultModelContextWindow"}
out = []
i = 0
in_cp = False
cp_found = False
cp_child_indent = None
provider_written = False

while i < len(lines):
    ln = lines[i]
    parsed = parse_yaml_map_key(ln)
    if parsed and parsed[0] == 0:
        _, key, rest = parsed
        if sync_mode != "models_only" and in_cp and not provider_written:
            out.extend(build_provider_block(cp_child_indent or 2))
            provider_written = True
        in_cp = (key == "custom_provider")
        if in_cp:
            cp_found = True
            cp_child_indent = None
            val = re.sub(r"\s+#.*$", "", rest).strip()
            out.append("custom_provider:" if (sync_mode != "models_only" and val in ("", "{}", "null", "~")) else ln)
            i += 1
            continue
        if sync_mode != "models_only" and key in drop_top:
            i += 1
            while i < len(lines) and (lines[i].startswith(" ") or lines[i].startswith("\t")):
                i += 1
            continue
        out.append(ln)
        i += 1
        continue
    if in_cp and parsed and parsed[0] > 0:
        sub_indent, sub_key, _ = parsed
        if cp_child_indent is None:
            cp_child_indent = sub_indent
        if sub_indent == cp_child_indent:
            end = i + 1
            while end < len(lines) and (lines[end].strip() == "" or (len(lines[end]) - len(lines[end].lstrip(" "))) > cp_child_indent):
                end += 1
            if sync_mode != "models_only" and sub_key == provider_id:
                if not provider_written:
                    out.extend(build_provider_block(cp_child_indent))
                    provider_written = True
                i = end
                continue
            if block_targets_gateway(lines[i + 1:end]):
                out.extend(replace_models_in_block(ln, lines[i + 1:end], cp_child_indent))
                i = end
                continue
    out.append(ln)
    i += 1

if sync_mode != "models_only":
    if in_cp and not provider_written:
        out.extend(build_provider_block(cp_child_indent or 2))
        provider_written = True
    if not cp_found:
        out.append("custom_provider:")
        out.extend(build_provider_block(2))
    out.insert(0, f"defaultModel: {yaml_scalar(f'custom_provider:{provider_id}/{default_model}')}")
rendered = "\n".join(out) + "\n"

cfg_path.parent.mkdir(parents=True, exist_ok=True)
cfg_path.write_text(rendered, encoding="utf-8")
print(f"mcode: injected {len(models)} live models (default={default_model})")
PY
`

const antigravityDefaultInjectScript = `#!/usr/bin/env bash
set -euo pipefail

# Antigravity CLI uses its own account settings (~/.gemini/antigravity-cli/settings.json).
# Customize this script if you want to sync gateway variables or defaults before launch.
echo "antigravity: no gateway fields injected by default (${ROAMI_AGENT_TARGET_PATH})"
`
