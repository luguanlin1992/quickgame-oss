ALTER TABLE game_players
 ADD COLUMN owner_node text NOT NULL DEFAULT '',
 ADD COLUMN owner_epoch bigint NOT NULL DEFAULT 0 CHECK (owner_epoch>=0),
 ADD COLUMN lease_until timestamptz NOT NULL DEFAULT '-infinity';
CREATE INDEX game_players_owner_node_idx ON game_players(owner_node) WHERE owner_node<>'';
