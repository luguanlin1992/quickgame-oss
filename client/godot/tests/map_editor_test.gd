extends SceneTree

const MapDocumentScript = preload("res://addons/map_editor/map_document.gd")
const MapCanvasScript = preload("res://addons/map_editor/map_canvas.gd")
const MapPanelScript = preload("res://addons/map_editor/map_panel.gd")
const MapEditorPluginScript = preload("res://addons/map_editor/plugin.gd")
var failures := 0

func _initialize() -> void:
	var doc = MapDocumentScript.new()
	check(doc.create(1, 1), "应能创建 1×1 地图")
	check(doc.set_tile(0, 0, 2), "应能设置软障碍")
	check(doc.load_json(doc.to_json()), "合法地图应能重新打开")
	check(doc.width == 1 and doc.height == 1 and doc.tiles[0][0] == 2, "JSON 往返应保留尺寸和格子")
	check(not doc.to_json().contains("2.0"), "保存重新打开后格子仍须以 JSON 整数编码")
	check(doc.create(512, 512), "应能创建最大尺寸地图")
	check(doc.load_json(doc.to_json()), "最大尺寸地图应能严格解析并往返")
	check(not doc.create(513, 1), "超过限制的地图尺寸必须拒绝")
	check(doc.width == 512 and doc.height == 512, "非法创建不能破坏现有文档")
	check(not doc.set_tile(-1, 0, 1) and not doc.set_tile(0, 0, 3), "越界坐标和未知编码必须拒绝")
	var good_json := '{"version":1,"width":1,"height":1,"tile_size":64,"tiles":[[0]]}'
	check(not doc.load_json(good_json.replace("[[0]]", "[[9]]")), "未知格子编码必须拒绝")
	check(not doc.load_json(good_json.replace("\"width\":1,", "\"width\":1.0,")), "Go 不接受的小数形式尺寸必须拒绝")
	check(not doc.load_json(good_json.replace("\"version\":1,", "\"version\":1,\"version\":1,")), "重复字段必须拒绝")
	check(not doc.load_json(good_json.replace("[[0]]", "[[0,]]")), "格子数组尾逗号必须拒绝")
	check(not doc.load_json(good_json.replace("\"width\":1", "\"width\":01")), "JSON 前导零必须拒绝")
	check(not doc.load_json("{"), "损坏 JSON 必须拒绝")
	check(doc.width == 512 and doc.height == 512, "加载失败不能覆盖现有文档")
	var canvas = MapCanvasScript.new()
	canvas.document = doc
	canvas.configure_view(Vector2(20, 30), 2.0)
	check(canvas.cell_at(Vector2(20 + 128 + 1, 30 + 3 * 128 + 1)) == Vector2i(1, 3), "缩放和平移后的画布坐标应映射到正确格子")
	check(canvas.cell_at(Vector2(19, 30)) == Vector2i(-1, -1), "画布左上方坐标应判为地图外")
	check(doc.create(8, 4), "创建交互用小地图")
	canvas.configure_view(Vector2.ZERO, 1.0)
	canvas.brush = 1
	canvas._gui_input(_mouse_button(MOUSE_BUTTON_LEFT, true, Vector2(1, 1)))
	canvas._gui_input(_mouse_button(MOUSE_BUTTON_LEFT, false, Vector2(1, 1)))
	check(doc.tiles[0][0] == 1, "硬障碍画笔点击应修改对应格子")
	canvas.brush = 2
	canvas._gui_input(_mouse_button(MOUSE_BUTTON_LEFT, true, Vector2(1, 65)))
	canvas._gui_input(_mouse_motion(Vector2(1, 65), Vector2(4 * 64 + 1, 65), Vector2(4 * 64, 0)))
	canvas._gui_input(_mouse_button(MOUSE_BUTTON_LEFT, false, Vector2(4 * 64 + 1, 65)))
	check(doc.tiles[1][0] == 2 and doc.tiles[1][1] == 2 and doc.tiles[1][2] == 2 and doc.tiles[1][3] == 2 and doc.tiles[1][4] == 2, "软障碍画笔拖动应连续填充路径")
	canvas.brush = 0
	canvas._gui_input(_mouse_button(MOUSE_BUTTON_LEFT, true, Vector2(1, 65)))
	canvas._gui_input(_mouse_button(MOUSE_BUTTON_LEFT, false, Vector2(1, 65)))
	check(doc.tiles[1][0] == 0, "橡皮擦应将格子设为空地")
	canvas._gui_input(_mouse_button(MOUSE_BUTTON_MIDDLE, true, Vector2.ZERO))
	canvas._gui_input(_mouse_motion(Vector2.ZERO, Vector2(14, -6), Vector2(14, -6)))
	canvas._gui_input(_mouse_button(MOUSE_BUTTON_MIDDLE, false, Vector2(14, -6)))
	check(canvas.pan == Vector2(14, -6), "中键拖动应平移画布")
	var zoom_anchor := Vector2(120, 90)
	var map_point_before: Vector2 = (zoom_anchor - canvas.pan) / canvas.zoom
	canvas._gui_input(_mouse_button(MOUSE_BUTTON_WHEEL_UP, true, zoom_anchor))
	check(is_equal_approx(canvas.zoom, 1.2) and (zoom_anchor - canvas.pan) / canvas.zoom == map_point_before, "滚轮缩放应保持指针下的地图坐标不变")
	canvas.free()
	var panel = MapPanelScript.new()
	var dock_panel: Control = MapEditorPluginScript.create_panel()
	check(dock_panel.name == "地图编辑器", "插件创建的 dock 面板必须有可见标题")
	dock_panel.free()
	root.add_child(panel)
	await process_frame
	panel.document.create(2, 1)
	panel.document.set_tile(1, 0, 2)
	var before: String = panel.document.to_json()
	panel._load_file("/tmp/no-such-map-editor-file.json")
	check(panel.status.text.contains("打开失败") and panel.document.to_json() == before, "打开不存在文件应提示错误且保留文档")
	var malformed_path := "/tmp/godot-map-editor-malformed.json"
	var malformed_file := FileAccess.open(malformed_path, FileAccess.WRITE)
	malformed_file.store_string(good_json.replace("[[0]]", "[[0,]]"))
	malformed_file.close()
	panel._load_file(malformed_path)
	check(panel.status.text.contains("打开失败") and panel.document.to_json() == before, "打开非法 JSON 应提示错误且保留文档")
	DirAccess.remove_absolute(malformed_path)
	var saved_path := "/tmp/godot-map-editor-roundtrip.json"
	check(panel._save_to_path(saved_path), "有效路径应成功保存")
	panel.document.create(1, 1)
	panel._load_file(saved_path)
	check(panel.document.width == 2 and panel.document.height == 1 and panel.document.tiles[0][1] == 2, "面板保存文件应能重新打开")
	var before_failed_save: String = panel.document.to_json()
	check(not panel._save_to_path("/tmp/no-such-map-editor-directory/map.json"), "无效目录保存必须失败")
	check(panel.status.text.contains("保存失败") and panel.document.to_json() == before_failed_save, "保存失败应提示错误且保留文档")
	DirAccess.remove_absolute(saved_path)
	panel.free()
	if failures > 0:
		printerr("map_editor_test: FAIL (%d)" % failures)
		quit(1)
	else:
		print("map_editor_test: PASS")
		quit(0)

func check(condition: bool, message: String) -> void:
	if not condition:
		push_error(message)
		failures += 1

func _mouse_button(button: MouseButton, pressed: bool, position: Vector2) -> InputEventMouseButton:
	var event := InputEventMouseButton.new()
	event.button_index = button
	event.pressed = pressed
	event.position = position
	return event

func _mouse_motion(from: Vector2, to: Vector2, relative: Vector2) -> InputEventMouseMotion:
	var event := InputEventMouseMotion.new()
	event.position = to
	event.global_position = to
	event.relative = relative
	return event
