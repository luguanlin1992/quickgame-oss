CREATE TABLE game_components (
 realm_id bigint NOT NULL,
 player_id text NOT NULL,
 model_name varchar(48) NOT NULL,
 data jsonb NOT NULL CHECK (jsonb_typeof(data)='object' AND octet_length(data::text)<=65536),
 PRIMARY KEY (realm_id,player_id,model_name),
 FOREIGN KEY (realm_id,player_id) REFERENCES game_players(realm_id,player_id)
);
