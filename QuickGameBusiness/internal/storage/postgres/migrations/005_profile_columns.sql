-- 从旧版 Profile JSONB 组件切换到关系列。迁移前必须停止旧服务写入。
-- 保留 game_components 原始行用于核查；新服务不再更新旧 Profile 行。
ALTER TABLE player_profiles ADD CONSTRAINT profile_level_bounds CHECK (level BETWEEN 0 AND 1000);
ALTER TABLE player_profiles ADD CONSTRAINT profile_nickname_bytes CHECK (octet_length(nickname)<=48);

DO $$
BEGIN
 IF EXISTS (
  SELECT 1 FROM game_components WHERE model_name='Profile' AND (
   data->'version' IS DISTINCT FROM '1'::jsonb OR
   jsonb_typeof(data->'data') IS DISTINCT FROM 'object' OR
   data - ARRAY['version','data'] <> '{}'::jsonb OR
   (data->'data') - ARRAY['Nickname','Level','TutorialDone'] <> '{}'::jsonb OR
   ((data->'data') ? 'Nickname' AND jsonb_typeof(data->'data'->'Nickname') IS DISTINCT FROM 'string') OR
   ((data->'data') ? 'Level' AND jsonb_typeof(data->'data'->'Level') IS DISTINCT FROM 'number') OR
   ((data->'data') ? 'TutorialDone' AND jsonb_typeof(data->'data'->'TutorialDone') IS DISTINCT FROM 'boolean')
  )
 ) THEN
  RAISE EXCEPTION 'incompatible legacy Profile; repair/migrate data before upgrading';
 END IF;
END $$;

INSERT INTO player_profiles(realm_id,player_id,nickname,level,tutorial_done)
SELECT realm_id,player_id,
 COALESCE(data->'data'->>'Nickname',''),
 COALESCE((data->'data'->>'Level')::bigint,0),
 COALESCE((data->'data'->>'TutorialDone')::boolean,false)
FROM game_components WHERE model_name='Profile';
