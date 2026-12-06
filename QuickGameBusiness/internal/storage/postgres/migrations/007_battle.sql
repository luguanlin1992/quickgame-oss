-- 战斗结果与胜场汇总是排行榜的持久化权威来源；区服修订号与结果同事务更新。
CREATE TABLE battle_results (
    realm_id bigint NOT NULL,
    battle_id text NOT NULL,
    config_version text NOT NULL,
    started_at timestamptz NOT NULL,
    ended_at timestamptz NOT NULL,
    winner_id text,
    revision bigint NOT NULL CHECK (revision > 0),
    PRIMARY KEY (realm_id, battle_id),
    CHECK (ended_at >= started_at)
);

CREATE TABLE battle_result_players (
    realm_id bigint NOT NULL,
    battle_id text NOT NULL,
    player_id text NOT NULL,
    final_hp integer NOT NULL CHECK (final_hp >= 0),
    alive boolean NOT NULL,
    "left" boolean NOT NULL,
    PRIMARY KEY (realm_id, battle_id, player_id),
    FOREIGN KEY (realm_id, battle_id) REFERENCES battle_results(realm_id, battle_id) ON DELETE CASCADE
);

CREATE TABLE battle_win_counts (
    realm_id bigint NOT NULL,
    player_id text NOT NULL,
    wins bigint NOT NULL CHECK (wins > 0),
    PRIMARY KEY (realm_id, player_id)
);

CREATE TABLE battle_leaderboard_revisions (
    realm_id bigint PRIMARY KEY,
    revision bigint NOT NULL CHECK (revision >= 0)
);
