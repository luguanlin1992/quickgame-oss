extends Control
class_name SceneView

var snapshot: Dictionary = {}
var positions: Dictionary = {}
var targets: Dictionary = {}
var local_player_id := "0"
var interpolation := 0.0

func apply_snapshot(value: Dictionary) -> void:
	# 新快照只更新插值目标；本地绘制位置不会回写服务器。
	snapshot = value.duplicate(true)
	interpolation = 0.0
	targets.clear()
	for player in value.get("players", []):
		var id := str(player.get("player_id", "0"))
		targets[id] = Vector2(float(player.get("x", 0.0)), float(player.get("y", 0.0)))
		if not positions.has(id): positions[id] = targets[id]
	for id in positions.keys():
		if not targets.has(id): positions.erase(id)
	queue_redraw()

func _process(delta: float) -> void:
	interpolation = minf(interpolation + delta * 10.0, 1.0)
	for id in targets.keys():
		var start: Vector2 = positions.get(id, targets[id])
		positions[id] = start.lerp(targets[id], interpolation)
	queue_redraw()

# camera_center 返回本地玩家当前插值位置，测试和绘制共同使用同一跟随坐标。
func camera_center() -> Vector2:
	if positions.has(local_player_id): return positions[local_player_id]
	return Vector2(float(snapshot.get("map_width", 1024)) / 2.0, float(snapshot.get("map_height", 768)) / 2.0)

func _draw() -> void:
	var center := camera_center()
	var world_view := Vector2(maxf(size.x, 1.0), maxf(size.y, 1.0))
	var scale_factor := minf(world_view.x / 2048.0, world_view.y / 2048.0)
	var origin := world_view / 2.0 - center * scale_factor
	draw_rect(Rect2(Vector2.ZERO, size), Color("18232b"), true)
	var chunks: Dictionary = snapshot.get("chunks", {})
	if chunks.is_empty():
		for chunk in snapshot.get("map_chunks", []): chunks["%d,%d" % [int(chunk.x), int(chunk.y)]] = chunk
	for key in chunks:
		var chunk: Dictionary = chunks[key]
		var width := int(chunk.get("width", 0)); var height := int(chunk.get("height", 0))
		var tiles: PackedByteArray = chunk.get("tiles", PackedByteArray())
		for y in range(height):
			for x in range(width):
				var tile := int(tiles[y * width + x])
				var rect := Rect2(origin + (Vector2(int(chunk.x) * 16 + x, int(chunk.y) * 16 + y) * 64.0 * scale_factor), Vector2.ONE * 64.0 * scale_factor)
				draw_rect(rect, Color("24343a") if tile == 0 else Color("59636a") if tile == 1 else Color("9c6446"), true)
				draw_rect(rect, Color("2a3942"), false, 1.0)
	# 爆炸仅依服务端下发的逐格过期时间显示，客户端不推导伤害范围。
	var now_ms := int(Time.get_unix_time_from_system() * 1000.0)
	var blast_chunks: Dictionary = snapshot.get("blast_chunks", {})
	if blast_chunks.is_empty():
		for chunk in snapshot.get("blast_chunks_changed", []): blast_chunks["%d,%d" % [int(chunk.x), int(chunk.y)]] = chunk
	for key in blast_chunks:
		var blast: Dictionary = blast_chunks[key]
		var bw := int(blast.get("width", 0)); var bh := int(blast.get("height", 0))
		var expires: Array = blast.get("expires_at_unix_ms", [])
		if expires.is_empty() and blast.has("expires_at_unix_ms_le"):
			expires = _decode_expirations(blast.expires_at_unix_ms_le)
		for i in range(mini(expires.size(), bw * bh)):
			if int(expires[i]) <= now_ms: continue
			var point := Vector2(int(blast.x) * 16 + i % bw, int(blast.y) * 16 + floori(float(i) / float(bw))) * 64.0
			draw_rect(Rect2(origin + point * scale_factor, Vector2.ONE * 64.0 * scale_factor), Color(1.0, 0.36, 0.12, 0.72), true)
	var bomb_values: Array = snapshot.get("bombs", [])
	if snapshot.has("bombs_by_id"):
		bomb_values = snapshot.bombs_by_id.values()
	for bomb in bomb_values:
		var center_on_screen := origin + Vector2(float(bomb.get("x", 0.0)), float(bomb.get("y", 0.0))) * scale_factor
		draw_circle(center_on_screen, 13.0 * scale_factor, Color("29212c"))
		draw_arc(center_on_screen, 14.0 * scale_factor, 0.0, TAU, 32, Color("ff8a4c"), maxf(1.0, 3.0 * scale_factor))
	var player_values: Array = snapshot.get("players", [])
	if snapshot.has("players_by_id"): player_values = snapshot.players_by_id.values()
	var player_lookup: Dictionary = {}
	for player in player_values: player_lookup[str(player.get("player_id", "0"))] = player
	for id in positions.keys():
		var point: Vector2 = origin + positions[id] * scale_factor
		var own: bool = str(id) == local_player_id
		draw_circle(point, (12.0 if own else 9.0) * scale_factor, Color("ffd166") if own else Color("67c6a3"))
		draw_arc(point, 15.0 * scale_factor, 0.0, TAU, 32, Color.WHITE if own else Color("82939b"), maxf(1.0, 2.0 * scale_factor))
		var player: Dictionary = player_lookup.get(str(id), {})
		draw_string(ThemeDB.fallback_font, point + Vector2(13, -12) * scale_factor, "%s HP:%d" % [id, int(player.get("hp", 0))], HORIZONTAL_ALIGNMENT_LEFT, -1, 13, Color.WHITE)

func _decode_expirations(data: PackedByteArray) -> Array[String]:
	var result: Array[String] = []
	for offset in range(0, data.size(), 8):
		if offset + 8 > data.size(): break
		var decimal := "0"
		for i in range(offset + 7, offset - 1, -1): decimal = _decimal_add(_decimal_multiply(decimal, 256), data[i])
		result.append(decimal)
	return result

func _decimal_add(value: String, addend: int) -> String:
	var result := ""
	var carry := addend
	for i in range(value.length() - 1, -1, -1):
		var digit := int(value[i]) + carry % 10
		carry = int(carry / 10) + int(digit / 10)
		result = str(digit % 10) + result
	while carry > 0:
		result = str(carry % 10) + result
		carry = int(carry / 10)
	return result

func _decimal_multiply(value: String, multiplier: int) -> String:
	var carry := 0
	var result := ""
	for i in range(value.length() - 1, -1, -1):
		var product := int(value[i]) * multiplier + carry
		carry = int(product / 10)
		result = str(product % 10) + result
	while carry > 0:
		result = str(carry % 10) + result
		carry = int(carry / 10)
	return result
