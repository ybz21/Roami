CREATE INDEX events_task ON events(task_id);
CREATE INDEX events_turn ON events(turn_id);
CREATE INDEX events_kind ON events(kind);
CREATE INDEX jobs_kind_aggregate ON jobs(kind, aggregate_id);
CREATE INDEX turns_conversation ON turns(conversation_id);
CREATE INDEX tasks_state ON tasks(state);
CREATE INDEX tasks_parent ON tasks(parent_task_id);
CREATE INDEX tool_calls_turn ON tool_calls(turn_id);
CREATE INDEX swarm_coordination_batches_delegation ON swarm_coordination_batches(delegation_id);

CREATE TABLE runtime_history (
  source TEXT NOT NULL CHECK(source IN ('events','jobs','swarm_posts')),
  source_id TEXT NOT NULL,
  archived_ms INTEGER NOT NULL,
  record_json TEXT NOT NULL CHECK(json_valid(record_json)),
  PRIMARY KEY(source, source_id)
) WITHOUT ROWID;
CREATE INDEX swarm_posts_retention ON swarm_posts(created_ms);
CREATE INDEX swarm_post_routes_reply ON swarm_post_routes(reply_to_post_id) WHERE reply_to_post_id IS NOT NULL;
CREATE INDEX swarm_inbox_handled ON swarm_inbox(handled_post_id) WHERE handled_post_id IS NOT NULL;
CREATE INDEX swarm_command_post_receipt ON swarm_commands(json_extract(CASE WHEN json_valid(receipt_json) THEN receipt_json ELSE '{}' END,'$.id'));
CREATE INDEX jobs_retention ON jobs(kind,available_ms) WHERE state='done' AND lease_owner IS NULL AND lease_until_ms IS NULL;
CREATE INDEX deliveries_event ON deliveries(event_id);
CREATE INDEX memory_sources_event ON memory_sources(event_id) WHERE event_id IS NOT NULL;
CREATE INDEX reminder_firings_event ON reminder_firings(event_id);
CREATE INDEX notification_send_windows_event ON notification_send_windows(event_id);
CREATE INDEX swarm_coordination_results_receipt ON swarm_coordination_results(receipt_id);
CREATE INDEX swarm_result_observations_receipt ON swarm_result_observations(receipt_id);
