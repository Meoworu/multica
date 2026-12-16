DROP TRIGGER IF EXISTS resource_member_edit ON squad_member;
DROP TRIGGER IF EXISTS resource_squad_edit ON squad;
DROP TRIGGER IF EXISTS resource_link_edit ON agent_skill;
DROP TRIGGER IF EXISTS resource_agent_edit ON agent;
DROP TRIGGER IF EXISTS resource_file_edit ON skill_file;
DROP TRIGGER IF EXISTS resource_skill_edit ON skill;
DROP FUNCTION IF EXISTS invalidate_resource_edit();
