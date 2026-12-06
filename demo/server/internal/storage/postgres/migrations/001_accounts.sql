-- 保留旧版本自动建表时写入的账号、密码哈希和角色名。
CREATE TABLE IF NOT EXISTS pj0_accounts (
    username text COLLATE "C" NOT NULL,
    password_login boolean NOT NULL,
    password_hash bytea,
    role_name text NOT NULL DEFAULT '',
    PRIMARY KEY (username, password_login)
);

ALTER TABLE pj0_accounts
    ADD COLUMN player_id bigint GENERATED ALWAYS AS IDENTITY UNIQUE;

CREATE TABLE pj0_player_operations (
    player_id bigint NOT NULL REFERENCES pj0_accounts (player_id),
    command bigint NOT NULL,
    operation_id text NOT NULL,
    request_digest bytea NOT NULL CHECK (octet_length(request_digest) = 32),
    response bytea NOT NULL,
    config_version text NOT NULL,
    PRIMARY KEY (player_id, command, operation_id)
);
