@tool
extends RefCounted

const MAX_DIMENSION := 512
const TILE_SIZE := 64
const MAX_JSON_BYTES := 4 * 1024 * 1024
const ALLOWED_KEYS := ["version", "width", "height", "tile_size", "tiles"]

var width := 0
var height := 0
var tiles: Array = []

## 创建全空地图；非法尺寸会返回 false，且不会改动当前文档。
func create(new_width: int, new_height: int) -> bool:
	if new_width < 1 or new_width > MAX_DIMENSION or new_height < 1 or new_height > MAX_DIMENSION:
		return false
	var new_tiles: Array = []
	for y in range(new_height):
		var row: Array[int] = []
		row.resize(new_width)
		new_tiles.append(row)
	width = new_width
	height = new_height
	tiles = new_tiles
	return true

## 严格读取服务端地图契约；解析和校验完成前不提交任何状态。
func load_json(text: String) -> bool:
	if not _strict_json(text):
		return false
	var parser := JSON.new()
	if parser.parse(text) != OK:
		return false
	var parsed = parser.data
	if typeof(parsed) != TYPE_DICTIONARY:
		return false
	if not _root_keys_are_unique(text, parsed.size()):
		return false
	if parsed.size() != ALLOWED_KEYS.size():
		return false
	for key in ALLOWED_KEYS:
		if not parsed.has(key):
			return false
	if not _is_integer(parsed.version) or parsed.version != 1:
		return false
	if not _is_integer(parsed.tile_size) or parsed.tile_size != TILE_SIZE:
		return false
	if not _is_integer(parsed.width) or not _is_integer(parsed.height):
		return false
	var new_width: int = parsed.width
	var new_height: int = parsed.height
	if new_width < 1 or new_width > MAX_DIMENSION or new_height < 1 or new_height > MAX_DIMENSION:
		return false
	if typeof(parsed.tiles) != TYPE_ARRAY or parsed.tiles.size() != new_height:
		return false
	var new_tiles: Array = []
	for row in parsed.tiles:
		if typeof(row) != TYPE_ARRAY or row.size() != new_width:
			return false
		var new_row: Array[int] = []
		for value in row:
			if not _is_integer(value) or value < 0 or value > 2:
				return false
			new_row.append(int(value))
		new_tiles.append(new_row)
	width = new_width
	height = new_height
	tiles = new_tiles
	return true

## 生成与 Go LoadMap 相同字段和二维格子顺序的 UTF-8 JSON 文本。
func to_json() -> String:
	return JSON.stringify({"version": 1, "width": width, "height": height, "tile_size": TILE_SIZE, "tiles": tiles}, "\t") + "\n"

## 修改指定格子；越界坐标或未知格子编码不会改变文档。
func set_tile(x: int, y: int, tile: int) -> bool:
	if x < 0 or x >= width or y < 0 or y >= height or tile < 0 or tile > 2:
		return false
	tiles[y][x] = tile
	return true

func _is_integer(value: Variant) -> bool:
	# Godot 将 JSON 数字统一解码成 float；词法校验已确保原文没有小数或指数。
	return typeof(value) == TYPE_FLOAT and is_finite(value) and floorf(value) == value

func _strict_json(text: String) -> bool:
	# Godot JSON.parse 接受部分宽松写法；此轻量语法校验先按 RFC JSON 规则过滤，且只允许整数数字以匹配 Go int 字段。
	if text.to_utf8_buffer().size() > MAX_JSON_BYTES:
		return false
	var cursor := [0]
	_skip_json_whitespace(text, cursor)
	if not _parse_json_value(text, cursor, 0):
		return false
	_skip_json_whitespace(text, cursor)
	return cursor[0] == text.length()

func _parse_json_value(text: String, cursor: Array, nesting: int) -> bool:
	if nesting > 16:
		return false
	_skip_json_whitespace(text, cursor)
	if cursor[0] >= text.length():
		return false
	var character := text[cursor[0]]
	if character == "{":
		cursor[0] += 1
		_skip_json_whitespace(text, cursor)
		if _consume_json_character(text, cursor, "}"):
			return true
		while true:
			if not _parse_json_string(text, cursor):
				return false
			_skip_json_whitespace(text, cursor)
			if not _consume_json_character(text, cursor, ":"):
				return false
			if not _parse_json_value(text, cursor, nesting + 1):
				return false
			_skip_json_whitespace(text, cursor)
			if _consume_json_character(text, cursor, "}"):
				return true
			if not _consume_json_character(text, cursor, ","):
				return false
			_skip_json_whitespace(text, cursor)
	elif character == "[":
		cursor[0] += 1
		_skip_json_whitespace(text, cursor)
		if _consume_json_character(text, cursor, "]"):
			return true
		while true:
			if not _parse_json_value(text, cursor, nesting + 1):
				return false
			_skip_json_whitespace(text, cursor)
			if _consume_json_character(text, cursor, "]"):
				return true
			if not _consume_json_character(text, cursor, ","):
				return false
			_skip_json_whitespace(text, cursor)
	elif character == "\"":
		return _parse_json_string(text, cursor)
	elif character == "-" or character.is_valid_int():
		return _parse_json_integer(text, cursor)
	else:
		for literal in ["true", "false", "null"]:
			if text.substr(cursor[0], literal.length()) == literal:
				cursor[0] += literal.length()
				return true
		return false
	return true

func _parse_json_integer(text: String, cursor: Array) -> bool:
	if text[cursor[0]] == "-":
		cursor[0] += 1
		if cursor[0] >= text.length():
			return false
	if text[cursor[0]] == "0":
		cursor[0] += 1
		if cursor[0] < text.length() and text[cursor[0]].is_valid_int():
			return false
	else:
		if text[cursor[0]] < "1" or text[cursor[0]] > "9":
			return false
		while cursor[0] < text.length() and text[cursor[0]].is_valid_int():
			cursor[0] += 1
	# Go 的整数目的字段不接受小数或指数，即使数值在数学上是整数。
	if cursor[0] < text.length() and text[cursor[0]] in [".", "e", "E"]:
		return false
	return true

func _parse_json_string(text: String, cursor: Array) -> bool:
	if not _consume_json_character(text, cursor, "\""):
		return false
	while cursor[0] < text.length():
		var codepoint: int = text.unicode_at(cursor[0])
		if codepoint < 0x20:
			return false
		if text[cursor[0]] == "\"":
			cursor[0] += 1
			return true
		if text[cursor[0]] == "\\":
			cursor[0] += 1
			if cursor[0] >= text.length():
				return false
			var escaped := text[cursor[0]]
			if escaped == "u":
				var hex := text.substr(cursor[0] + 1, 4)
				if hex.length() != 4 or not hex.is_valid_hex_number():
					return false
				cursor[0] += 5
				continue
			if escaped not in ["\"", "\\", "/", "b", "f", "n", "r", "t"]:
				return false
		cursor[0] += 1
	return false

func _skip_json_whitespace(text: String, cursor: Array) -> void:
	while cursor[0] < text.length() and text[cursor[0]] in [" ", "\t", "\r", "\n"]:
		cursor[0] += 1

func _consume_json_character(text: String, cursor: Array, expected: String) -> bool:
	if cursor[0] >= text.length() or text[cursor[0]] != expected:
		return false
	cursor[0] += 1
	return true

func _root_keys_are_unique(text: String, expected_count: int) -> bool:
	var keys := {}
	var depth := 0
	var array_depth := 0
	var index := 0
	while index < text.length():
		if text[index] == "{":
			depth += 1
		elif text[index] == "}":
			depth -= 1
		elif text[index] == "[":
			array_depth += 1
		elif text[index] == "]":
			array_depth -= 1
		elif text[index] == "\"":
			var start := index
			index += 1
			var escaped := false
			while index < text.length():
				if escaped:
					escaped = false
				elif text[index] == "\\":
					escaped = true
				elif text[index] == "\"":
					break
				index += 1
			var after := index + 1
			while after < text.length() and text[after] in [" ", "\t", "\r", "\n"]:
				after += 1
			if depth == 1 and array_depth == 0 and after < text.length() and text[after] == ":":
				var key = JSON.parse_string(text.substr(start, index - start + 1))
				if keys.has(key):
					return false
				keys[key] = true
		index += 1
	return keys.size() == expected_count
