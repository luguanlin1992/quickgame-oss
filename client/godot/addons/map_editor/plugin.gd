@tool
extends EditorPlugin

const MapPanelScript = preload("res://addons/map_editor/map_panel.gd")
var panel: Control

func _enter_tree() -> void:
	panel = create_panel()
	add_control_to_dock(DOCK_SLOT_RIGHT_UL, panel)

## 创建带可见 dock 标题的地图面板；EditorPlugin 用根控件名称显示标签。
static func create_panel() -> Control:
	var created_panel: Control = MapPanelScript.new()
	created_panel.name = "地图编辑器"
	return created_panel

func _exit_tree() -> void:
	if panel != null:
		remove_control_from_docks(panel)
		panel.queue_free()
