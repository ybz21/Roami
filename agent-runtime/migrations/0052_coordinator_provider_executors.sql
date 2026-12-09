CREATE TABLE coordinator_providers_v52(
 owner_id TEXT NOT NULL,
 conversation_id TEXT NOT NULL,
 generation INTEGER NOT NULL CHECK(generation>=1),
 executor TEXT NOT NULL CHECK(length(executor) BETWEEN 1 AND 64 AND executor NOT IN ('auto','unknown','none','shell','terminal','roami','native')),
 model TEXT NOT NULL,
 launch_key TEXT NOT NULL UNIQUE,
 session_id TEXT NOT NULL UNIQUE,
 provider_id TEXT NOT NULL,
 binding_json TEXT NOT NULL,
 created_ms INTEGER NOT NULL,
 PRIMARY KEY(conversation_id,generation),
 FOREIGN KEY(conversation_id) REFERENCES conversations(id)
);
INSERT INTO coordinator_providers_v52
 SELECT owner_id,conversation_id,generation,executor,model,launch_key,session_id,provider_id,binding_json,created_ms
 FROM coordinator_providers;
DROP TABLE coordinator_providers;
ALTER TABLE coordinator_providers_v52 RENAME TO coordinator_providers;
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
