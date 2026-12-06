extends SceneTree

const SceneStateScript = preload("res://scripts/scene_state.gd")
const ConnectionScript = preload("res://scripts/scene_connection.gd")
const SceneViewScript = preload("res://scripts/scene_view.gd")
var failures := 0

func _initialize() -> void:
	var state := SceneStateScript.new()
	var invalid_enter := SceneStateScript.new()
	check(not invalid_enter.enter_succeeded("42", {"membership": "partial", "snapshot": {"version": "1"}}), "无效快照的入场必须失败")
	check(not invalid_enter.entered and invalid_enter.membership.is_empty() and invalid_enter.instance_id.is_empty(), "无效入场不得留下半提交的成员状态")
	var transactional := SceneStateScript.new()
	check(transactional.enter_succeeded("42", {"membership": "old-member", "snapshot": {"instance_id": "same", "version": "2", "players": []}}), "事务性入场前置成员应成功")
	check(not transactional.enter_succeeded("42", {"membership": "new-member", "snapshot": {"instance_id": "same", "version": "1", "players": []}}), "过期快照入场必须失败")
	check(transactional.entered and transactional.membership == "old-member" and transactional.version == "2", "拒绝的入场不得覆盖现有成员状态")
	var base := {"instance_id": "server-A", "version": "2", "players": [{"player_id": "9007199254740993", "x": 5.0, "y": 6.0}]}
	check(not state.apply_snapshot(base), "入场前推送不得生成角色")
	check(state.enter_succeeded("9007199254740993", {"membership": "member-A", "snapshot": base}), "成功入场应应用初始快照")
	check(state.players.has("9007199254740993"), "本地玩家 ID 必须精确匹配")
	check(not state.apply_push({"membership": "member-old", "snapshot": base}), "旧成员推送必须忽略")
	check(not state.apply_push({"membership": "member-A", "snapshot": {"instance_id": "server-old", "version": "99", "players": []}}), "旧实例推送必须忽略")
	check(not state.apply_push({"membership": "member-A", "snapshot": {"instance_id": "server-A", "version": "1", "players": []}}), "旧版本推送必须忽略")
	check(state.apply_push({"membership": "member-A", "snapshot": {"instance_id": "server-A", "version": "3", "players": []}}), "当前实例的新版本推送应应用")
	var local_aoi := SceneStateScript.new()
	var aoi_snapshot := {"instance_id": "aoi-A", "stream_seq": "10", "map_width": 2048, "map_height": 2048, "map_chunks": [{"x": 0, "y": 0, "width": 2, "height": 2, "revision": "1", "tiles": PackedByteArray([0, 0, 0, 0])}], "blast_chunks": [{"x": 0, "y": 0, "width": 2, "height": 2, "expires_at_unix_ms": ["100", "0", "0", "0"]}], "players": [{"player_id": "42", "x": 64.0, "y": 64.0}], "bombs": [], "explosions": []}
	check(local_aoi.enter_succeeded("42", {"membership": "m-aoi", "snapshot": aoi_snapshot}), "包含局部区块的完整快照应建立 AOI 缓存")
	check(local_aoi.chunks.has("0,0") and local_aoi.stream_seq == "10", "完整快照应重建区块缓存并设定序号")
	var patch_enter := {"membership": "m-aoi", "patch": {"instance_id": "aoi-A", "base_seq": "10", "stream_seq": "11", "chunks_entered": [{"x": 1, "y": 0, "width": 2, "height": 2, "revision": "1", "tiles": PackedByteArray([0, 0, 0, 0])}], "tile_changes": [{"x": 1, "y": 1, "tile": 2, "revision": "3"}], "players_left": [], "bombs_entered": [{"bomb_id": "b-a", "owner_id": "42"}], "bombs_left": [], "blast_chunks_changed": [{"x": 1, "y": 0, "width": 2, "height": 2, "expires_at_unix_ms": ["100", "0", "0", "0"]}]}}
	check(not local_aoi.heartbeat_is_behind("11", "m-aoi"), "首个领先心跳只记录一个待追上的序号")
	check(local_aoi.apply_push(patch_enter), "匹配实例、membership 和基准序号的补丁应应用，合并窗口内区块修订可从 1 跳到 3")
	check(not local_aoi.heartbeat_is_behind("12", "m-aoi"), "收到对应补丁后，下一次持续领先的心跳必须重新计数而不能误触发重同步")
	check(local_aoi.chunks.has("1,0") and int(local_aoi.chunks["0,0"].tiles[3]) == 2, "新 AOI 区块及全局坐标格子变更应合并")
	var partly_invalid := {"membership": "m-aoi", "patch": {"instance_id": "aoi-A", "base_seq": "11", "stream_seq": "12", "tile_changes": [{"x": 1, "y": 1, "tile": 0, "revision": "4"}], "players_changed": [{"player_id": "missing", "hp": 0}], "chunks_entered": [], "chunks_left": [], "players_entered": [], "players_left": [], "bombs_entered": [], "bombs_left": [], "blast_chunks_changed": []}}
	check(not local_aoi.apply_push(partly_invalid) and local_aoi.stream_seq == "11" and int(local_aoi.chunks["0,0"].tiles[3]) == 2, "补丁中后续实体错误时前面的地形变更也不得部分提交")
	var full_chunk_jump := {"membership": "m-aoi", "patch": {"instance_id": "aoi-A", "base_seq": "11", "stream_seq": "12", "chunks_entered": [{"x": 0, "y": 0, "width": 2, "height": 2, "revision": "5", "tiles": PackedByteArray([0, 0, 0, 0])}], "chunks_left": [], "tile_changes": [], "players_entered": [], "players_changed": [], "players_left": [], "bombs_entered": [], "bombs_left": [], "blast_chunks_changed": []}}
	check(local_aoi.apply_push(full_chunk_jump) and str(local_aoi.chunks["0,0"].revision) == "5" and int(local_aoi.chunks["0,0"].tiles[3]) == 0, "完整区块可整体覆盖修订跳跃的最终格子状态")
	var player_update := {"membership": "m-aoi", "patch": {"instance_id": "aoi-A", "base_seq": "12", "stream_seq": "13", "chunks_entered": [], "chunks_left": [], "tile_changes": [], "players_entered": [], "players_changed": [{"player_id": "42", "hp": 0, "participating": false, "_present": [4, 5]}], "players_left": [], "bombs_entered": [], "bombs_left": [], "blast_chunks_changed": []}}
	check(local_aoi.apply_push(player_update) and int(local_aoi.players["42"].hp) == 0 and not bool(local_aoi.players["42"].participating), "补丁必须保留血量零和 false 状态的字段 presence")
	var patch_remove := {"membership": "m-aoi", "patch": {"instance_id": "aoi-A", "base_seq": "13", "stream_seq": "14", "chunks_left": [{"x": 0, "y": 0}], "players_entered": [], "players_changed": [], "players_left": [42], "bombs_entered": [], "bombs_left": ["b-a"], "tile_changes": [], "blast_chunks_changed": [{"x": 0, "y": 0, "width": 2, "height": 2, "expires_at_unix_ms": ["0", "0", "0", "0"]}]}}
	check(local_aoi.apply_push(patch_remove), "有效区块与实体移除补丁应应用")
	check(not local_aoi.chunks.has("0,0") and not local_aoi.players.has("42") and not local_aoi.bombs.has("b-a") and not local_aoi.blast_chunks.has("0,0"), "离开 AOI 的区块、实体及爆炸缓存必须一起移除")
	var clear_blast := {"membership": "m-aoi", "patch": {"instance_id": "aoi-A", "base_seq": "14", "stream_seq": "15", "chunks_entered": [], "chunks_left": [], "tile_changes": [], "players_entered": [], "players_changed": [], "players_left": [], "bombs_entered": [], "bombs_left": [], "blast_chunks_changed": [{"x": 1, "y": 0, "width": 2, "height": 2, "expires_at_unix_ms": ["0", "0", "0", "0"]}]}}
	check(local_aoi.apply_push(clear_blast) and not local_aoi.blast_chunks.has("1,0"), "全零爆炸区块更新应删除缓存项")
	var gap := {"membership": "m-aoi", "patch": {"instance_id": "aoi-A", "base_seq": "14", "stream_seq": "16"}}
	check(not local_aoi.apply_push(gap) and local_aoi.needs_resync, "中间序号缺口应立即拒绝并标记重同步")
	var old_instance_patch := {"membership": "m-aoi", "patch": {"instance_id": "server-old", "base_seq": "15", "stream_seq": "16"}}
	check(not local_aoi.apply_push(old_instance_patch), "旧实例补丁不得污染新房间")
	check(not local_aoi.heartbeat_is_behind("21", "old-membership"), "旧 membership 的心跳不能触发重同步")
	check(not local_aoi.heartbeat_is_behind("21", "m-aoi"), "单次尾部丢包只记录一次落后心跳")
	check(local_aoi.heartbeat_is_behind("21", "m-aoi"), "连续两次仍落后应触发完整快照恢复")
	var rebase_snapshot := aoi_snapshot.duplicate(true); rebase_snapshot.stream_seq = "20"; rebase_snapshot.map_chunks = []
	check(local_aoi.apply_snapshot(rebase_snapshot) and local_aoi.chunks.is_empty() and local_aoi.stream_seq == "20", "完整局部快照必须清空旧 AOI 并重新设基准")
	var followed_view = SceneViewScript.new()
	followed_view.local_player_id = "42"
	followed_view.apply_snapshot({"map_width": 2048, "map_height": 2048, "players": [{"player_id": "42", "x": 384.0, "y": 512.0}]})
	check(followed_view.camera_center() == Vector2(384.0, 512.0), "相机中心应跟随本地玩家插值坐标")
	followed_view.free()
	var alive := {"instance_id": "server-A", "version": "4", "phase": 2, "battle_id": "battle-A", "bombs": [{"bomb_id": "b1"}], "players": [{"player_id": "9007199254740993", "hp": 40, "participating": true}]}
	check(state.apply_push({"membership": "member-A", "snapshot": alive}), "更新的战斗快照应应用")
	var stale := alive.duplicate(true); stale.version = "3"; stale.players[0].hp = 100; stale.bombs.clear()
	check(not state.apply_push({"membership": "member-A", "snapshot": stale}), "旧版本快照不得回退血量和炸弹")
	check(state.can_place_bomb(), "存活参战玩家可以放弹")
	var dead := alive.duplicate(true); dead.version = "5"; dead.players[0].hp = 0
	check(state.apply_push({"membership": "member-A", "snapshot": dead}) and not state.can_place_bomb(), "本局淘汰玩家不得放弹")
	var restarted_instance := {"instance_id": "server-C", "version": "0", "phase": 1, "bombs": [], "explosions": [], "result": {}, "battle_id": "", "players": [{"player_id": "9007199254740993", "hp": 100, "participating": false}]}
	check(state.enter_succeeded("9007199254740993", {"membership": "member-C", "snapshot": restarted_instance}), "新场景实例应能重新入场")
	check(state.current_snapshot.get("battle_id", "x").is_empty() and state.current_snapshot.get("bombs", []).is_empty(), "实例变化时必须清除旧战斗状态")
	check(state.status == "等待玩家", "新实例等待阶段应更新 UI 状态")
	var finished := restarted_instance.duplicate(true); finished.version = "1"; finished.phase = 4; finished.result = {"battle_id": "confirmed", "winner_id": "9007199254740993", "draw": false}; finished.players[0].participating = true
	check(state.apply_push({"membership": "member-C", "snapshot": finished}) and state.status == "本局胜利（已确认）", "已确认结果快照应切换到胜利状态")
	var spectator_state := SceneStateScript.new()
	var spectator_snapshot := {"instance_id": "server-S", "version": "1", "phase": 4, "result": {"battle_id": "done", "winner_id": "77", "draw": false}, "players": [{"player_id": "42", "hp": 100, "participating": false}]}
	check(spectator_state.enter_succeeded("42", {"membership": "member-S", "snapshot": spectator_snapshot}), "观战者应能应用已有结算的场景快照")
	check(spectator_state.status.contains("观战") and not spectator_state.status.contains("失败"), "未参战玩家应显示观战结果而非本局失败")
	state.reset_for_reconnect()
	check(not state.entered and state.players.is_empty() and state.membership.is_empty(), "断线应清除成员和角色状态")
	var restarted := {"instance_id": "server-B", "version": "0", "players": []}
	check(state.enter_succeeded("42", {"membership": "member-B", "snapshot": restarted}), "服务端重启后新实例应允许版本从零重新入场")
	var connection = ConnectionScript.new()
	check(connection.enter_scene("1") == -1, "登录成功前不得入场")
	connection.request_id = 9
	connection._pending["9"] = {"command": 1009001}
	connection.disconnect_from_demo()
	check(connection.request_id == 0 and connection._pending.is_empty(), "断开连接应取消在途请求并重置 request_id")
	connection.free()
	if failures > 0:
		printerr("state_test: FAIL (%d)" % failures)
		quit(1)
	else:
		print("state_test: PASS")
		quit(0)

func check(condition: bool, message: String) -> void:
	if not condition:
		push_error(message)
		failures += 1
