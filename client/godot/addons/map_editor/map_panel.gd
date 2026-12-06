@tool
extends VBoxContainer

const MapDocumentScript = preload("res://addons/map_editor/map_document.gd")
const MapCanvasScript = preload("res://addons/map_editor/map_canvas.gd")

var document: RefCounted
var canvas: Control
var status: Label
var width_input: SpinBox
var height_input: SpinBox
var file_dialog: FileDialog
var _dialog_saves := false

func _ready() -> void:
	document = MapDocumentScript.new()
	document.create(16, 12)
	_build_ui()
	_refresh()

func _build_ui() -> void:
	var heading := Label.new()
	heading.text = "地图编辑器 · 64 像素格"
	add_child(heading)
	var dimensions := HBoxContainer.new()
	add_child(dimensions)
	width_input = _dimension_input(dimensions, "宽")
	height_input = _dimension_input(dimensions, "高")
	var create_button := Button.new()
	create_button.text = "新建"
	create_button.pressed.connect(_create_map)
	dimensions.add_child(create_button)
	var brushes := HBoxContainer.new()
	add_child(brushes)
	for definition in [["空地", 0], ["硬障碍", 1], ["软障碍", 2], ["橡皮擦", 0]]:
		var button := Button.new()
		button.text = definition[0]
		button.pressed.connect(_set_brush.bind(definition[1], definition[0]))
		brushes.add_child(button)
	var actions := HBoxContainer.new()
	add_child(actions)
	var open_button := Button.new()
	open_button.text = "打开 JSON"
	open_button.pressed.connect(_open_file)
	actions.add_child(open_button)
	var save_button := Button.new()
	save_button.text = "保存 JSON"
	save_button.pressed.connect(_save_file)
	actions.add_child(save_button)
	canvas = MapCanvasScript.new()
	canvas.size_flags_vertical = Control.SIZE_EXPAND_FILL
	canvas.document = document
	canvas.tile_painted.connect(_refresh_status)
	add_child(canvas)
	status = Label.new()
	status.autowrap_mode = TextServer.AUTOWRAP_WORD_SMART
	add_child(status)
	file_dialog = FileDialog.new()
	file_dialog.access = FileDialog.ACCESS_FILESYSTEM
	file_dialog.filters = PackedStringArray(["*.json ; 地图 JSON"])
	file_dialog.file_mode = FileDialog.FILE_MODE_OPEN_FILE
	file_dialog.file_selected.connect(_handle_file_selected)
	add_child(file_dialog)

func _dimension_input(parent: HBoxContainer, label_text: String) -> SpinBox:
	var label := Label.new()
	label.text = label_text
	parent.add_child(label)
	var input := SpinBox.new()
	input.min_value = 1
	input.max_value = 512
	input.value = 16 if label_text == "宽" else 12
	input.size_flags_horizontal = Control.SIZE_EXPAND_FILL
	parent.add_child(input)
	return input

func _create_map() -> void:
	if not document.create(int(width_input.value), int(height_input.value)):
		status.text = "新建失败：宽和高必须在 1–512 之间。"
		return
	_refresh()

func _set_brush(tile: int, brush_name: String) -> void:
	canvas.brush = tile
	canvas.brush_name = brush_name
	_refresh_status()

func _open_file() -> void:
	_dialog_saves = false
	file_dialog.file_mode = FileDialog.FILE_MODE_OPEN_FILE
	file_dialog.title = "打开地图 JSON"
	file_dialog.popup_centered_ratio(0.7)

func _save_file() -> void:
	_dialog_saves = true
	file_dialog.file_mode = FileDialog.FILE_MODE_SAVE_FILE
	file_dialog.title = "保存地图 JSON"
	file_dialog.popup_centered_ratio(0.7)

func _handle_file_selected(path: String) -> void:
	if _dialog_saves:
		if _save_to_path(path):
			status.text = "已保存：%s" % path
	else:
		_load_file(path)

func _load_file(path: String) -> void:
	var file := FileAccess.open(path, FileAccess.READ)
	if file == null:
		status.text = "打开失败：%s" % error_string(FileAccess.get_open_error())
		return
	var text := file.get_as_text()
	if not document.load_json(text):
		status.text = "打开失败：JSON 格式、版本、尺寸或格子编码无效；当前地图已保留。"
		return
	width_input.value = document.width
	height_input.value = document.height
	_refresh()

func _save_to_path(path: String) -> bool:
	# 先完整写临时文件，再原子替换目标，避免写入失败时截断原地图。
	var temp_path := path + ".tmp"
	var file := FileAccess.open(temp_path, FileAccess.WRITE)
	if file == null:
		status.text = "保存失败：无法创建临时文件（%s）。" % error_string(FileAccess.get_open_error())
		return false
	file.store_string(document.to_json())
	file.flush()
	if file.get_error() != OK:
		file.close()
		DirAccess.remove_absolute(temp_path)
		status.text = "保存失败：写入临时文件时发生错误。"
		return false
	file.close()
	var err := DirAccess.rename_absolute(temp_path, path)
	if err != OK:
		DirAccess.remove_absolute(temp_path)
		status.text = "保存失败：无法替换目标文件（%s）。" % error_string(err)
		return false
	return true

func _refresh() -> void:
	canvas.queue_redraw()
	_refresh_status()

func _refresh_status() -> void:
	if status != null:
		status.text = "%d×%d 格 · 当前画笔：%s · 中键拖动画布，滚轮缩放" % [document.width, document.height, canvas.brush_name]
