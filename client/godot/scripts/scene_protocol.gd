extends RefCounted
class_name SceneProtocol

const MAX_FRAME := 262144
const MAX_FIELDS := 8192
# 客户端上限与服务端最大出生格数一致；每名玩家最多四枚未爆炸炸弹。
const MAX_PLAYERS := 192
const MAX_BOMBS := 768
# 爆炸短暂显示期允许覆盖所有玩家同时到期的炸弹，避免恶意重复字段耗尽内存。
const MAX_EXPLOSIONS := 768
const MAX_LEADERBOARD_ENTRIES := 10
# 完整局部视图最多含 3×3 个区块；单个区块为 16×16 格。
const MAX_AOI_CHUNKS := 9
const MAX_MAP_WIDTH := 512 * 64
const MAX_MAP_HEIGHT := 512 * 64

static func decode_hex(value: String) -> PackedByteArray:
	return value.hex_decode()

static func encode_u64(value: String) -> PackedByteArray:
	var n := value.strip_edges()
	if n.is_empty() or n.length() > 20 or (n.length() > 1 and n.begins_with("0")):
		push_error("u64 必须使用无符号十进制字符串")
		return PackedByteArray()
	for i in range(n.length()):
		var digit := n.unicode_at(i)
		if digit < 48 or digit > 57:
			push_error("u64 必须使用无符号十进制字符串")
			return PackedByteArray()
	if n.length() == 20 and n > "18446744073709551615":
		push_error("u64 超出 uint64 范围")
		return PackedByteArray()
	var out := PackedByteArray()
	while _decimal_gte_128(n):
		var step := _decimal_divmod(n, 128)
		out.append(step[1] | 0x80)
		n = step[0]
	out.append(int(n))
	return out

static func encode_i64(value: String) -> PackedByteArray:
	var raw := value.strip_edges()
	if raw.is_empty(): return PackedByteArray()
	if raw.begins_with("-"):
		var magnitude := raw.substr(1)
		if magnitude.is_empty() or magnitude == "0" or magnitude.length() > 19 or (magnitude.length() == 19 and magnitude > "9223372036854775808"): return PackedByteArray()
		for i in range(magnitude.length()):
			if magnitude.unicode_at(i) < 48 or magnitude.unicode_at(i) > 57: return PackedByteArray()
		return encode_u64(_decimal_subtract_strings("18446744073709551616", magnitude))
	if raw.length() > 19 or (raw.length() == 19 and raw > "9223372036854775807"): return PackedByteArray()
	return encode_u64(raw)

static func decode_i64(data: PackedByteArray, offset: int) -> Dictionary:
	var decoded := decode_u64(data, offset)
	if not decoded.ok: return decoded
	var value: String = decoded.value
	if value.length() > 19 or (value.length() == 19 and value > "9223372036854775807"):
		value = "-" + _decimal_subtract_strings("18446744073709551616", value)
	return {"ok": true, "value": value, "next": decoded.next}

static func decode_u64(data: PackedByteArray, offset: int) -> Dictionary:
	var decimal := "0"
	var place := "1"
	for i in range(10):
		if offset + i >= data.size(): return {"ok": false, "error": "u64 截断"}
		var b: int = data[offset + i]
		if i == 9 and b > 1: return {"ok": false, "error": "u64 溢出"}
		decimal = _decimal_add_strings(decimal, _decimal_multiply(place, b & 0x7f))
		if b < 0x80: return {"ok": true, "value": decimal, "next": offset + i + 1}
		place = _decimal_multiply(place, 128)
	return {"ok": false, "error": "u64 varint 过长"}

static func encode_varint(value: int) -> PackedByteArray:
	var out := PackedByteArray()
	var n := value
	while n >= 128:
		out.append((n & 0x7f) | 0x80)
		n >>= 7
	out.append(n)
	return out

static func _tag(field: int, wire: int) -> PackedByteArray:
	return encode_varint((field << 3) | wire)

static func _bytes_field(field: int, value: PackedByteArray) -> PackedByteArray:
	var out := _tag(field, 2)
	out.append_array(encode_varint(value.size()))
	out.append_array(value)
	return out

static func _string_field(field: int, value: String) -> PackedByteArray:
	return _bytes_field(field, value.to_utf8_buffer())

static func _int_field(field: int, value: int) -> PackedByteArray:
	var out := _tag(field, 0)
	out.append_array(encode_varint(value))
	return out

static func _u64_field(field: int, value: String) -> PackedByteArray:
	var out := _tag(field, 0)
	out.append_array(encode_u64(value))
	return out

static func _i64_field(field: int, value: String) -> PackedByteArray:
	var out := _tag(field, 0)
	out.append_array(encode_i64(value))
	return out

static func encode_envelope(envelope: Dictionary) -> PackedByteArray:
	var out := PackedByteArray()
	if int(envelope.get("protocol_version", 0)) != 0: out.append_array(_int_field(1, int(envelope.protocol_version)))
	if int(envelope.get("command", 0)) != 0: out.append_array(_int_field(2, int(envelope.command)))
	var id: String = str(envelope.get("request_id", "0"))
	if id != "0": out.append_array(_u64_field(3, id))
	if int(envelope.get("kind", 0)) != 0: out.append_array(_int_field(4, int(envelope.kind)))
	if int(envelope.get("code", 0)) != 0: out.append_array(_int_field(5, int(envelope.code)))
	var body: PackedByteArray = envelope.get("body", PackedByteArray())
	if not body.is_empty(): out.append_array(_bytes_field(6, body))
	if not str(envelope.get("message", "")).is_empty(): out.append_array(_string_field(7, envelope.message))
	if envelope.has("_unknown"): out.append_array(envelope._unknown)
	return out

static func encode_login(ticket: String) -> PackedByteArray:
	return _string_field(1, ticket) + _int_field(2, 1)

static func encode_enter_request(sequence: String, room_id: String = "") -> PackedByteArray:
	# 空 ID 保持旧单实例兼容；客户端不得在此请求携带内部地址或凭据。
	var body := _u64_field(1, sequence)
	if not room_id.is_empty(): body.append_array(_string_field(2, room_id))
	return body

static func decode_scene_rooms_response(data: PackedByteArray) -> Dictionary:
	# 房间列表仅接受公开展示字段，限制条数并拒绝空 ID 或无效子消息。
	var parsed := _decode_message(data, {1: []}, {1: 2}, [], {1: 128})
	if not parsed.ok: return {}
	var rooms: Array[Dictionary] = []
	for raw in parsed.value[1]:
		var room := _decode_message(raw, {1: "", 2: "", 3: 0}, {1: 2, 2: 2, 3: 0}, [1, 2])
		if not room.ok or str(room.value[1]).is_empty() or int(room.value[3]) < 0: return {}
		rooms.append({"room_id": room.value[1], "name": room.value[2], "member_count": room.value[3]})
	return {"rooms": rooms}

static func encode_move_request(membership: String, sequence: String, dx: int, dy: int) -> PackedByteArray:
	return _string_field(1, membership) + _u64_field(2, sequence) + _int_field(3, (dx << 1) ^ (dx >> 31)) + _int_field(4, (dy << 1) ^ (dy >> 31))

static func encode_membership_request(membership: String) -> PackedByteArray:
	return _string_field(1, membership)

static func encode_heartbeat_request(membership: String, last_applied_seq: String = "0") -> PackedByteArray:
	var out := encode_membership_request(membership)
	if last_applied_seq != "0": out.append_array(_u64_field(2, last_applied_seq))
	return out

static func encode_leave_request(membership: String) -> PackedByteArray:
	return encode_membership_request(membership)

static func encode_snapshot_request(membership: String) -> PackedByteArray:
	return encode_membership_request(membership)

# ScenePlaceBomb 使用独立的 uint64 序号，避免移动输入吞掉放弹重试序号。
static func encode_place_bomb_request(membership: String, sequence: String) -> PackedByteArray:
	return _string_field(1, membership) + _u64_field(2, sequence)

static func decode_place_bomb_request(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: "", 2: "0"}, {1: 2, 2: 0}, [2])
	return {"membership": parsed.value[1], "input_sequence": parsed.value[2]} if parsed.ok else {}

static func decode_place_bomb_response(data: PackedByteArray) -> Dictionary:
	return _decode_bool_response(data, "accepted")

# 榜单始终限制为协议约定的前十名，减少未可信重复记录造成的资源占用。
static func encode_leaderboard_response(entries: Array) -> PackedByteArray:
	var out := PackedByteArray()
	for entry in entries.slice(0, 10):
		var record := _i64_field(1, str(entry.get("player_id", "0")))
		if int(entry.get("wins", 0)) != 0: record.append_array(_int_field(2, int(entry.wins)))
		out.append_array(_bytes_field(1, record))
	return out

static func decode_leaderboard_response(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: []}, {1: 2}, [], {1: MAX_LEADERBOARD_ENTRIES})
	if not parsed.ok: return {}
	var entries: Array = []
	for raw in parsed.value[1]:
		var entry := _decode_message(raw, {1: "0", 2: 0}, {1: 0, 2: 0}, [], {}, [1])
		if not entry.ok: return {}
		entries.append({"player_id": entry.value[1], "wins": entry.value[2]})
	return {"entries": entries}

# 按最终 scene.proto 手动解码战斗子消息；任何子消息结构错误都会拒绝整份快照。
static func decode_scene_snapshot(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: "", 2: 0, 3: 0, 4: "0", 5: 0, 6: 0, 7: 0.0, 8: [], 9: PackedByteArray(), 10: [], 11: [], 12: 0, 13: PackedByteArray(), 14: "", 15: [], 16: "0", 17: []}, {1: 2, 2: 0, 3: 0, 4: 0, 5: 0, 6: 0, 7: 5, 8: 2, 9: 2, 10: 2, 11: 2, 12: 0, 13: 2, 14: 2, 15: 2, 16: 0, 17: 2}, [4, 16], {8: MAX_PLAYERS, 10: MAX_BOMBS, 11: MAX_EXPLOSIONS, 15: MAX_AOI_CHUNKS, 17: MAX_AOI_CHUNKS})
	if not parsed.ok: return {}
	var source: Dictionary = parsed.value
	var players: Array = []
	for raw in source[8]:
		var player := _decode_message(raw, {1: "0", 2: "0", 3: 0.0, 4: 0.0, 5: 0, 6: false}, {1: 0, 2: 0, 3: 5, 4: 5, 5: 0, 6: 0}, [2], {}, [1])
		if not player.ok or players.size() >= MAX_PLAYERS: return {}
		players.append({"player_id": player.value[1], "generation": player.value[2], "x": player.value[3], "y": player.value[4], "hp": player.value[5], "participating": player.value[6]})
	var rules := {}
	if not source[9].is_empty():
		var value := _decode_message(source[9], {1: "", 2: 0, 3: 0, 4: 0, 5: 0, 6: 0}, {1: 2, 2: 0, 3: 0, 4: 0, 5: 0, 6: 0})
		if not value.ok: return {}
		rules = {"config_version": value.value[1], "fuse_ms": value.value[2], "max_bombs": value.value[3], "damage": value.value[4], "initial_hp": value.value[5], "blast_range": value.value[6]}
	var bombs: Array = []
	for raw_bomb in source[10]:
		var bomb := _decode_message(raw_bomb, {1: "", 2: "0", 3: 0.0, 4: 0.0, 5: "0"}, {1: 2, 2: 0, 3: 5, 4: 5, 5: 0}, [5], {}, [2])
		if not bomb.ok: return {}
		bombs.append({"bomb_id": bomb.value[1], "owner_id": bomb.value[2], "x": bomb.value[3], "y": bomb.value[4], "explode_at_unix_ms": bomb.value[5]})
	var explosions: Array = []
	for raw_explosion in source[11]:
		var explosion := _decode_message(raw_explosion, {1: "", 2: 0.0, 3: 0.0, 4: "0"}, {1: 2, 2: 5, 3: 5, 4: 0}, [4])
		if not explosion.ok: return {}
		explosions.append({"bomb_id": explosion.value[1], "x": explosion.value[2], "y": explosion.value[3], "expires_at_unix_ms": explosion.value[4]})
	var result := {}
	if not source[13].is_empty():
		var value := _decode_message(source[13], {1: "", 2: "0", 3: false}, {1: 2, 2: 0, 3: 0}, [], {}, [2])
		if not value.ok: return {}
		result = {"battle_id": value.value[1], "winner_id": value.value[2], "draw": value.value[3]}
	var map_chunks: Array = []
	for raw_chunk in source[15]:
		var chunk := _decode_map_chunk(raw_chunk)
		if chunk.is_empty(): return {}
		map_chunks.append(chunk)
	var blast_chunks: Array = []
	for raw_blast in source[17]:
		var chunk := _decode_blast_chunk(raw_blast)
		if chunk.is_empty(): return {}
		blast_chunks.append(chunk)
	if source[5] < 0 or source[6] < 0 or source[5] > MAX_MAP_WIDTH or source[6] > MAX_MAP_HEIGHT: return {}
	return {"instance_id": source[1], "realm_id": source[2], "scene_id": source[3], "version": source[4], "map_width": source[5], "map_height": source[6], "move_speed": source[7], "players": players, "rules": rules, "bombs": bombs, "explosions": explosions, "phase": source[12], "result": result, "battle_id": source[14], "map_chunks": map_chunks, "stream_seq": source[16], "blast_chunks": blast_chunks, "_unknown": source._unknown}

# decode_scene_patch 将 ScenePatch 转成仅含绝对值的字典，并把每一类可重复负载限制在 3×3 AOI 内。
static func decode_scene_patch(data: PackedByteArray) -> Dictionary:
	if data.size() > MAX_FRAME: return {}
	var parsed := _decode_message(data, {1: "", 2: "0", 3: "0", 4: [], 5: [], 6: [], 7: [], 8: [], 9: [], 10: [], 11: [], 12: [], 13: PackedByteArray()}, {1: 2, 2: 0, 3: 0, 4: 2, 5: 2, 6: 2, 7: 2, 8: 2, 9: 0, 10: 2, 11: 2, 12: 2, 13: 2}, [2, 3], {4: MAX_AOI_CHUNKS, 5: MAX_AOI_CHUNKS, 6: MAX_AOI_CHUNKS * 256, 7: MAX_PLAYERS, 8: MAX_PLAYERS, 9: MAX_PLAYERS, 10: MAX_BOMBS, 11: MAX_BOMBS, 12: MAX_AOI_CHUNKS, 13: 1}, [9])
	if not parsed.ok: return {}
	var v: Dictionary = parsed.value
	var chunks_entered: Array = []
	for raw in v[4]:
		var chunk := _decode_map_chunk(raw)
		if chunk.is_empty(): return {}
		chunks_entered.append(chunk)
	var chunks_left: Array = []
	for raw in v[5]:
		var ref := _decode_message(raw, {1: 0, 2: 0}, {1: 0, 2: 0})
		if not ref.ok: return {}
		chunks_left.append({"x": ref.value[1], "y": ref.value[2]})
	var tile_changes: Array = []
	for raw in v[6]:
		var tile := _decode_message(raw, {1: 0, 2: 0, 3: 0, 4: "0"}, {1: 0, 2: 0, 3: 0, 4: 0}, [4])
		if not tile.ok or tile.value[3] > 2: return {}
		tile_changes.append({"x": tile.value[1], "y": tile.value[2], "tile": tile.value[3], "revision": tile.value[4]})
	var players_entered: Array = []
	for raw in v[7]:
		var player := _decode_player(raw)
		if player.is_empty(): return {}
		players_entered.append(player)
	var players_changed: Array = []
	for raw in v[8]:
		var player := _decode_player_change(raw)
		if player.is_empty(): return {}
		players_changed.append(player)
	var players_left: Array = []
	for id in v[9]: players_left.append(str(id))
	var bombs_entered: Array = []
	for raw in v[10]:
		var bomb := _decode_bomb(raw)
		if bomb.is_empty(): return {}
		bombs_entered.append(bomb)
	var blast_chunks: Array = []
	for raw in v[12]:
		var chunk := _decode_blast_chunk(raw)
		if chunk.is_empty(): return {}
		blast_chunks.append(chunk)
	var bombs_left: Array[String] = []
	for raw_id in v[11]:
		var bomb_id: String = raw_id.get_string_from_utf8()
		if bomb_id.is_empty() or bomb_id.to_utf8_buffer() != raw_id: return {}
		bombs_left.append(bomb_id)
	var battle := {}
	if not v[13].is_empty():
		var value := _decode_battle_state(v[13])
		if value.is_empty(): return {}
		battle = value
	return {"instance_id": v[1], "base_seq": v[2], "stream_seq": v[3], "chunks_entered": chunks_entered, "chunks_left": chunks_left, "tile_changes": tile_changes, "players_entered": players_entered, "players_changed": players_changed, "players_left": players_left, "bombs_entered": bombs_entered, "bombs_left": bombs_left, "blast_chunks_changed": blast_chunks, "battle": battle, "_unknown": v._unknown}

static func _decode_map_chunk(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: 0, 2: 0, 3: 0, 4: 0, 5: "0", 6: PackedByteArray()}, {1: 0, 2: 0, 3: 0, 4: 0, 5: 0, 6: 2}, [5])
	if not parsed.ok: return {}
	var v: Dictionary = parsed.value
	if v[3] < 1 or v[4] < 1 or v[3] > 16 or v[4] > 16 or v[6].size() != v[3] * v[4]: return {}
	for tile in v[6]:
		if tile > 2: return {}
	return {"x": v[1], "y": v[2], "width": v[3], "height": v[4], "revision": v[5], "tiles": v[6]}

static func _decode_blast_chunk(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: 0, 2: 0, 3: 0, 4: 0, 5: PackedByteArray()}, {1: 0, 2: 0, 3: 0, 4: 0, 5: 2})
	if not parsed.ok: return {}
	var v: Dictionary = parsed.value
	if v[3] < 1 or v[4] < 1 or v[3] > 16 or v[4] > 16 or v[5].size() != v[3] * v[4] * 8: return {}
	var expires: Array[String] = []
	for offset in range(0, v[5].size(), 8):
		var raw: PackedByteArray = v[5].slice(offset, offset + 8)
		expires.append(_decode_little_u64(raw))
	return {"x": v[1], "y": v[2], "width": v[3], "height": v[4], "expires_at_unix_ms": expires}

static func _decode_player(data: PackedByteArray) -> Dictionary:
	var p := _decode_message(data, {1: "0", 2: "0", 3: 0.0, 4: 0.0, 5: 0, 6: false}, {1: 0, 2: 0, 3: 5, 4: 5, 5: 0, 6: 0}, [2], {}, [1])
	if not p.ok: return {}
	return {"player_id": p.value[1], "generation": p.value[2], "x": p.value[3], "y": p.value[4], "hp": p.value[5], "participating": p.value[6]}

static func _decode_player_change(data: PackedByteArray) -> Dictionary:
	var p := _decode_message(data, {1: "0", 2: 0.0, 3: 0.0, 4: 0, 5: false}, {1: 0, 2: 5, 3: 5, 4: 0, 5: 0}, [1])
	if not p.ok: return {}
	var present: Array = p.value.get("_present", [])
	return {"player_id": p.value[1], "x": p.value[2], "y": p.value[3], "hp": p.value[4], "participating": p.value[5], "_present": present}

static func _decode_bomb(data: PackedByteArray) -> Dictionary:
	var b := _decode_message(data, {1: "", 2: "0", 3: 0.0, 4: 0.0, 5: "0"}, {1: 2, 2: 0, 3: 5, 4: 5, 5: 0}, [5], {}, [2])
	if not b.ok: return {}
	return {"bomb_id": b.value[1], "owner_id": b.value[2], "x": b.value[3], "y": b.value[4], "explode_at_unix_ms": b.value[5]}

static func _decode_battle_state(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: 0, 2: PackedByteArray(), 3: PackedByteArray(), 4: ""}, {1: 0, 2: 2, 3: 2, 4: 2})
	if not parsed.ok: return {}
	var value: Dictionary = parsed.value
	var out := {"phase": value[1], "rules": {}, "result": {}, "battle_id": value[4]}
	if not value[2].is_empty():
		var rules := _decode_message(value[2], {1: "", 2: 0, 3: 0, 4: 0, 5: 0, 6: 0}, {1: 2, 2: 0, 3: 0, 4: 0, 5: 0, 6: 0})
		if not rules.ok: return {}
		out.rules = {"config_version": rules.value[1], "fuse_ms": rules.value[2], "max_bombs": rules.value[3], "damage": rules.value[4], "initial_hp": rules.value[5], "blast_range": rules.value[6]}
	if not value[3].is_empty():
		var result := _decode_message(value[3], {1: "", 2: "0", 3: false}, {1: 2, 2: 0, 3: 0}, [], {}, [2])
		if not result.ok: return {}
		out.result = {"battle_id": result.value[1], "winner_id": result.value[2], "draw": result.value[3]}
	return out

static func decode_enter_response(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: "", 2: PackedByteArray()}, {1: 2, 2: 2})
	if not parsed.ok: return {}
	var snapshot := decode_scene_snapshot(parsed.value[2])
	if snapshot.is_empty() or str(parsed.value[1]).is_empty(): return {}
	return {"membership": parsed.value[1], "snapshot": snapshot}

static func decode_push(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: "", 2: PackedByteArray()}, {1: 2, 2: 2})
	if not parsed.ok: return {}
	var snapshot := decode_scene_snapshot(parsed.value[2])
	if snapshot.is_empty(): return {}
	return {"membership": parsed.value[1], "snapshot": snapshot}

static func decode_patch_push(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: "", 2: PackedByteArray()}, {1: 2, 2: 2})
	if not parsed.ok or str(parsed.value[1]).is_empty(): return {}
	var patch := decode_scene_patch(parsed.value[2])
	if patch.is_empty(): return {}
	return {"membership": parsed.value[1], "patch": patch}

static func decode_login_response(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: 0, 2: "0", 3: "0", 4: false}, {1: 0, 2: 0, 3: 0, 4: 0}, [3], {}, [2])
	if not parsed.ok: return {}
	return {"realm_id": parsed.value[1], "player_id": parsed.value[2], "session_generation": parsed.value[3], "push_enabled": bool(parsed.value[4])}

static func decode_snapshot_response(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: PackedByteArray()}, {1: 2})
	if not parsed.ok: return {}
	var snapshot := decode_scene_snapshot(parsed.value[1])
	return {"snapshot": snapshot} if not snapshot.is_empty() else {}

static func decode_move_request(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: "", 2: "0", 3: 0, 4: 0}, {1: 2, 2: 0, 3: 0, 4: 0}, [2])
	if not parsed.ok: return {}
	return {"membership": parsed.value[1], "input_sequence": parsed.value[2], "direction_x": (int(parsed.value[3]) >> 1) ^ -(int(parsed.value[3]) & 1), "direction_y": (int(parsed.value[4]) >> 1) ^ -(int(parsed.value[4]) & 1)}

static func decode_heartbeat_response(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: false, 2: "0"}, {1: 0, 2: 0}, [2])
	return {"accepted": bool(parsed.value[1]), "latest_seq": parsed.value[2]} if parsed.ok else {}

static func decode_heartbeat_request(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: "", 2: "0"}, {1: 2, 2: 0}, [2])
	return {"membership": parsed.value[1], "last_applied_seq": parsed.value[2]} if parsed.ok else {}

static func decode_move_response(data: PackedByteArray) -> Dictionary:
	return _decode_bool_response(data, "accepted")

static func decode_leave_response(data: PackedByteArray) -> Dictionary:
	return _decode_bool_response(data, "left")

static func _decode_bool_response(data: PackedByteArray, field_name: String) -> Dictionary:
	var parsed := _decode_message(data, {1: false}, {1: 0})
	return {field_name: bool(parsed.value[1])} if parsed.ok else {}

static func encode_scene_snapshot(snapshot: Dictionary) -> PackedByteArray:
	var out := PackedByteArray()
	if str(snapshot.get("instance_id", "")) != "": out.append_array(_string_field(1, str(snapshot.instance_id)))
	if int(snapshot.get("realm_id", 0)) != 0: out.append_array(_int_field(2, int(snapshot.realm_id)))
	if int(snapshot.get("scene_id", 0)) != 0: out.append_array(_int_field(3, int(snapshot.scene_id)))
	if str(snapshot.get("version", "0")) != "0": out.append_array(_u64_field(4, str(snapshot.version)))
	if int(snapshot.get("map_width", 0)) != 0: out.append_array(_int_field(5, int(snapshot.map_width)))
	if int(snapshot.get("map_height", 0)) != 0: out.append_array(_int_field(6, int(snapshot.map_height)))
	if float(snapshot.get("move_speed", 0.0)) != 0.0: out.append_array(_float_field(7, float(snapshot.move_speed)))
	for player in snapshot.get("players", []):
		var player_bytes := PackedByteArray()
		if str(player.get("player_id", "0")) != "0": player_bytes.append_array(_i64_field(1, str(player.player_id)))
		if str(player.get("generation", "0")) != "0": player_bytes.append_array(_u64_field(2, str(player.generation)))
		if float(player.get("x", 0.0)) != 0.0: player_bytes.append_array(_float_field(3, float(player.x)))
		if float(player.get("y", 0.0)) != 0.0: player_bytes.append_array(_float_field(4, float(player.y)))
		if int(player.get("hp", 0)) != 0: player_bytes.append_array(_int_field(5, int(player.hp)))
		if bool(player.get("participating", false)): player_bytes.append_array(_int_field(6, 1))
		out.append_array(_bytes_field(8, player_bytes))
	if snapshot.has("rules") and not snapshot.rules.is_empty():
		var rules: Dictionary = snapshot.rules
		var rules_bytes := PackedByteArray()
		if str(rules.get("config_version", "")) != "": rules_bytes.append_array(_string_field(1, str(rules.config_version)))
		for field in [["fuse_ms", 2], ["max_bombs", 3], ["damage", 4], ["initial_hp", 5], ["blast_range", 6]]:
			if int(rules.get(field[0], 0)) != 0: rules_bytes.append_array(_int_field(field[1], int(rules[field[0]])))
		out.append_array(_bytes_field(9, rules_bytes))
	for bomb in snapshot.get("bombs", []):
		var value := _string_field(1, str(bomb.get("bomb_id", "")))
		value.append_array(_i64_field(2, str(bomb.get("owner_id", "0"))))
		value.append_array(_float_field(3, float(bomb.get("x", 0.0))))
		value.append_array(_float_field(4, float(bomb.get("y", 0.0))))
		value.append_array(_u64_field(5, str(bomb.get("explode_at_unix_ms", "0"))))
		out.append_array(_bytes_field(10, value))
	for explosion in snapshot.get("explosions", []):
		var value := _string_field(1, str(explosion.get("bomb_id", "")))
		value.append_array(_float_field(2, float(explosion.get("x", 0.0))))
		value.append_array(_float_field(3, float(explosion.get("y", 0.0))))
		value.append_array(_u64_field(4, str(explosion.get("expires_at_unix_ms", "0"))))
		out.append_array(_bytes_field(11, value))
	if int(snapshot.get("phase", 0)) != 0: out.append_array(_int_field(12, int(snapshot.phase)))
	if snapshot.has("result") and not snapshot.result.is_empty():
		var result: Dictionary = snapshot.result
		var value := _string_field(1, str(result.get("battle_id", "")))
		if str(result.get("winner_id", "0")) != "0": value.append_array(_i64_field(2, str(result.winner_id)))
		if bool(result.get("draw", false)): value.append_array(_int_field(3, 1))
		out.append_array(_bytes_field(13, value))
	if str(snapshot.get("battle_id", "")) != "": out.append_array(_string_field(14, str(snapshot.battle_id)))
	for chunk in snapshot.get("map_chunks", []): out.append_array(_bytes_field(15, _encode_map_chunk(chunk)))
	if str(snapshot.get("stream_seq", "0")) != "0": out.append_array(_u64_field(16, str(snapshot.stream_seq)))
	for chunk in snapshot.get("blast_chunks", []): out.append_array(_bytes_field(17, _encode_blast_chunk(chunk)))
	if snapshot.has("_unknown"): out.append_array(snapshot._unknown)
	return out

# encode_scene_patch 与 Go fixture 共用稳定字段编号，optional 零值字段按 presence 原样保留。
static func encode_scene_patch(patch: Dictionary) -> PackedByteArray:
	var out := PackedByteArray()
	if str(patch.get("instance_id", "")) != "": out.append_array(_string_field(1, str(patch.instance_id)))
	if str(patch.get("base_seq", "0")) != "0": out.append_array(_u64_field(2, str(patch.base_seq)))
	if str(patch.get("stream_seq", "0")) != "0": out.append_array(_u64_field(3, str(patch.stream_seq)))
	for chunk in patch.get("chunks_entered", []): out.append_array(_bytes_field(4, _encode_map_chunk(chunk)))
	for chunk in patch.get("chunks_left", []): out.append_array(_bytes_field(5, _int_field(1, int(chunk.get("x", 0))) + _int_field(2, int(chunk.get("y", 0)))))
	for tile in patch.get("tile_changes", []):
		var value := _int_field(1, int(tile.get("x", 0))) + _int_field(2, int(tile.get("y", 0))) + _int_field(3, int(tile.get("tile", 0)))
		if str(tile.get("revision", "0")) != "0": value.append_array(_u64_field(4, str(tile.revision)))
		out.append_array(_bytes_field(6, value))
	for player in patch.get("players_entered", []): out.append_array(_bytes_field(7, _encode_player(player)))
	for player in patch.get("players_changed", []):
		var value := _i64_field(1, str(player.get("player_id", "0")))
		var present: Array = player.get("_present", [])
		if present.has(2) or (present.is_empty() and player.has("x")): value.append_array(_float_field(2, float(player.get("x", 0.0))))
		if present.has(3) or (present.is_empty() and player.has("y")): value.append_array(_float_field(3, float(player.get("y", 0.0))))
		if present.has(4) or (present.is_empty() and player.has("hp")): value.append_array(_int_field(4, int(player.get("hp", 0))))
		if present.has(5) or (present.is_empty() and player.has("participating")): value.append_array(_int_field(5, 1 if bool(player.get("participating", false)) else 0))
		out.append_array(_bytes_field(8, value))
	var player_ids := PackedByteArray()
	for id in patch.get("players_left", []): player_ids.append_array(encode_i64(str(id)))
	if not player_ids.is_empty(): out.append_array(_bytes_field(9, player_ids))
	for bomb in patch.get("bombs_entered", []): out.append_array(_bytes_field(10, _encode_bomb(bomb)))
	for id in patch.get("bombs_left", []): out.append_array(_string_field(11, str(id)))
	for chunk in patch.get("blast_chunks_changed", []): out.append_array(_bytes_field(12, _encode_blast_chunk(chunk)))
	if patch.has("battle") and not patch.battle.is_empty(): out.append_array(_bytes_field(13, _encode_battle_state(patch.battle)))
	if patch.has("_unknown"): out.append_array(patch._unknown)
	return out

static func _encode_map_chunk(chunk: Dictionary) -> PackedByteArray:
	var out := PackedByteArray()
	for key in [["x", 1], ["y", 2], ["width", 3], ["height", 4]]:
		if int(chunk.get(key[0], 0)) != 0: out.append_array(_int_field(key[1], int(chunk[key[0]])))
	if str(chunk.get("revision", "0")) != "0": out.append_array(_u64_field(5, str(chunk.revision)))
	var tiles: PackedByteArray = chunk.get("tiles", PackedByteArray())
	if not tiles.is_empty(): out.append_array(_bytes_field(6, tiles))
	return out

static func _encode_blast_chunk(chunk: Dictionary) -> PackedByteArray:
	var out := PackedByteArray()
	for key in [["x", 1], ["y", 2], ["width", 3], ["height", 4]]:
		if int(chunk.get(key[0], 0)) != 0: out.append_array(_int_field(key[1], int(chunk[key[0]])))
	var times: PackedByteArray = chunk.get("expires_at_unix_ms_le", PackedByteArray())
	if times.is_empty() and chunk.has("expires_at_unix_ms"):
		times = PackedByteArray()
		for item in chunk.expires_at_unix_ms:
			times.append_array(_encode_little_u64(str(item)))
	if not times.is_empty(): out.append_array(_bytes_field(5, times))
	return out

static func _encode_player(player: Dictionary) -> PackedByteArray:
	var out := PackedByteArray()
	if str(player.get("player_id", "0")) != "0": out.append_array(_i64_field(1, str(player.player_id)))
	if str(player.get("generation", "0")) != "0": out.append_array(_u64_field(2, str(player.generation)))
	if float(player.get("x", 0.0)) != 0.0: out.append_array(_float_field(3, float(player.x)))
	if float(player.get("y", 0.0)) != 0.0: out.append_array(_float_field(4, float(player.y)))
	if int(player.get("hp", 0)) != 0: out.append_array(_int_field(5, int(player.hp)))
	if bool(player.get("participating", false)): out.append_array(_int_field(6, 1))
	return out

static func _encode_bomb(bomb: Dictionary) -> PackedByteArray:
	return _string_field(1, str(bomb.get("bomb_id", ""))) + _i64_field(2, str(bomb.get("owner_id", "0"))) + _float_field(3, float(bomb.get("x", 0.0))) + _float_field(4, float(bomb.get("y", 0.0))) + _u64_field(5, str(bomb.get("explode_at_unix_ms", "0")))

static func _encode_battle_state(battle: Dictionary) -> PackedByteArray:
	var out := PackedByteArray()
	if int(battle.get("phase", 0)) != 0: out.append_array(_int_field(1, int(battle.phase)))
	if battle.has("rules") and not battle.rules.is_empty():
		var rules: Dictionary = battle.rules
		var value := PackedByteArray()
		if str(rules.get("config_version", "")) != "": value.append_array(_string_field(1, str(rules.config_version)))
		for item in [["fuse_ms", 2], ["max_bombs", 3], ["damage", 4], ["initial_hp", 5], ["blast_range", 6]]:
			if int(rules.get(item[0], 0)) != 0: value.append_array(_int_field(item[1], int(rules[item[0]])))
		out.append_array(_bytes_field(2, value))
	if battle.has("result") and not battle.result.is_empty():
		var result: Dictionary = battle.result
		var value := _string_field(1, str(result.get("battle_id", "")))
		if str(result.get("winner_id", "0")) != "0": value.append_array(_i64_field(2, str(result.winner_id)))
		if bool(result.get("draw", false)): value.append_array(_int_field(3, 1))
		out.append_array(_bytes_field(3, value))
	if str(battle.get("battle_id", "")) != "": out.append_array(_string_field(4, str(battle.battle_id)))
	return out

static func _float_field(field: int, value: float) -> PackedByteArray:
	var bytes := PackedByteArray()
	bytes.resize(4)
	bytes.encode_float(0, value)
	var out := _tag(field, 5)
	out.append_array(bytes)
	return out

static func decode_tcp_frames(buffer: PackedByteArray) -> Dictionary:
	var frames: Array = []
	var pos := 0
	while buffer.size() - pos >= 4:
		var length := (buffer[pos] << 24) | (buffer[pos + 1] << 16) | (buffer[pos + 2] << 8) | buffer[pos + 3]
		if length <= 0 or length > MAX_FRAME: return {"ok": false, "frames": [], "buffer": PackedByteArray()}
		if buffer.size() - pos < 4 + length: break
		frames.append(buffer.slice(pos + 4, pos + 4 + length))
		pos += 4 + length
	return {"ok": true, "frames": frames, "buffer": buffer.slice(pos)}

static func decode_envelope(data: PackedByteArray) -> Dictionary:
	var parsed := _decode_message(data, {1: 0, 2: 0, 3: "0", 4: 0, 5: 0, 6: PackedByteArray(), 7: ""}, {1: 0, 2: 0, 3: 0, 4: 0, 5: 0, 6: 2, 7: 2}, [3])
	if not parsed.ok: return {}
	var d: Dictionary = parsed.value
	return {"protocol_version": d[1], "command": d[2], "request_id": d[3], "kind": d[4], "code": d[5], "body": d[6], "message": d[7], "_unknown": d._unknown}

static func try_decode_envelope(data: PackedByteArray) -> Dictionary:
	var d := decode_envelope(data)
	return {"ok": not d.is_empty(), "value": d}

static func _decode_message(data: PackedByteArray, defaults: Dictionary, wires: Dictionary, u64_fields: Array = [], repeated_limits: Dictionary = {}, i64_fields: Array = []) -> Dictionary:
	if data.size() > MAX_FRAME: return {"ok": false, "error": "消息超长"}
	var values := defaults.duplicate(true)
	var unknown := PackedByteArray()
	var present: Array[int] = []
	var pos := 0
	var fields := 0
	while pos < data.size():
		fields += 1
		if fields > MAX_FIELDS: return {"ok": false, "error": "字段数量超限"}
		var start := pos
		var key := _read_varint(data, pos)
		if not key.ok or key.value == 0: return {"ok": false, "error": "字段标签错误"}
		pos = key.next
		var field: int = int(key.value) >> 3
		var wire: int = int(key.value) & 7
		if defaults.has(field):
			var packed_scalar := typeof(defaults[field]) == TYPE_ARRAY and int(wires[field]) == 0 and wire == 2
			if int(wires[field]) != wire and not packed_scalar: return {"ok": false, "error": "字段 wire 类型错误"}
			if not present.has(field): present.append(field)
			if wire == 0:
				var v: Dictionary = decode_i64(data, pos) if i64_fields.has(field) else (decode_u64(data, pos) if u64_fields.has(field) else _read_varint(data, pos))
				if not v.ok: return v
				if typeof(defaults[field]) == TYPE_ARRAY:
					if values[field].size() >= int(repeated_limits.get(field, MAX_PLAYERS)): return {"ok": false, "error": "重复字段数量超限"}
					values[field].append(str(v.value) if u64_fields.has(field) or i64_fields.has(field) else v.value)
				else:
					values[field] = str(v.value) if u64_fields.has(field) or i64_fields.has(field) else v.value
				pos = v.next
			elif wire == 2:
				var length := _read_varint(data, pos)
				if not length.ok or int(length.value) > MAX_FRAME: return {"ok": false, "error": "字段长度非法"}
				pos = length.next
				if pos + int(length.value) > data.size(): return {"ok": false, "error": "字段内容截断"}
				var chunk := data.slice(pos, pos + int(length.value))
				if typeof(defaults[field]) == TYPE_ARRAY and packed_scalar:
					var packed_pos := 0
					while packed_pos < chunk.size():
						if values[field].size() >= int(repeated_limits.get(field, MAX_PLAYERS)): return {"ok": false, "error": "重复字段数量超限"}
						var packed_value: Dictionary = decode_i64(chunk, packed_pos) if i64_fields.has(field) else (decode_u64(chunk, packed_pos) if u64_fields.has(field) else _read_varint(chunk, packed_pos))
						if not packed_value.ok: return packed_value
						values[field].append(str(packed_value.value) if u64_fields.has(field) or i64_fields.has(field) else packed_value.value)
						packed_pos = packed_value.next
				elif typeof(defaults[field]) == TYPE_ARRAY:
					var repeated_limit: int = int(repeated_limits.get(field, MAX_PLAYERS))
					if values[field].size() >= repeated_limit: return {"ok": false, "error": "重复字段数量超限"}
					values[field].append(chunk)
				else:
					values[field] = chunk if field == 6 or defaults[field] is PackedByteArray else chunk.get_string_from_utf8()
				pos += int(length.value)
			elif wire == 5:
				if pos + 4 > data.size(): return {"ok": false, "error": "fixed32 截断"}
				values[field] = data.decode_float(pos)
				pos += 4
		else:
			var skip := _skip_field(data, pos, wire)
			if not skip.ok: return skip
			pos = skip.next
			unknown.append_array(data.slice(start, pos))
	return {"ok": true, "value": values.merged({"_unknown": unknown, "_present": present}, true)}

static func _decode_little_u64(data: PackedByteArray) -> String:
	var decimal := "0"
	for i in range(data.size() - 1, -1, -1):
		decimal = _decimal_add_strings(_decimal_multiply(decimal, 256), str(data[i]))
	return decimal

static func _encode_little_u64(value: String) -> PackedByteArray:
	var out := PackedByteArray()
	var current := value
	while _decimal_gte_128(current):
		var step := _decimal_divmod(current, 256)
		out.append(step[1])
		current = step[0]
	if not current.is_empty(): out.append(int(current))
	while out.size() < 8: out.append(0)
	if out.size() > 8: return PackedByteArray()
	return out

static func _read_varint(data: PackedByteArray, offset: int) -> Dictionary:
	var value := 0
	var shift := 0
	for i in range(10):
		if offset + i >= data.size(): return {"ok": false, "error": "varint 截断"}
		var b: int = data[offset + i]
		if i == 9 and b > 0: return {"ok": false, "error": "有符号范围外的 varint"}
		value |= (b & 0x7f) << shift
		if b < 0x80: return {"ok": true, "value": value, "next": offset + i + 1}
		shift += 7
	return {"ok": false, "error": "varint 过长"}

static func _varint_decimal(data: PackedByteArray, offset: int) -> String:
	var decoded := decode_u64(data, offset)
	return decoded.value if decoded.ok else "0"

static func _skip_field(data: PackedByteArray, offset: int, wire: int) -> Dictionary:
	if wire == 0:
		for i in range(10):
			if offset + i >= data.size(): return {"ok": false, "error": "未知 varint 截断"}
			var b: int = data[offset + i]
			if i == 9 and b > 1: return {"ok": false, "error": "未知 varint 溢出"}
			if b < 0x80: return {"ok": true, "next": offset + i + 1}
		return {"ok": false, "error": "未知 varint 过长"}
	if wire == 1 or wire == 5:
		var count := 8 if wire == 1 else 4
		if offset + count > data.size(): return {"ok": false, "error": "未知定长字段截断"}
		return {"ok": true, "next": offset + count}
	if wire == 2:
		var length := _read_varint(data, offset)
		if not length.ok or int(length.value) > MAX_FRAME: return {"ok": false, "error": "未知字段长度错误"}
		var end: int = int(length.next) + int(length.value)
		if end > data.size(): return {"ok": false, "error": "未知字段截断"}
		return {"ok": true, "next": end}
	return {"ok": false, "error": "不支持的 wire 类型"}

static func _decimal_gte_128(value: String) -> bool:
	if value.length() > 3: return true
	return int(value) >= 128

static func _decimal_divmod(value: String, divisor: int) -> Array:
	var quotient := ""
	var carry := 0
	for c in value:
		carry = carry * 10 + int(c)
		var q := carry / divisor
		if not quotient.is_empty() or q > 0: quotient += str(q)
		carry %= divisor
	return [quotient if not quotient.is_empty() else "0", carry]

static func _decimal_add(value: String, addend: int) -> String:
	var n := addend
	var out := ""
	for i in range(value.length() - 1, -1, -1):
		var sum := int(value[i]) + n % 10
		n = int(n / 10) + int(sum / 10)
		out = str(sum % 10) + out
	while n > 0:
		out = str(n % 10) + out
		n = int(n / 10)
	return out

static func _decimal_add_strings(left: String, right: String) -> String:
	var i := left.length() - 1
	var j := right.length() - 1
	var carry := 0
	var out := ""
	while i >= 0 or j >= 0 or carry > 0:
		var digit := carry
		if i >= 0: digit += int(left[i]); i -= 1
		if j >= 0: digit += int(right[j]); j -= 1
		out = str(digit % 10) + out
		carry = int(digit / 10)
	return out

static func _decimal_subtract_strings(left: String, right: String) -> String:
	var i := left.length() - 1
	var j := right.length() - 1
	var borrow := 0
	var out := ""
	while i >= 0:
		var digit := int(left[i]) - borrow - (int(right[j]) if j >= 0 else 0)
		if digit < 0: digit += 10; borrow = 1
		else: borrow = 0
		out = str(digit) + out
		i -= 1
		j -= 1
	while out.length() > 1 and out.begins_with("0"): out = out.substr(1)
	return out

static func _decimal_multiply(value: String, multiplier: int) -> String:
	var carry := 0
	var out := ""
	for i in range(value.length() - 1, -1, -1):
		var product := int(value[i]) * multiplier + carry
		out = str(product % 10) + out
		carry = int(product / 10)
	while carry > 0:
		out = str(carry % 10) + out
		carry = int(carry / 10)
	return out
