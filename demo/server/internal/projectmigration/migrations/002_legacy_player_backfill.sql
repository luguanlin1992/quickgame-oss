-- Copy legacy role state and create-role idempotency records after the entity schema exists.
INSERT INTO game_players(realm_id, player_id, version)
SELECT 1, player_id::text, 0 FROM pj0_accounts
ON CONFLICT (realm_id, player_id) DO NOTHING;

INSERT INTO player_profiles(realm_id, player_id, role_name)
SELECT 1, player_id::text, role_name FROM pj0_accounts
ON CONFLICT (realm_id, player_id) DO NOTHING;

INSERT INTO game_operations(realm_id, player_id, command, operation_id, request_digest, response, config_version)
SELECT 1, player_id::text, command::integer, operation_id, request_digest, response, config_version
FROM pj0_player_operations
ON CONFLICT (realm_id, player_id, command, operation_id) DO NOTHING;
