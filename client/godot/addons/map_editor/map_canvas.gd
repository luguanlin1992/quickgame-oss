@tool
extends Control

signal tile_painted

const TILE_SIZE := 64.0
var document: RefCounted
var brush := 1
var brush_name := "硬障碍"
var zoom := 1.0
var pan := Vector2.ZERO
var _panning := false
var _painting := false
var _last_cell := Vector2i(-2, -2)

func _ready() -> void:
	mouse_filter = Control.MOUSE_FILTER_STOP
	custom_minimum_size = Vector2(360, 360)

## 设置画布变换；平移量和缩放均以控件局部坐标为单位。
func configure_view(new_pan: Vector2, new_zoom: float) -> void:
	pan = new_pan
	zoom = clampf(new_zoom, 0.125, 4.0)
	queue_redraw()

## 将控件局部坐标转换为格子索引；地图外坐标返回 (-1,-1)。
func cell_at(local_position: Vector2) -> Vector2i:
	if document == null or zoom <= 0.0:
		return Vector2i(-1, -1)
	var cell := Vector2i(floori((local_position.x - pan.x) / (TILE_SIZE * zoom)), floori((local_position.y - pan.y) / (TILE_SIZE * zoom)))
	if cell.x < 0 or cell.y < 0 or cell.x >= document.width or cell.y >= document.height:
		return Vector2i(-1, -1)
	return cell

func _draw() -> void:
	draw_rect(Rect2(Vector2.ZERO, size), Color("202329"), true)
	if document == null or document.width <= 0 or document.height <= 0:
		return
	var step := TILE_SIZE * zoom
	var visible := Rect2(-pan / step, size / step)
	var x0 := maxi(0, floori(visible.position.x))
	var y0 := maxi(0, floori(visible.position.y))
	var x1 := mini(document.width, ceili(visible.end.x) + 1)
	var y1 := mini(document.height, ceili(visible.end.y) + 1)
	for y in range(y0, y1):
		for x in range(x0, x1):
			var rect := Rect2(pan + Vector2(x, y) * step, Vector2.ONE * step)
			var color: Color = [Color("30343b"), Color("6b7078"), Color("bd713e")][document.tiles[y][x]]
			draw_rect(rect, color, true)
			draw_rect(rect, Color("17191d"), false, 1.0)
	draw_rect(Rect2(pan, Vector2(document.width, document.height) * step), Color("b6bbc4"), false, 2.0)

func _gui_input(event: InputEvent) -> void:
	if event is InputEventMouseButton:
		if event.button_index == MOUSE_BUTTON_MIDDLE:
			_panning = event.pressed
			accept_event()
		elif event.button_index == MOUSE_BUTTON_WHEEL_UP and event.pressed:
			_zoom_at(event.position, 1.2)
			accept_event()
		elif event.button_index == MOUSE_BUTTON_WHEEL_DOWN and event.pressed:
			_zoom_at(event.position, 1.0 / 1.2)
			accept_event()
		elif event.button_index == MOUSE_BUTTON_LEFT:
			_painting = event.pressed
			_last_cell = Vector2i(-2, -2)
			if _painting:
				_paint(event.position)
			accept_event()
	elif event is InputEventMouseMotion:
		if _panning:
			pan += event.relative
			queue_redraw()
		elif _painting:
			_paint(event.position)
			accept_event()

func _zoom_at(point: Vector2, multiplier: float) -> void:
	var map_point := (point - pan) / zoom
	zoom = clampf(zoom * multiplier, 0.125, 4.0)
	pan = point - map_point * zoom
	queue_redraw()

func _paint(point: Vector2) -> void:
	var cell := cell_at(point)
	if cell.x < 0 or cell == _last_cell or document == null:
		return
	var start := cell if _last_cell.x < 0 else _last_cell
	var dx := absi(cell.x - start.x)
	var sx := 1 if start.x < cell.x else -1
	var dy := -absi(cell.y - start.y)
	var sy := 1 if start.y < cell.y else -1
	var error := dx + dy
	var cursor := start
	while true:
		if document.set_tile(cursor.x, cursor.y, brush):
			queue_redraw()
		if cursor == cell:
			break
		var twice := 2 * error
		if twice >= dy:
			error += dy
			cursor.x += sx
		if twice <= dx:
			error += dx
			cursor.y += sy
	_last_cell = cell
	tile_painted.emit()
