-- Preserve conversation IDs, command receipts, and all foreign key relationships.
ALTER TABLE project_okr_conversations RENAME TO project_conversations;
ALTER TABLE project_okr_mains RENAME TO project_mains;
ALTER TABLE project_okr_main_providers RENAME TO project_main_providers;
ALTER TABLE project_okr_main_review_models RENAME TO project_main_review_models;

DROP INDEX project_okr_main_provider_owner;
CREATE INDEX project_main_provider_owner
 ON project_main_providers(provider_id,owner_id,project_id,conversation_id);
DROP TRIGGER project_okr_main_provider_owner_insert;
CREATE TRIGGER project_main_provider_owner_insert
BEFORE INSERT ON project_main_providers
WHEN EXISTS(
 SELECT 1 FROM project_main_providers p WHERE p.provider_id=NEW.provider_id
 AND (p.owner_id!=NEW.owner_id OR p.project_id!=NEW.project_id OR p.conversation_id!=NEW.conversation_id)
)
BEGIN
 SELECT RAISE(ABORT, 'PROJECT_MAIN_PROVIDER_OWNERSHIP_CONFLICT');
END;
DROP TRIGGER project_okr_main_provider_owner_update;
CREATE TRIGGER project_main_provider_owner_update
BEFORE UPDATE OF provider_id,owner_id,project_id,conversation_id ON project_main_providers
WHEN NEW.provider_id!=OLD.provider_id OR NEW.owner_id!=OLD.owner_id
 OR NEW.project_id!=OLD.project_id OR NEW.conversation_id!=OLD.conversation_id
BEGIN
 SELECT RAISE(ABORT, 'PROJECT_MAIN_PROVIDER_OWNERSHIP_CONFLICT');
END;

CREATE UNIQUE INDEX project_main_identity ON project_mains(owner_id,project_id,conversation_id);
DROP INDEX project_okr_main_identity;
