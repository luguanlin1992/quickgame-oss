extends SceneTree

const MainScript = preload("res://scripts/main.gd")
const StateScript = preload("res://scripts/scene_state.gd")
const ConnectionScript = preload("res://scripts/scene_connection.gd")
const Protocol = preload("res://scripts/scene_protocol.gd")

var failures := 0

func _initialize() -> void:
	var main = MainScript.new()
	root.add_child(main)
	main._build_ui()
	main.connection = ConnectionScript.new()
	main.connection.status = "已登录"
	main.scene_state = StateScript.new()
	main._show_rooms([{"room_id": "r-1", "name": "大厅", "member_count": 3}])
	check(main._selected_room_id() == "r-1" and not main.enter_button.disabled, "选中有效房间后应允许入场")
	var enter_body := Protocol.encode_enter_request("9", main._selected_room_id())
	check(enter_body.hex_encode() == (Protocol._u64_field(1, "9") + Protocol._string_field(2, "r-1")).hex_encode(), "入场请求必须编码选中的 room_id")
	main.entering_room = true
	main._refresh_room_controls()
	check(main.room_option.disabled and main.enter_button.disabled, "入场请求处理中必须锁定选房")
	main.entering_room = false
	main._refresh_room_controls()
	main.scene_state.entered = true
	main._refresh_room_controls()
	check(main.room_option.disabled and main.room_refresh_button.disabled, "在房间中必须锁定选房和刷新")
	main.scene_state.reset_for_reconnect()
	main._refresh_room_controls()
	check(not main.room_option.disabled, "离开或失效后应重新允许选房")
	main._show_rooms([])
	check(main.rooms.is_empty() and main._selected_room_id().is_empty() and main.enter_button.disabled, "空列表必须清空选择并禁用入场")
	main._show_rooms([{"room_id": "stale", "name": "旧房间", "member_count": 0}])
	main._on_response({"command": 1009008, "code": 2, "decoded_body": {"error": "刷新失败"}})
	check(main.rooms.is_empty() and main._selected_room_id().is_empty() and main.error_label.text == "刷新失败", "刷新失败必须清除旧房间并展示错误")
	var first_enter := {"membership": "member-new", "snapshot": {"instance_id": "instance-new", "version": "1", "players": []}}
	check(main.scene_state.enter_succeeded("42", first_enter), "测试前应建立当前成员关系")
	main.connection.status = "场景中"
	main.connection.push_enabled = true
	main._on_response({"command": 1009001, "code": 0, "decoded_body": {"membership": "partial", "snapshot": {"instance_id": "instance-new", "version": "1", "players": []}}})
	check(main.scene_state.entered and main.scene_state.membership == "member-new" and main.connection.status == "已登录", "无效的新入场响应必须保留/恢复到已认证状态")
	main._on_response({"command": 1009003, "code": 2, "_membership": "member-old", "_membership_generation": 1, "decoded_body": {"error": "旧心跳"}})
	check(main.scene_state.entered and main.scene_state.membership == "member-new", "旧成员的迟到心跳不得清除当前房间状态")
	var timed_connection = ConnectionScript.new()
	timed_connection.status = "已登录"
	timed_connection._pending["50"] = {"command": 1009008, "deadline": 0}
	var timeout_responses: Array[Dictionary] = []
	timed_connection.response_received.connect(func(envelope: Dictionary): timeout_responses.append(envelope))
	timed_connection.process_request_timeouts(Time.get_ticks_msec())
	check(timed_connection.status == "已登录" and timeout_responses.size() == 1 and timeout_responses[0].code == -1, "房间列表超时应仅返回错误而保持连接")
	var late_payload := Protocol.encode_envelope({"protocol_version": 1, "command": 1009008, "request_id": "50", "kind": 2})
	var late_frame := PackedByteArray([late_payload.size() >> 24 & 255, late_payload.size() >> 16 & 255, late_payload.size() >> 8 & 255, late_payload.size() & 255]) + late_payload
	timed_connection._frame_buffer = late_frame
	check(timed_connection._consume_frames() and timed_connection.status == "已登录", "超时列表响应迟到时应忽略而不误断线")
	timed_connection.free()
	main.connection.free()
	main.free()
	if failures > 0:
		printerr("rooms_ui_test: FAIL (%d)" % failures)
		quit(1)
	else:
		print("rooms_ui_test: PASS")
		quit(0)

func check(condition: bool, message: String) -> void:
	if not condition:
		push_error(message)
		failures += 1
