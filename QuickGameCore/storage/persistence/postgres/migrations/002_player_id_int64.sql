-- 将玩家主键转换为有符号 bigint，同时保留旧项目表上的玩家外键。
DO $migration$
DECLARE
    fk record;
    col record;
BEGIN
    CREATE TEMP TABLE _framework_player_id_fks ON COMMIT DROP AS
        SELECT c.conrelid, c.conname, pg_get_constraintdef(c.oid) AS definition,
               child.attname AS local_player_column
        FROM pg_constraint c
        CROSS JOIN LATERAL unnest(c.conkey, c.confkey) WITH ORDINALITY AS key_pair(local_attnum, foreign_attnum, position)
        JOIN pg_attribute child ON child.attrelid = c.conrelid AND child.attnum = key_pair.local_attnum
        JOIN pg_attribute parent ON parent.attrelid = c.confrelid AND parent.attnum = key_pair.foreign_attnum
        WHERE c.contype = 'f' AND c.confrelid = 'game_players'::regclass
          AND parent.attname = 'player_id';

    FOR fk IN SELECT conrelid, conname FROM _framework_player_id_fks LOOP
        EXECUTE format('ALTER TABLE %s DROP CONSTRAINT %I', fk.conrelid::regclass, fk.conname);
    END LOOP;

    ALTER TABLE game_players DROP CONSTRAINT game_players_player_id_check;
    ALTER TABLE game_players ALTER COLUMN player_id TYPE bigint USING player_id::bigint;
    ALTER TABLE game_players ADD CONSTRAINT game_players_player_id_check CHECK (player_id <> 0);
    ALTER TABLE game_operations ALTER COLUMN player_id TYPE bigint USING player_id::bigint;

    -- 依赖框架玩家外键的旧项目 player_id 列也必须同步转换后才能恢复外键。
    FOR col IN
        SELECT DISTINCT a.attrelid::regclass AS table_name, a.attname AS column_name
        FROM _framework_player_id_fks f
        JOIN pg_attribute a ON a.attrelid = f.conrelid AND a.attname = f.local_player_column
        JOIN pg_type t ON t.oid = a.atttypid
        WHERE a.attnum > 0 AND NOT a.attisdropped
          AND t.typname IN ('text', 'varchar', 'bpchar')
    LOOP
        EXECUTE format('ALTER TABLE %s ALTER COLUMN %I TYPE bigint USING %I::bigint', col.table_name, col.column_name, col.column_name);
    END LOOP;

    FOR fk IN SELECT conrelid, conname, definition FROM _framework_player_id_fks LOOP
        EXECUTE format('ALTER TABLE %s ADD CONSTRAINT %I %s', fk.conrelid::regclass, fk.conname, fk.definition);
    END LOOP;
END
$migration$;
