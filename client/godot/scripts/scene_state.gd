extends RefCounted
class_name DemoSceneState

var entered := false
var instance_id := ""
var membership := ""
var local_player_id := "0"
var version := "0"
var players: Dictionary = {}
var current_snapshot: Dictionary = {}
var stream_seq := "0"
var chunks: Dictionary = {}
var bombs: Dictionary = {}
var blast_chunks: Dictionary = {}
var needs_resync := false
var heartbeat_lag_count := 0
var status := "未入场"
# 每次成员关系建立或清理都会递增，用于丢弃旧成员的迟到请求响应。
var membership_generation := 0

func reset_for_reconnect() -> void:
	membership_generation += 1
	entered = false
	instance_id = ""
	membership = ""
	local_player_id = "0"
	version = "0"
	players.clear()
	current_snapshot.clear()
	stream_seq = "0"
	chunks.clear()
	bombs.clear()
	blast_chunks.clear()
	needs_resync = false
	heartbeat_lag_count = 0
	status = "已断开"

func enter_succeeded(login_player_id: String, enter_result: Dictionary) -> bool:
	if enter_result.is_empty() or not enter_result.has("membership") or not enter_result.has("snapshot"):
		return false
	if str(enter_result.membership).is_empty() or str(enter_result.snapshot.get("instance_id", "")).is_empty():
		return false
	var response_instance := str(enter_result.snapshot.instance_id)
	if response_instance == instance_id and _decimal_compare(str(enter_result.snapshot.get("version", "0")), version) <= 0:
		return false
	# 先在临时状态应用初始快照；版本冲突或快照拒绝时不得污染当前成员关系。
	var candidate := DemoSceneState.new()
	candidate.local_player_id = login_player_id
	if not candidate.apply_snapshot(enter_result.snapshot, true):
		return false
	entered = true
	instance_id = candidate.instance_id
	membership = str(enter_result.membership)
	local_player_id = candidate.local_player_id
	version = candidate.version
	players = candidate.players
	current_snapshot = candidate.current_snapshot
	stream_seq = candidate.stream_seq
	chunks = candidate.chunks
	bombs = candidate.bombs
	blast_chunks = candidate.blast_chunks
	needs_resync = false
	heartbeat_lag_count = 0
	status = candidate.status
	membership_generation += 1
	return true

func apply_snapshot(snapshot: Dictionary, initial := false) -> bool:
	if not entered and not initial:
		return false
	if snapshot.is_empty() or str(snapshot.get("instance_id", "")).is_empty():
		return false
	var new_instance := str(snapshot.instance_id)
	if not instance_id.is_empty() and new_instance != instance_id:
		# 新实例 ID 表示服务端重启；丢弃旧成员状态并允许版本从零重新开始。
		if not initial: return false
		players.clear()
		version = "0"
		current_snapshot.clear()
	var incoming_seq := str(snapshot.get("stream_seq", "0"))
	if new_instance == instance_id and _decimal_compare(incoming_seq, stream_seq) <= 0 and _decimal_compare(str(snapshot.get("version", "0")), version) <= 0:
		return false
	# 完整局部快照是唯一重设基准的途径，必须先丢弃旧 AOI 中所有地形和实体。
	instance_id = new_instance
	version = str(snapshot.get("version", "0"))
	stream_seq = incoming_seq
	current_snapshot = snapshot.duplicate(true)
	players.clear()
	chunks.clear()
	bombs.clear()
	blast_chunks.clear()
	for player in snapshot.get("players", []):
		players[str(player.get("player_id", "0"))] = player
	for chunk in snapshot.get("map_chunks", []):
		chunks[_chunk_key(int(chunk.get("x", -1)), int(chunk.get("y", -1)))] = chunk.duplicate(true)
	for bomb in snapshot.get("bombs", []):
		bombs[str(bomb.get("bomb_id", ""))] = bomb
	for chunk in snapshot.get("blast_chunks", []):
		if not _blast_chunk_is_empty(chunk):
			blast_chunks[_chunk_key(int(chunk.get("x", -1)), int(chunk.get("y", -1)))] = chunk.duplicate(true)
	needs_resync = false
	heartbeat_lag_count = 0
	status = _phase_status(int(snapshot.get("phase", 0)), snapshot.get("result", {}), players.get(local_player_id, {}))
	return true

func can_place_bomb() -> bool:
	# 客户端只按已收到的权威快照决定是否发请求；合法性仍由 scene-server 再次校验。
	if not entered or status != "对局进行中": return false
	var player: Dictionary = players.get(local_player_id, {})
	return bool(player.get("participating", false)) and int(player.get("hp", 0)) > 0

func _phase_status(phase: int, result: Dictionary, local_player: Dictionary) -> String:
	match phase:
		1: return "等待玩家"
		2: return "对局进行中"
		3: return "战果确认中"
		4:
			# 进行中加入的观战者不计为失败者；结算界面仍明确展示已确认的局结果。
			if not bool(local_player.get("participating", false)): return "观战结束（结果已确认）"
			if bool(result.get("draw", false)): return "本局平局（已确认）"
			if str(result.get("winner_id", "0")) == local_player_id: return "本局胜利（已确认）"
			return "本局失败（已确认）"
		_: return "场景已连接"

func apply_push(push: Dictionary) -> bool:
	if not entered or str(push.get("membership", "")) != membership:
		return false
	if push.has("patch"):
		return apply_patch(push.patch)
	var snapshot: Dictionary = push.get("snapshot", {})
	if str(snapshot.get("instance_id", "")) != instance_id:
		return false
	return apply_snapshot(snapshot)

# apply_patch 只接受当前实例的紧邻补丁；任何序号或区块修订缺口都停止应用并要求整份 AOI 重同步。
func apply_patch(patch: Dictionary) -> bool:
	if not entered or patch.is_empty() or str(patch.get("instance_id", "")) != instance_id:
		return false
	if str(patch.get("base_seq", "")) != stream_seq or _decimal_compare(str(patch.get("stream_seq", "0")), stream_seq) <= 0:
		needs_resync = true
		return false
	# 在临时副本上完整验证补丁，避免坏字段导致缓存只提交一半。
	var next_chunks: Dictionary = chunks.duplicate(true)
	var next_players: Dictionary = players.duplicate(true)
	var next_bombs: Dictionary = bombs.duplicate(true)
	var next_blast_chunks: Dictionary = blast_chunks.duplicate(true)
	var next_snapshot: Dictionary = current_snapshot.duplicate(true)
	var chunks_left_keys: Array[String] = []
	for ref in patch.get("chunks_left", []):
		var key := _chunk_key(int(ref.get("x", -1)), int(ref.get("y", -1)))
		next_chunks.erase(key)
		next_blast_chunks.erase(key)
		chunks_left_keys.append(key)
	for chunk in patch.get("chunks_entered", []):
		if not _valid_chunk(chunk): needs_resync = true; return false
		var key := _chunk_key(int(chunk.x), int(chunk.y))
		if next_chunks.has(key) and _decimal_compare(str(chunk.get("revision", "0")), str(next_chunks[key].get("revision", "0"))) <= 0:
			needs_resync = true; return false
		next_chunks[key] = chunk.duplicate(true)
	var changed_revisions: Dictionary = {}
	for change in patch.get("tile_changes", []):
		var x := int(change.get("x", -1)); var y := int(change.get("y", -1))
		var key := _chunk_key(x >> 4, y >> 4)
		if x < 0 or y < 0 or not next_chunks.has(key) or int(change.get("tile", -1)) < 0 or int(change.tile) > 2:
			needs_resync = true; return false
		var chunk: Dictionary = next_chunks[key]
		var local_x := x % 16; var local_y := y % 16
		if local_x >= int(chunk.width) or local_y >= int(chunk.height): needs_resync = true; return false
		var revision := str(change.get("revision", "0"))
		var previous := str(changed_revisions.get(key, chunk.get("revision", "0")))
		if changed_revisions.has(key):
			if revision != previous: needs_resync = true; return false
		elif _decimal_compare(revision, previous) <= 0:
			# revision 是区块的绝对修订号，合并窗口可跳号；补丁序号负责发现丢包。
			needs_resync = true; return false
		chunk.tiles[local_y * int(chunk.width) + local_x] = int(change.tile)
		chunk.revision = revision
		next_chunks[key] = chunk
		changed_revisions[key] = revision
	for player in patch.get("players_entered", []): next_players[str(player.get("player_id", "0"))] = player
	for change in patch.get("players_changed", []):
		var id := str(change.get("player_id", "0"))
		if not next_players.has(id): needs_resync = true; return false
		var player: Dictionary = next_players[id]
		var present: Array = change.get("_present", [])
		for field in ["x", "y", "hp", "participating"]:
			var number: int = {"x": 2, "y": 3, "hp": 4, "participating": 5}[field]
			if present.has(number) or (present.is_empty() and change.has(field)): player[field] = change[field]
		next_players[id] = player
	for id in patch.get("players_left", []): next_players.erase(str(id))
	for bomb in patch.get("bombs_entered", []): next_bombs[str(bomb.get("bomb_id", ""))] = bomb
	for id in patch.get("bombs_left", []): next_bombs.erase(str(id))
	for chunk in patch.get("blast_chunks_changed", []):
		var key := _chunk_key(int(chunk.x), int(chunk.y))
		if _blast_chunk_is_empty(chunk): next_blast_chunks.erase(key)
		else: next_blast_chunks[key] = chunk.duplicate(true)
	# 离开 AOI 的区块不可因同批清除通知再次留在客户端缓存。
	for key in chunks_left_keys: next_blast_chunks.erase(key)
	if not patch.get("battle", {}).is_empty():
		next_snapshot["phase"] = patch.battle.get("phase", 0)
		next_snapshot["rules"] = patch.battle.get("rules", {})
		next_snapshot["result"] = patch.battle.get("result", {})
		next_snapshot["battle_id"] = patch.battle.get("battle_id", "")
	next_snapshot["players"] = next_players.values()
	next_snapshot["bombs"] = next_bombs.values()
	next_snapshot["blast_chunks"] = next_blast_chunks.values()
	chunks = next_chunks
	players = next_players
	bombs = next_bombs
	blast_chunks = next_blast_chunks
	current_snapshot = next_snapshot
	stream_seq = str(patch.stream_seq)
	current_snapshot["stream_seq"] = stream_seq
	needs_resync = false
	heartbeat_lag_count = 0
	status = _phase_status(int(current_snapshot.get("phase", 0)), current_snapshot.get("result", {}), players.get(local_player_id, {}))
	return true

# heartbeat_is_behind 只统计有效当前成员的心跳回复；连续两次报告仍落后时请求完整快照。
func heartbeat_is_behind(latest_seq: String, response_membership: String) -> bool:
	if not entered or response_membership != membership: return false
	if _decimal_compare(latest_seq, stream_seq) > 0:
		heartbeat_lag_count += 1
	else:
		heartbeat_lag_count = 0
	return heartbeat_lag_count >= 2

func _valid_chunk(chunk: Dictionary) -> bool:
	var width := int(chunk.get("width", 0)); var height := int(chunk.get("height", 0))
	return width >= 1 and width <= 16 and height >= 1 and height <= 16 and chunk.get("tiles", PackedByteArray()).size() == width * height

func _blast_chunk_is_empty(chunk: Dictionary) -> bool:
	if chunk.has("expires_at_unix_ms_le"):
		for value in chunk.expires_at_unix_ms_le:
			if int(value) != 0: return false
		return true
	for expiry in chunk.get("expires_at_unix_ms", []):
		if str(expiry) != "0": return false
	return true

func _chunk_key(x: int, y: int) -> String:
	return "%d,%d" % [x, y]

func _decimal_compare(left: String, right: String) -> int:
	if left.length() != right.length(): return 1 if left.length() > right.length() else -1
	if left == right: return 0
	return 1 if left > right else -1
