CREATE TRIGGER coordinator_mcode_provider_id_insert
BEFORE INSERT ON coordinator_providers
WHEN NEW.executor='mcode' AND (
 length(NEW.provider_id) != 36 OR length(CAST(NEW.provider_id AS BLOB)) != 36
 OR substr(NEW.provider_id,1,4) != 'mvs_'
 OR substr(NEW.provider_id,5) GLOB '*[^0-9a-f]*'
)
BEGIN
 SELECT RAISE(ABORT,'INVALID_MCODE_CONVERSATION_ID');
END;

CREATE TRIGGER coordinator_mcode_provider_id_update
BEFORE UPDATE OF executor,provider_id ON coordinator_providers
WHEN NEW.executor='mcode' AND (
 length(NEW.provider_id) != 36 OR length(CAST(NEW.provider_id AS BLOB)) != 36
 OR substr(NEW.provider_id,1,4) != 'mvs_'
 OR substr(NEW.provider_id,5) GLOB '*[^0-9a-f]*'
)
BEGIN
 SELECT RAISE(ABORT,'INVALID_MCODE_CONVERSATION_ID');
END;
