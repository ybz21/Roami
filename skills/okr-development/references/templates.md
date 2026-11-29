# Copy the complete generic template first

Read [the file-by-file guide](authoring.md).
Copy `assets/.` to a new empty project draft. The assets directory itself is the
project root: AGENTS.md, README.md and .roami/okr/, including its own AGENTS.md. Combine only the
needed `parts/` next; business examples are optional overlays, not the entrypoint.

For each agreed team member, copy the role seed into its own draft directory and
fill the placeholders from the confirmed role and registration receipt:

```bash
mkdir -p "$okr_draft_dir/workspaces/$okr_member_key"
cp "$okr_skill_dir/parts/roles/workspace/AGENTS.md" "$okr_draft_dir/workspaces/$okr_member_key/"
# Only when the member uses Claude Code
cp "$okr_skill_dir/parts/roles/workspace/CLAUDE.md" "$okr_draft_dir/workspaces/$okr_member_key/"
```

Choose and keep a readable kebab-case member directory key. Prepare the role rules
with Main before dispatch, then record the actual, stable member ID after registration.
Review placeholders, shared handoff paths, and actual executor workspace binding
before applying the draft. See [Team](../assets/.roami/okr/manuals/team.md#成员工作目录).

`examples/<id>/config.json` is a current schema1 configuration seed;
`template.json` explains decisions still required. The seeds do not include
observations, Main/member/provider identities or a running schedule.

- content-growth: public repository metrics and a small content team.
- product-delivery: manually verified milestones and critical workflows.
- operations: observed business metrics and investigation duties.

These are starting points, not fixed KR/role counts. On an existing project keep
unrelated widgets, source identities and actual members. Resolve an intended
change against the latest revision rather than applying a whole template blindly.

Fill `{{startDate}}`, `{{endDate}}`, `{{githubRepo}}` and agreed numeric targets
before validation. Do not turn missing baseline/access into zero. Config seeds
use supported widgets and source protocols; Connector Skills require the host connectorSkillBatches capability for confirmed publication.
For HTML, check `projectFiles.htmlDashboardSupported` before selecting schema2.

Start by copying `assets/.` into an empty draft, preserving .roami.
Read [the file-by-file guide](authoring.md), then use the reusable dashboard/ files for custom HTML. Replace metric binding
parameters with agreed IDs. The host injects `okr.data`; these files do not fetch
server paths or credentials and show a waiting state if the SDK is unavailable.
Select the Python or MCP package seed under `parts/connectors/`, put it in
`.roami/okr/connectors/<name>/`, then record its actual account/source and metric
mapping. Copy neither fixture observations nor sample execution receipts.

Keep schedule proposals disabled until supported host registration returns the
real schedule/nextDue receipt and the user has chosen time/timezone. Existing
`autoCollect` is only the builtin GitHub compatibility path, not this general runner.

After supported save/sync, reread the workspace and actual files. A draft tree
must not include a forged state/current.json or immutable confirmed snapshot.

For custom HTML, copy the complete assets first, then copy
`parts/dashboard/html/dashboard.json` to the draft's `.roami/okr/dashboard.json`.
Replace `metric` in both the manifest and HTML with agreed metric IDs. Keep the
three dashboard assets from the complete template; add trend-card.html inside
the metrics grid when needed. The optional `echarts` library is host supplied;
remove it for number/table-only layouts. Fill dashboardWaiting/unknownValue and
visible labels in the user's language. Bind one card to each intended dataset.
Do not copy this overlay to a host without the HTML capability.

The complete template contains an unbound `connectors/source/` Skill proposal;
fill it and select Python/MCP parts before adding it to configuration.connectors.
The GitHub overlay includes its complete file/binding declaration and a preparation
script. The optional Bilibili part similarly includes a Python fetch/prepare CLI
for a confirmed public video's cumulative statistics; its Skill describes the
source identity, declared files and field mapping. The optional publication-workload
part turns the reviewed project publication registry into a daily Connector batch.
Copy parts into a draft first and preserve existing custom code through review.
See [Connector batches](connector-batches.md).
