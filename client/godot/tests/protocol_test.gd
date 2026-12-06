extends SceneTree

const Protocol = preload("res://scripts/scene_protocol.gd")
var failures := 0

func check(condition: bool, message: String) -> void:
	if not condition:
		push_error(message)
		failures += 1

func _initialize() -> void:
	var fixture_path := "res://tests/fixtures.json"
	if not FileAccess.file_exists(fixture_path):
		push_error("缺少 Go 生成的 fixture: " + fixture_path)
		quit(1)
		return
	var fixtures: Variant = JSON.parse_string(FileAccess.get_file_as_string(fixture_path))
	if typeof(fixtures) != TYPE_DICTIONARY:
		push_error("fixture JSON 无效")
		quit(1)
		return
	for item in fixtures["envelopes"]:
		var bytes: PackedByteArray = Protocol.decode_hex(item["hex"])
		var decoded: Dictionary = Protocol.decode_envelope(bytes)
		check(decoded["request_id"] == item["request_id"], "request_id 必须精确保留为十进制字符串")
		check(Protocol.encode_envelope(decoded).hex_encode() == item["hex"], "Envelope 编解码往返不一致")
	var snapshot: Dictionary = Protocol.decode_scene_snapshot(Protocol.decode_hex(fixtures.scene.hex))
	check(snapshot.get("version", "") == "18446744073709551615", "Snapshot uint64 最大值必须精确保留")
	check(snapshot.get("players", []).size() == 1 and snapshot.players[0].player_id == "9223372036854775807", "玩家 int64 ID 必须精确保留")
	check(snapshot.get("players", []).size() == 1 and is_equal_approx(snapshot.players[0].x, 1.25) and is_equal_approx(snapshot.players[0].y, -2.5), "Go float32 字节序解码错误")
	check(Protocol.encode_scene_snapshot(snapshot).hex_encode() == fixtures.scene.hex, "SceneSnapshot protobuf 字节往返不一致")
	var signed_id := Protocol.decode_i64(Protocol.encode_i64("-9223372036854775808"), 0)
	check(signed_id.ok and signed_id.value == "-9223372036854775808", "int64 最小值必须按十进制字符串精确保留")
	var signed_scene := {"players": [{"player_id": "-42"}], "bombs": [{"bomb_id": "b", "owner_id": "-7"}], "result": {"battle_id": "b", "winner_id": "-1"}}
	var signed_roundtrip := Protocol.decode_scene_snapshot(Protocol.encode_scene_snapshot(signed_scene))
	check(signed_roundtrip.players[0].player_id == "-42" and signed_roundtrip.bombs[0].owner_id == "-7" and signed_roundtrip.result.winner_id == "-1", "玩家、房主与获胜者 ID 必须保留有符号 int64")
	var aoi_snapshot := {"instance_id": "aoi", "stream_seq": "12", "map_width": 2048, "map_height": 2048, "map_chunks": [{"x": 0, "y": 0, "width": 2, "height": 2, "revision": "3", "tiles": PackedByteArray([0, 1, 2, 0])}], "blast_chunks": [{"x": 0, "y": 0, "width": 2, "height": 2, "expires_at_unix_ms": ["100", "200", "300", "400"]}]}
	var decoded_aoi := Protocol.decode_scene_snapshot(Protocol.encode_scene_snapshot(aoi_snapshot))
	check(decoded_aoi.get("stream_seq", "") == "12" and decoded_aoi.get("map_chunks", []).size() == 1 and decoded_aoi.get("map_chunks", [])[0].tiles == PackedByteArray([0, 1, 2, 0]), "完整局部快照必须往返区块、修订与流序号")
	check(decoded_aoi.get("blast_chunks", []).size() == 1 and decoded_aoi.blast_chunks[0].expires_at_unix_ms == ["100", "200", "300", "400"], "逐格爆炸到期时间须按小端 uint64 往返")
	var patch_bytes: PackedByteArray = Protocol.decode_hex(fixtures.patch.hex)
	var patch: Dictionary = Protocol.decode_scene_patch(patch_bytes)
	check(not patch.is_empty(), "Go ScenePatch fixture 必须可解码")
	check(Protocol.encode_scene_patch(patch).hex_encode() == fixtures.patch.hex, "ScenePatch protobuf 字节往返不一致")
	check(patch.get("chunks_entered", []).size() == 1 and patch.chunks_entered[0].tiles == PackedByteArray([0, 1, 2, 0, 1, 2]), "ScenePatch 区块应保留按行格子")
	check(patch.get("players_left", []) == ["42", "9007199254740993"], "Go packed repeated int64 玩家移除列表应精确保留")
	var oversized_patch := PackedByteArray(); oversized_patch.resize(262145)
	check(Protocol.decode_scene_patch(oversized_patch).is_empty(), "超过解码长度上限的 AOI 负载必须拒绝")
	var heartbeat_bytes := Protocol.encode_heartbeat_request("member-A", "9007199254740993")
	var heartbeat_request := Protocol.decode_heartbeat_request(heartbeat_bytes)
	check(heartbeat_request.get("membership", "") == "member-A" and heartbeat_request.get("last_applied_seq", "") == "9007199254740993", "心跳请求必须携带并精确保留最后应用序号")
	var heartbeat_response := Protocol.decode_heartbeat_response(Protocol._int_field(1, 1) + Protocol._u64_field(2, "12"))
	check(heartbeat_response.get("accepted", false) and heartbeat_response.get("latest_seq", "") == "12", "心跳响应必须回报服务端最近发出序号")
	var patch_push_body := Protocol._string_field(1, "member-A") + Protocol._bytes_field(2, patch_bytes)
	check(Protocol.decode_patch_push(patch_push_body).get("patch", {}).get("stream_seq", "") == "5", "ScenePatchPush 应解出 membership 与补丁序号")
	var bomb_remove := Protocol.decode_scene_patch(Protocol._string_field(1, "i") + Protocol._u64_field(2, "1") + Protocol._u64_field(3, "2") + Protocol._string_field(11, "bomb-7"))
	check(bomb_remove.get("bombs_left", []) == ["bomb-7"], "重复 string 类型 bombs_left 必须按 UTF-8 解码为 ID")
	var move := Protocol.decode_move_request(Protocol.decode_hex(fixtures.move.hex))
	check(move.get("direction_x", 0) == -1 and move.get("direction_y", 0) == 1 and move.get("input_sequence", "") == "9007199254740993", "sint32 或大 u64 解码错误")
	check(Protocol.encode_move_request("m-1", "9007199254740993", -1, 1).hex_encode() == fixtures.move.hex, "SceneMoveRequest 编码与 Go 不一致")
	var bomb_body := Protocol.encode_place_bomb_request("member", "9007199254740993")
	check(Protocol.decode_place_bomb_request(bomb_body).get("input_sequence", "") == "9007199254740993", "ScenePlaceBomb 必须精确保留独立输入序号")
	check(Protocol.decode_place_bomb_response(Protocol.decode_hex("0801")).get("accepted", false), "放弹响应应解析 accepted")
	var battle_fixture := {"instance_id": "i", "version": "9", "map_width": 1024, "map_height": 768, "players": [{"player_id": "42", "x": 64.0, "y": 64.0, "hp": 70, "participating": true}], "rules": {"config_version": "v1", "fuse_ms": 3000, "max_bombs": 4, "damage": 10, "initial_hp": 100}, "bombs": [{"bomb_id": "b1", "owner_id": "42", "x": 64.0, "y": 64.0, "explode_at_unix_ms": 123456}], "phase": 2, "battle_id": "battle-1", "result": {"battle_id": "battle-1", "winner_id": "42", "draw": false}}
	var decoded_battle: Dictionary = Protocol.decode_scene_snapshot(Protocol.encode_scene_snapshot(battle_fixture))
	check(decoded_battle.get("phase", 0) == 2 and decoded_battle.get("players", [])[0].get("hp", 0) == 70, "扩展快照应包含阶段和玩家血量")
	check(decoded_battle.get("bombs", []).size() == 1 and decoded_battle.get("rules", {}).get("fuse_ms", 0) == 3000 and decoded_battle.get("result", {}).get("winner_id", "") == "42", "扩展快照应包含炸弹、规则和确认结果")
	var leaderboard := Protocol.decode_leaderboard_response(Protocol.encode_leaderboard_response([{"player_id": "42", "wins": 7}]))
	check(leaderboard.get("entries", []).size() == 1 and leaderboard.entries[0].wins == 7, "排行榜响应应编解码前十记录")
	var rooms_body := Protocol._bytes_field(1, Protocol._string_field(1, "room-a") + Protocol._string_field(2, "新手房") + Protocol._int_field(3, 12))
	var rooms := Protocol.decode_scene_rooms_response(rooms_body)
	check(rooms.get("rooms", []).size() == 1 and rooms.rooms[0] == {"room_id": "room-a", "name": "新手房", "member_count": 12}, "房间列表应只解码 ID、名称和人数")
	check(Protocol.decode_scene_rooms_response(PackedByteArray()).get("rooms", []).is_empty(), "空房间响应应清晰表示为空列表")
	check(Protocol.encode_enter_request("7", "room-a").hex_encode() == (Protocol._u64_field(1, "7") + Protocol._string_field(2, "room-a")).hex_encode(), "入场请求应携带选中的 room_id")
	var crowded_players: Array = []
	for index in range(65): crowded_players.append({"player_id": str(index + 1)})
	var crowded_snapshot: Dictionary = Protocol.decode_scene_snapshot(Protocol.encode_scene_snapshot({"instance_id": "large", "version": "1", "players": crowded_players}))
	check(crowded_snapshot.get("players", []).size() == 65, "合法的 65 人快照不得受旧 64 人客户端限额影响")
	var oversized_leaderboard := PackedByteArray()
	for index in range(11): oversized_leaderboard.append_array(Protocol._bytes_field(1, Protocol._u64_field(1, str(index + 1))))
	check(Protocol.decode_leaderboard_response(oversized_leaderboard).is_empty(), "排行榜超过十条时必须拒绝")
	var excessive_bombs: Array = []
	for index in range(769): excessive_bombs.append({"bomb_id": str(index), "owner_id": "1", "explode_at_unix_ms": "1"})
	check(Protocol.decode_scene_snapshot(Protocol.encode_scene_snapshot({"instance_id": "large", "version": "1", "bombs": excessive_bombs})).is_empty(), "超过 768 枚炸弹时必须拒绝快照")
	check(Protocol.decode_heartbeat_response(Protocol.decode_hex(fixtures.default.hex)).get("accepted", true) == false, "proto3 默认字段应为 false")
	var combined: PackedByteArray = Protocol.decode_hex(fixtures.frames.hex)
	var first := Protocol.decode_tcp_frames(combined.slice(0, 6))
	check(first.ok and first.frames.is_empty() and first.buffer.size() == 6, "半包必须保留并等待后续字节")
	var second := Protocol.decode_tcp_frames(first.buffer + combined.slice(6))
	check(second.ok and second.frames.size() == 2 and second.buffer.is_empty(), "粘连的多帧必须完整拆分")
	if second.frames.size() == 2:
		check(second.frames[0].hex_encode() == fixtures.envelopes[0].hex and second.frames[1].hex_encode() == fixtures.envelopes[1].hex, "Go wire.Write 大端帧头解析错误")
	check(not Protocol.decode_tcp_frames(PackedByteArray([0, 4, 0, 1])).ok, "超长帧头必须拒绝")
	for malformed in fixtures["malformed"]:
		check(not Protocol.try_decode_envelope(Protocol.decode_hex(malformed)).get("ok", true), "malformed Protobuf 必须被拒绝")
	if failures == 0:
		_write_result(fixtures, snapshot, patch)
	if failures > 0:
		printerr("protocol_test: FAIL (%d)" % failures)
		quit(1)
	else:
		print("protocol_test: PASS")
		quit(0)

func _write_result(fixtures: Dictionary, snapshot: Dictionary, patch: Dictionary) -> void:
	var envelopes: Array = []
	for item in fixtures.envelopes:
		var decoded: Dictionary = Protocol.decode_envelope(Protocol.decode_hex(item.hex))
		envelopes.append({"hex": Protocol.encode_envelope(decoded).hex_encode()})
	var result := {"envelopes": envelopes, "scene": {"hex": Protocol.encode_scene_snapshot(snapshot).hex_encode()}, "patch": {"hex": Protocol.encode_scene_patch(patch).hex_encode()}, "move": {"hex": Protocol.encode_move_request("m-1", "9007199254740993", -1, 1).hex_encode()}, "default": {"hex": ""}}
	var file := FileAccess.open("res://tests/godot_result.json", FileAccess.WRITE)
	if file == null:
		push_error("无法写入 Godot 往返结果")
		failures += 1
	else:
		file.store_string(JSON.stringify(result, "  "))
