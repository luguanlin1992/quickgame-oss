CREATE TABLE game_players (
    realm_id bigint NOT NULL CHECK (realm_id BETWEEN 1 AND 4294967295),
    player_id text NOT NULL CHECK (player_id ~ '^[1-9][0-9]{0,19}$'),
    version bigint NOT NULL DEFAULT 0 CHECK (version >= 0),
    PRIMARY KEY (realm_id, player_id)
);
CREATE TABLE game_operations (
    realm_id bigint NOT NULL,
    player_id text NOT NULL,
    command integer NOT NULL CHECK (command > 0),
    operation_id varchar(128) NOT NULL,
    request_digest bytea NOT NULL CHECK (octet_length(request_digest) = 32),
    response bytea NOT NULL CHECK (octet_length(response) <= 16777216),
    config_version text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT clock_timestamp(),
    PRIMARY KEY (realm_id, player_id, command, operation_id),
    FOREIGN KEY (realm_id, player_id) REFERENCES game_players(realm_id, player_id)
);
