-- Invalidate the effective revision even on restore, file edits and bulk edits.
-- The immutable snapshot is materialized from this revision under the same
-- subscription lock as the next pin. Existing pins never follow edits.
CREATE OR REPLACE FUNCTION invalidate_resource_edit() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    target uuid;
    owner_id uuid;
BEGIN
    IF current_setting('multica.resource_install', true) = 'on' THEN
        RETURN NULL;
    END IF;
    target := ((CASE WHEN TG_OP='DELETE' THEN to_jsonb(OLD) ELSE to_jsonb(NEW) END)->>TG_ARGV[1])::uuid;
    SELECT subscription_id INTO owner_id FROM resource_binding
    WHERE kind=TG_ARGV[0] AND object_id=target AND NOT withdrawn;
    IF FOUND THEN
        -- An installer may be holding the subscription and editing these rows.
        PERFORM 1 FROM resource_subscription WHERE id=owner_id FOR NO KEY UPDATE NOWAIT;
        UPDATE resource_subscription SET revision=revision+1 WHERE id=owner_id;
    END IF;
    RETURN NULL;
END $$;

CREATE OR REPLACE TRIGGER resource_skill_edit AFTER UPDATE OF name,description,content OR DELETE ON skill
FOR EACH ROW EXECUTE FUNCTION invalidate_resource_edit('skill','id');
CREATE OR REPLACE TRIGGER resource_file_edit AFTER INSERT OR UPDATE OR DELETE ON skill_file
FOR EACH ROW EXECUTE FUNCTION invalidate_resource_edit('skill','skill_id');
CREATE OR REPLACE TRIGGER resource_agent_edit AFTER UPDATE OF name,instructions,archived_at OR DELETE ON agent
FOR EACH ROW EXECUTE FUNCTION invalidate_resource_edit('agent','id');
CREATE OR REPLACE TRIGGER resource_link_edit AFTER INSERT OR UPDATE OR DELETE ON agent_skill
FOR EACH ROW EXECUTE FUNCTION invalidate_resource_edit('agent','agent_id');
CREATE OR REPLACE TRIGGER resource_squad_edit AFTER UPDATE OF name,description,instructions,leader_id,handoff_mode,archived_at OR DELETE ON squad
FOR EACH ROW EXECUTE FUNCTION invalidate_resource_edit('squad','id');
CREATE OR REPLACE TRIGGER resource_member_edit AFTER INSERT OR UPDATE OR DELETE ON squad_member
FOR EACH ROW EXECUTE FUNCTION invalidate_resource_edit('squad','squad_id');
