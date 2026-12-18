DROP TRIGGER IF EXISTS delete_manual_acceptance ON issue;
DROP FUNCTION IF EXISTS delete_manual_acceptance();
DROP TABLE IF EXISTS manual_acceptance_event, manual_acceptance_round;
