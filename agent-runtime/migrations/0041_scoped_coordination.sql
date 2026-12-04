CREATE TABLE swarm_groups_scoped(
 id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, name TEXT NOT NULL,
 conversation_id TEXT NOT NULL REFERENCES conversations(id), goal TEXT NOT NULL,
 target_json TEXT NOT NULL, revision INTEGER NOT NULL DEFAULT 1,
 paused INTEGER NOT NULL DEFAULT 0, archived INTEGER NOT NULL DEFAULT 0,
 created_ms INTEGER NOT NULL, updated_ms INTEGER NOT NULL,
 origin_message_id TEXT REFERENCES messages(id), member_protocol INTEGER NOT NULL DEFAULT 0,
 logo TEXT NOT NULL DEFAULT 'initial'
    CHECK (logo IN ('initial', 'swarm', 'broadcast', 'target')),
 scope_kind TEXT, scope_id TEXT,
 CHECK((scope_kind IS NULL AND scope_id IS NULL) OR
       (scope_kind IS NOT NULL AND length(scope_kind)>0 AND scope_id IS NOT NULL AND length(scope_id)>0))
);
INSERT INTO swarm_groups_scoped
 SELECT id,owner_id,name,conversation_id,goal,target_json,revision,paused,archived,
 created_ms,updated_ms,origin_message_id,member_protocol,logo,
 CASE WHEN scope_project_id IS NOT NULL THEN 'project' END,scope_project_id
 FROM swarm_groups;
DROP TABLE swarm_groups;
ALTER TABLE swarm_groups_scoped RENAME TO swarm_groups;
CREATE UNIQUE INDEX swarm_groups_scope_name
 ON swarm_groups(owner_id,COALESCE(scope_kind,''),COALESCE(scope_id,''),name);
CREATE TRIGGER swarm_scope_immutable
BEFORE UPDATE OF scope_kind,scope_id,owner_id,conversation_id,target_json ON swarm_groups
WHEN NEW.owner_id!=OLD.owner_id OR NEW.conversation_id!=OLD.conversation_id
 OR (OLD.scope_kind IS NOT NULL AND (NEW.scope_kind IS NOT OLD.scope_kind OR NEW.scope_id IS NOT OLD.scope_id OR json_remove(NEW.target_json,'$.directory') IS NOT json_remove(OLD.target_json,'$.directory')))
BEGIN
 SELECT RAISE(ABORT,'SWARM_SCOPE_CONFLICT');
END;

CREATE TABLE swarm_commands_scoped(
 owner_id TEXT NOT NULL, command_key TEXT NOT NULL, digest TEXT NOT NULL,
 receipt_json TEXT NOT NULL, scope_kind TEXT NOT NULL DEFAULT '', scope_id TEXT NOT NULL DEFAULT '',
 CHECK((scope_kind='')=(scope_id='')),
 PRIMARY KEY(owner_id,scope_kind,scope_id,command_key)
);
INSERT INTO swarm_commands_scoped
 SELECT owner_id,command_key,digest,receipt_json,
 CASE WHEN scope_project_id!='' THEN 'project' ELSE '' END,scope_project_id
 FROM swarm_commands;
DROP TABLE swarm_commands;
ALTER TABLE swarm_commands_scoped RENAME TO swarm_commands;

CREATE TRIGGER swarm_goal_delegation_source BEFORE INSERT ON swarm_goal_delegations BEGIN
 SELECT CASE WHEN NOT EXISTS(
  SELECT 1 FROM messages m JOIN turns t ON t.id=m.turn_id
  JOIN swarm_groups g ON g.id=NEW.swarm_id JOIN conversations c ON c.id=g.conversation_id
  WHERE m.id=NEW.source_message_id AND m.conversation_id=g.conversation_id
  AND t.conversation_id=m.conversation_id AND t.trigger_kind='user' AND m.role='user'
  AND c.owner_id=g.owner_id
  AND m.deleted_ms IS NULL AND m.status!='deleted' AND c.deleted_ms IS NULL
  AND json_type(native_content(m.content_json),'$.scheduled') IS NULL
 ) THEN RAISE(ABORT,'SWARM_DELEGATION_SOURCE_REQUIRED') END;
END;

CREATE TRIGGER swarm_provider_scope BEFORE INSERT ON swarm_member_provider_generations BEGIN
 SELECT CASE WHEN NOT EXISTS(
  SELECT 1 FROM swarm_members m JOIN swarm_groups g ON g.id=m.swarm_id
  WHERE m.id=NEW.member_id AND m.swarm_id=NEW.swarm_id AND g.owner_id=NEW.owner_id
  AND m.executor=NEW.executor AND m.model=NEW.model
  AND m.execution_generation=NEW.generation
 ) OR EXISTS(
  SELECT 1 FROM swarm_member_provider_generations p WHERE p.provider_id=NEW.provider_id AND p.member_id!=NEW.member_id
 ) THEN RAISE(ABORT,'SWARM_PROVIDER_BINDING_CONFLICT') END;
END;

CREATE TABLE action_intents(
 id TEXT PRIMARY KEY,
 owner_id TEXT NOT NULL,
 scope_kind TEXT NOT NULL,
 scope_id TEXT NOT NULL,
 swarm_id TEXT NOT NULL REFERENCES swarm_groups(id) ON DELETE CASCADE,
 delegation_id TEXT NOT NULL REFERENCES swarm_goal_delegations(id) ON DELETE CASCADE,
 member_id TEXT NOT NULL REFERENCES swarm_members(id),
 business_key TEXT NOT NULL CHECK(length(business_key) BETWEEN 1 AND 100),
 action_kind TEXT NOT NULL CHECK(length(action_kind)>0),
 created_turn_id TEXT NOT NULL REFERENCES turns(id),
 created_ms INTEGER NOT NULL,
 CHECK((scope_kind='')=(scope_id=''))
);
CREATE TABLE action_versions(
 id TEXT PRIMARY KEY,
 item_id TEXT NOT NULL REFERENCES action_intents(id) ON DELETE CASCADE,
 sequence INTEGER NOT NULL CHECK(sequence>0),
 author_task_id TEXT NOT NULL REFERENCES tasks(id),
 author_revision INTEGER NOT NULL CHECK(author_revision>0),
 author_run_id TEXT NOT NULL REFERENCES task_attempts(id),
 account_identity TEXT,
 manifest_json TEXT NOT NULL CHECK(json_valid(manifest_json) AND json_type(manifest_json)='object'),
 manifest_sha256 TEXT NOT NULL CHECK(length(manifest_sha256)=64),
 content_sha256 TEXT NOT NULL CHECK(length(content_sha256)=64),
 created_turn_id TEXT NOT NULL REFERENCES turns(id),
 created_ms INTEGER NOT NULL,
 UNIQUE(item_id,sequence),
 UNIQUE(item_id,manifest_sha256)
);
CREATE TABLE action_reviews(
 id TEXT PRIMARY KEY,
 version_id TEXT NOT NULL REFERENCES action_versions(id) ON DELETE CASCADE,
 turn_id TEXT NOT NULL REFERENCES turns(id),
 assistant_message_id TEXT NOT NULL REFERENCES messages(id),
 lease_epoch INTEGER NOT NULL CHECK(lease_epoch>0),
 decision TEXT NOT NULL CHECK(decision IN ('approved','rejected')),
 proof_json TEXT NOT NULL CHECK(json_valid(proof_json) AND json_type(proof_json)='object'),
 feedback TEXT NOT NULL,
 created_ms INTEGER NOT NULL,
 UNIQUE(version_id,turn_id)
);
CREATE TABLE artifact_source_files(
 artifact_id TEXT PRIMARY KEY REFERENCES artifacts(id) ON DELETE CASCADE,
 manifest_artifact_id TEXT NOT NULL REFERENCES artifacts(id),
 manifest_sha256 TEXT NOT NULL CHECK(length(manifest_sha256)=64),
 relative_path TEXT NOT NULL,
 source_sha256 TEXT NOT NULL CHECK(length(source_sha256)=64),
 source_size INTEGER NOT NULL CHECK(source_size>0),
 UNIQUE(manifest_artifact_id,relative_path)
);
INSERT INTO action_intents
 SELECT id,owner_id,'project',project_id,swarm_id,delegation_id,member_id,business_key,channel,created_turn_id,created_ms
 FROM swarm_publication_items;
INSERT INTO action_versions SELECT * FROM swarm_publication_versions;
INSERT INTO action_reviews SELECT * FROM swarm_publication_reviews;
INSERT INTO artifact_source_files SELECT * FROM swarm_publication_source_files;
DROP TABLE swarm_publication_reviews;
DROP TABLE swarm_publication_versions;
DROP TABLE swarm_publication_items;
DROP TABLE swarm_publication_source_files;
CREATE INDEX action_scope ON action_intents(owner_id,scope_kind,scope_id,created_ms);
CREATE UNIQUE INDEX action_named_scope_key ON action_intents(owner_id,scope_kind,scope_id,action_kind,business_key)
 WHERE scope_kind!='';
CREATE UNIQUE INDEX action_team_key ON action_intents(owner_id,swarm_id,action_kind,business_key)
 WHERE scope_kind='';
CREATE TRIGGER action_item_scope BEFORE INSERT ON action_intents BEGIN
 SELECT CASE WHEN NOT EXISTS(
  SELECT 1 FROM swarm_groups g JOIN swarm_goal_delegations d ON d.swarm_id=g.id
  JOIN swarm_members m ON m.swarm_id=g.id JOIN turns t ON t.conversation_id=g.conversation_id
  JOIN conversations c ON c.id=t.conversation_id
  WHERE g.id=NEW.swarm_id AND g.owner_id=NEW.owner_id AND COALESCE(g.scope_kind,'')=NEW.scope_kind
  AND COALESCE(g.scope_id,'')=NEW.scope_id
  AND c.owner_id=g.owner_id AND g.archived=0 AND g.paused=0 AND d.id=NEW.delegation_id
  AND d.revoked_ms IS NULL AND m.id=NEW.member_id AND EXISTS(
   SELECT 1 FROM json_each(d.member_ids_json) WHERE value=m.id
  ) AND t.id=NEW.created_turn_id AND t.state='running' AND t.branch_id=c.active_branch_id
  AND c.deleted_ms IS NULL
 ) THEN RAISE(ABORT,'ACTION_SCOPE_CONFLICT') END;
END;
CREATE TRIGGER action_item_immutable BEFORE UPDATE ON action_intents BEGIN
 SELECT RAISE(ABORT,'ACTION_INTENT_IMMUTABLE');
END;


CREATE INDEX action_content ON action_versions(content_sha256);
CREATE TRIGGER action_version_author BEFORE INSERT ON action_versions BEGIN
 SELECT CASE WHEN NOT EXISTS(
  SELECT 1 FROM action_intents p JOIN swarm_members m ON m.id=p.member_id
  JOIN swarm_member_work b ON b.member_id=m.id AND b.work_id=m.current_work_id
  JOIN swarm_work_items w ON w.id=b.work_id AND w.swarm_id=p.swarm_id
  JOIN tasks t ON t.id=w.task_id JOIN task_attempts a ON a.task_id=t.id AND a.task_revision=t.revision
  JOIN swarm_groups g ON g.id=p.swarm_id JOIN turns r ON r.conversation_id=g.conversation_id
  JOIN conversations c ON c.id=r.conversation_id
  WHERE p.id=NEW.item_id AND t.id=NEW.author_task_id AND t.revision=NEW.author_revision
  AND a.id=NEW.author_run_id AND t.owner_id=p.owner_id AND t.origin_conversation_id=g.conversation_id
  AND t.state='succeeded' AND a.state='succeeded' AND r.id=NEW.created_turn_id
  AND r.state='running' AND r.branch_id=c.active_branch_id AND c.deleted_ms IS NULL
 ) THEN RAISE(ABORT,'ACTION_AUTHOR_NOT_CURRENT') END;
END;
CREATE TRIGGER action_version_immutable BEFORE UPDATE ON action_versions BEGIN
 SELECT RAISE(ABORT,'ACTION_VERSION_IMMUTABLE');
END;


CREATE TRIGGER action_review_scope BEFORE INSERT ON action_reviews BEGIN
 SELECT CASE WHEN NOT EXISTS(
  SELECT 1 FROM action_versions v JOIN action_intents p ON p.id=v.item_id
  JOIN swarm_groups g ON g.id=p.swarm_id JOIN turns t ON t.conversation_id=g.conversation_id
  JOIN conversations c ON c.id=t.conversation_id
  JOIN messages a ON a.turn_id=t.id AND a.conversation_id=c.id AND a.branch_id=t.branch_id
  WHERE v.id=NEW.version_id AND t.id=NEW.turn_id AND t.state='running'
  AND t.lease_epoch=NEW.lease_epoch AND t.branch_id=c.active_branch_id AND c.owner_id=p.owner_id
  AND c.deleted_ms IS NULL AND a.id=NEW.assistant_message_id AND a.role='assistant'
  AND a.deleted_ms IS NULL AND a.status!='deleted'
 ) THEN RAISE(ABORT,'ACTION_MAIN_REQUIRED') END;
END;
CREATE TRIGGER action_review_immutable BEFORE UPDATE ON action_reviews BEGIN
 SELECT RAISE(ABORT,'ACTION_REVIEW_IMMUTABLE');
END;


CREATE TRIGGER action_source_immutable BEFORE UPDATE ON artifact_source_files BEGIN
 SELECT RAISE(ABORT,'ARTIFACT_SOURCE_IMMUTABLE');
END;

CREATE TABLE coordinator_providers(
 owner_id TEXT NOT NULL,
 conversation_id TEXT NOT NULL,
 generation INTEGER NOT NULL CHECK(generation>=1),
 executor TEXT NOT NULL CHECK(executor IN ('claude','codex')),
 model TEXT NOT NULL,
 launch_key TEXT NOT NULL UNIQUE,
 session_id TEXT NOT NULL UNIQUE,
 provider_id TEXT NOT NULL,
 binding_json TEXT NOT NULL,
 created_ms INTEGER NOT NULL,
 PRIMARY KEY(conversation_id,generation),
 FOREIGN KEY(conversation_id) REFERENCES conversations(id)
);
CREATE TABLE coordinator_review_models(
 owner_id TEXT NOT NULL,
 conversation_id TEXT NOT NULL PRIMARY KEY,
 model TEXT,
 free_only INTEGER NOT NULL CHECK(free_only IN (0,1)),
 revision INTEGER NOT NULL CHECK(revision>=1),
 FOREIGN KEY(conversation_id) REFERENCES conversations(id) ON DELETE CASCADE
);

INSERT INTO coordinator_providers
 SELECT owner_id,conversation_id,generation,executor,model,launch_key,session_id,provider_id,binding_json,created_ms
 FROM project_main_providers;
INSERT INTO coordinator_review_models
 SELECT owner_id,conversation_id,model,free_only,revision FROM project_main_review_models;
DROP TABLE project_main_providers;
DROP TABLE project_main_review_models;
CREATE INDEX coordinator_provider_owner ON coordinator_providers(provider_id,owner_id,conversation_id);
CREATE TRIGGER coordinator_provider_owner_insert BEFORE INSERT ON coordinator_providers
WHEN NOT EXISTS(SELECT 1 FROM conversations c WHERE c.id=NEW.conversation_id AND c.owner_id=NEW.owner_id)
 OR EXISTS(SELECT 1 FROM coordinator_providers p WHERE p.provider_id=NEW.provider_id
           AND (p.owner_id!=NEW.owner_id OR p.conversation_id!=NEW.conversation_id))
BEGIN
 SELECT RAISE(ABORT,'PROJECT_MAIN_PROVIDER_OWNERSHIP_CONFLICT');
END;
CREATE TRIGGER coordinator_provider_owner_update
BEFORE UPDATE OF provider_id,owner_id,conversation_id ON coordinator_providers
WHEN NEW.provider_id!=OLD.provider_id OR NEW.owner_id!=OLD.owner_id OR NEW.conversation_id!=OLD.conversation_id
BEGIN
 SELECT RAISE(ABORT,'PROJECT_MAIN_PROVIDER_OWNERSHIP_CONFLICT');
END;
CREATE TRIGGER coordinator_review_owner_insert BEFORE INSERT ON coordinator_review_models
WHEN NOT EXISTS(SELECT 1 FROM conversations c WHERE c.id=NEW.conversation_id AND c.owner_id=NEW.owner_id)
BEGIN
 SELECT RAISE(ABORT,'PROJECT_MAIN_IDENTITY_MISMATCH');
END;

UPDATE jobs
 SET kind='swarm.goal.wake',
     dedupe_key=CASE WHEN dedupe_key LIKE 'swarm.goal.daily:%'
                     THEN 'swarm.goal.wake:' || substr(dedupe_key,length('swarm.goal.daily:')+1)
                     ELSE dedupe_key END
 WHERE kind='swarm.goal.daily';
UPDATE jobs
 SET payload_json=json_remove(json_set(payload_json,'$.scheduleTrigger',
                             json_extract(payload_json,'$.dailySlot')),'$.dailySlot')
 WHERE kind IN ('swarm.goal.wake','turn.run')
   AND json_type(payload_json,'$.dailySlot')='object';
UPDATE jobs
 SET payload_json=json_remove(json_set(payload_json,
                           '$.scopeKind',CASE WHEN json_extract(payload_json,'$.scopeProjectId')!=''
                                              THEN 'project' ELSE '' END,
                           '$.scopeId',json_extract(payload_json,'$.scopeProjectId')),'$.scopeProjectId')
 WHERE json_type(payload_json,'$.scopeProjectId')='text';

UPDATE artifacts SET metadata_json=json_set(metadata_json,'$.sourceEvidence',json_array(json_object(
 'id',json_extract(metadata_json,'$.mediaSource.artifactId'),
 'sha256',json_extract(metadata_json,'$.mediaSource.sha256'))))
 WHERE json_extract(metadata_json,'$.kind')='publication_media';
