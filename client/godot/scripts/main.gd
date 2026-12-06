extends Control

const ConnectionScript = preload("res://scripts/scene_connection.gd")
const StateScript = preload("res://scripts/scene_state.gd")
const ViewScript = preload("res://scripts/scene_view.gd")
const TicketScript = preload("res://scripts/login_ticket.gd")
const BUSINESS_CONFIG_DIR = "res://../../QuickGameBusiness/"

var connection: SceneConnection
var scene_state := StateScript.new()
var scene_view: SceneView
var status_label: Label
var count_label: Label
var battle_label: Label
var leaderboard_label: Label
const LEADERBOARD_PLACEHOLDER := "胜场榜（前十）\n尚未查询"
var error_label: Label
var host_edit: LineEdit
var port_edit: LineEdit
var ticket_edit: LineEdit
var login_mode: OptionButton
var test_player_edit: LineEdit
var test_realm_edit: LineEdit
var manual_ticket_from_environment := false
var enter_button: Button
var leave_button: Button
var room_refresh_button: Button
var room_option: OptionButton
var rooms: Array[Dictionary] = []
var entering_room := false
var input_elapsed := 0.0
var heartbeat_elapsed := 0.0
var input_sequence := 0
var bomb_sequence := 0
var enter_sequence := 1
var last_direction := Vector2i.ZERO

func _ready() -> void:
	_build_ui()
	_prefill_local_acceptance()
	connection = ConnectionScript.new()
	add_child(connection)
	connection.state_changed.connect(_on_connection_state)
	connection.connection_failed.connect(_on_connection_failed)
	connection.authenticated.connect(_on_authenticated)
	connection.response_received.connect(_on_response)
	connection.push_received.connect(_on_push)
	get_window().focus_exited.connect(_on_focus_lost)

func _prefill_local_acceptance() -> void:
	# 本机验收可预填 loopback 地址与短期票据；票据不写日志或配置，仅在测试模式保留冲突标志。
	var window_title := OS.get_environment("GAME_UI_WINDOW_TITLE")
	if not window_title.is_empty(): get_window().title = window_title
	var host := OS.get_environment("GAME_SCENE_DEMO_HOST")
	var port := OS.get_environment("GAME_SCENE_DEMO_PORT")
	if not host.is_empty(): host_edit.text = host
	if not port.is_empty(): port_edit.text = port
	login_mode.select(1 if OS.has_environment("GAME_TEST_PLAYER") else 0)
	test_player_edit.text = OS.get_environment("GAME_TEST_PLAYER")
	var realm_values := _read_allowed_env(BUSINESS_CONFIG_DIR + ".env", ["GAME_REALM_ID"])
	test_realm_edit.text = str(realm_values.get("GAME_REALM_ID", "1"))
	if test_realm_edit.text.is_empty(): test_realm_edit.text = "1"
	var environment_ticket := OS.get_environment("GAME_TOKEN").strip_edges() if OS.has_environment("GAME_TOKEN") else ""
	manual_ticket_from_environment = not environment_ticket.is_empty()
	var ticket_file := OS.get_environment("GAME_TOKEN_FILE")
	var file_ticket := _read_acceptance_ticket(ticket_file) if not ticket_file.is_empty() else ""
	var client_ticket := ""
	if environment_ticket.is_empty() and file_ticket.is_empty():
		client_ticket = str(_read_allowed_env(BUSINESS_CONFIG_DIR + ".env_client", ["GAME_TOKEN"]).get("GAME_TOKEN", ""))
	ticket_edit.text = _choose_manual_ticket(environment_ticket, file_ticket, client_ticket)
	_update_login_mode()

func _choose_manual_ticket(env_ticket: String, file_ticket: String, client_ticket: String) -> String:
	env_ticket = env_ticket.strip_edges()
	file_ticket = file_ticket.strip_edges()
	client_ticket = client_ticket.strip_edges()
	if not env_ticket.is_empty(): return env_ticket
	if not file_ticket.is_empty(): return file_ticket
	return client_ticket

func _read_allowed_env(path: String, allowed: Array[String]) -> Dictionary:
	# 本机只提取调用者明确允许的键，避免将 demo .env 中其他配置带入客户端。
	var values := {}
	var file := FileAccess.open(path, FileAccess.READ)
	if file != null:
		for line in file.get_as_text().split("\n"):
			var entry := line.strip_edges()
			if entry.is_empty() or entry.begins_with("#") or not entry.contains("="): continue
			var pair := entry.split("=", true, 1)
			var name := pair[0].strip_edges()
			if name not in allowed: continue
			var value := pair[1].strip_edges()
			if value.length() >= 2 and ((value.begins_with("\"") and value.ends_with("\"")) or (value.begins_with("'") and value.ends_with("'"))):
				value = value.substr(1, value.length() - 2)
			values[name] = value
	file = null
	for name in allowed:
		if OS.has_environment(name): values[name] = OS.get_environment(name)
	return values

func _read_acceptance_ticket(path: String) -> String:
	var file := FileAccess.open(path, FileAccess.READ)
	if file == null: return ""
	return file.get_as_text().strip_edges()

func _build_ui() -> void:
	var root := VBoxContainer.new()
	root.set_anchors_and_offsets_preset(Control.PRESET_FULL_RECT)
	root.add_theme_constant_override("separation", 8)
	add_child(root)
	var heading := Label.new()
	heading.text = "共享场景演示"
	heading.add_theme_font_size_override("font_size", 22)
	root.add_child(heading)
	var form := HBoxContainer.new()
	root.add_child(form)
	host_edit = _line_edit(form, "地址", "127.0.0.1", 150)
	port_edit = _line_edit(form, "端口", "9000", 90)
	login_mode = OptionButton.new()
	login_mode.add_item("手动票据")
	login_mode.add_item("本机测试登录")
	login_mode.item_selected.connect(func(_index: int): _update_login_mode())
	form.add_child(login_mode)
	ticket_edit = _line_edit(form, "登录票据", "", 360)
	ticket_edit.secret = true
	var test_form := HBoxContainer.new()
	root.add_child(test_form)
	test_player_edit = _line_edit(test_form, "测试玩家 ID", "", 220)
	test_realm_edit = _line_edit(test_form, "区服 ID", "1", 120)
	var connect_button := Button.new()
	connect_button.text = "连接"
	connect_button.pressed.connect(_connect_clicked)
	form.add_child(connect_button)
	var actions := HBoxContainer.new()
	root.add_child(actions)
	room_refresh_button = Button.new(); room_refresh_button.text = "刷新房间"
	room_refresh_button.pressed.connect(_request_rooms); actions.add_child(room_refresh_button)
	room_option = OptionButton.new(); room_option.custom_minimum_size.x = 280
	room_option.item_selected.connect(_on_room_selected); room_option.disabled = true; actions.add_child(room_option)
	status_label = Label.new(); status_label.text = "未连接"; actions.add_child(status_label)
	count_label = Label.new(); count_label.text = "人数：0"; actions.add_child(count_label)
	enter_button = Button.new(); enter_button.text = "进入场景"; enter_button.disabled = true
	enter_button.pressed.connect(_enter_clicked); actions.add_child(enter_button)
	leave_button = Button.new(); leave_button.text = "离开场景"; leave_button.disabled = true
	leave_button.pressed.connect(_leave_clicked); actions.add_child(leave_button)
	var leaderboard_button := Button.new(); leaderboard_button.text = "刷新排行榜"
	leaderboard_button.pressed.connect(_request_leaderboard)
	actions.add_child(leaderboard_button)
	var disconnect_button := Button.new(); disconnect_button.text = "断开"
	disconnect_button.pressed.connect(func(): connection.disconnect_from_demo(); scene_state.reset_for_reconnect(); _refresh_scene())
	actions.add_child(disconnect_button)
	error_label = Label.new(); error_label.add_theme_color_override("font_color", Color("ff7878")); root.add_child(error_label)
	battle_label = Label.new(); battle_label.text = "等待进入场景"; root.add_child(battle_label)
	leaderboard_label = Label.new(); leaderboard_label.text = LEADERBOARD_PLACEHOLDER; root.add_child(leaderboard_label)
	scene_view = ViewScript.new()
	scene_view.custom_minimum_size = Vector2(640, 480)
	scene_view.size_flags_vertical = Control.SIZE_EXPAND_FILL
	root.add_child(scene_view)
	var controls := Label.new(); controls.text = "移动：WASD / 方向键　放弹：空格（仅存活参战时）　失焦或松开按键会停止"
	root.add_child(controls)

func _line_edit(parent: Node, placeholder: String, value: String, width: int) -> LineEdit:
	var edit := LineEdit.new()
	edit.placeholder_text = placeholder
	edit.text = value
	edit.custom_minimum_size.x = width
	parent.add_child(edit)
	return edit

func _connect_clicked() -> void:
	error_label.text = ""
	var ticket := ticket_edit.text
	if login_mode.selected == 1:
		if manual_ticket_from_environment:
			error_label.text = "本机测试登录与 GAME_TOKEN 互斥；请清除 GAME_TOKEN 后重启客户端，或切回手动票据模式。"
			return
		var auth_values := _read_allowed_env(BUSINESS_CONFIG_DIR + ".env", ["GAME_AUTH_KEY", "GAME_REALM_ID"])
		var key := str(auth_values.get("GAME_AUTH_KEY", ""))
		var realm := test_realm_edit.text.strip_edges()
		var player := test_player_edit.text.strip_edges()
		ticket = TicketScript.sign_ticket(key, player, realm, int(Time.get_unix_time_from_system()))
		if ticket.is_empty():
			error_label.text = _test_ticket_error(key, player, realm)
			return
	connection.connect_to_demo(host_edit.text, int(port_edit.text), ticket)
	ticket_edit.clear()

func _test_ticket_error(key: String, player: String, realm: String) -> String:
	if key.to_utf8_buffer().size() < 32: return "本机测试登录需要 .env 或环境变量中的 GAME_AUTH_KEY（至少 32 字节）。"
	var normalized_player := TicketScript._normalize_decimal(player, "9223372036854775807")
	if normalized_player.is_empty() or normalized_player == "0": return "测试玩家 ID 必须是 1 到 9223372036854775807 的十进制整数。"
	var normalized_realm := TicketScript._normalize_decimal(realm, "4294967295")
	if normalized_realm.is_empty() or normalized_realm == "0": return "区服 ID 必须是 1 到 4294967295 的十进制整数。"
	return "本机测试票据配置无效，请检查玩家 ID、区服 ID 和密钥。"

func _update_login_mode() -> void:
	var is_test := login_mode.selected == 1
	ticket_edit.visible = not is_test
	test_player_edit.get_parent().visible = is_test

func _enter_clicked() -> void:
	var room_id := _selected_room_id()
	if room_id.is_empty() or not _can_change_room(): return
	var request_id: int = connection.enter_room(str(enter_sequence), room_id)
	if request_id < 0:
		error_label.text = "无法发送入场请求，请刷新房间列表后重试。"
		return
	entering_room = true
	_refresh_room_controls()
	enter_sequence += 1

func _request_rooms() -> void:
	if connection == null or connection.status != "已登录" or scene_state.entered or entering_room: return
	_clear_rooms()
	error_label.text = "正在刷新房间…"
	room_refresh_button.disabled = true
	if connection.request_scene_rooms() < 0:
		_clear_rooms()
		error_label.text = "房间列表请求未发送，请检查登录状态。"
		_refresh_room_controls()

func _selected_room_id() -> String:
	if room_option == null or room_option.selected < 0 or room_option.selected >= rooms.size(): return ""
	return str(room_option.get_item_metadata(room_option.selected))

func _can_change_room() -> bool:
	return connection != null and connection.status == "已登录" and not scene_state.entered and not entering_room

func _on_room_selected(_index: int) -> void:
	_refresh_room_controls()

func _clear_rooms() -> void:
	rooms.clear()
	if room_option != null:
		room_option.clear()
		room_option.add_item("暂无可用房间")
		room_option.set_item_metadata(0, "")
	_refresh_room_controls()

func _show_rooms(value: Array) -> void:
	_clear_rooms()
	for room in value:
		var room_id := str(room.get("room_id", ""))
		if room_id.is_empty(): continue
		rooms.append({"room_id": room_id, "name": str(room.get("name", "")), "member_count": int(room.get("member_count", 0))})
	room_option.clear()
	if rooms.is_empty():
		room_option.add_item("暂无可用房间")
		room_option.set_item_metadata(0, "")
	else:
		for room in rooms:
			var display_name := str(room.name).strip_edges()
			if display_name.is_empty(): display_name = str(room.room_id)
			room_option.add_item("%s（%d 人）" % [display_name, int(room.member_count)])
			room_option.set_item_metadata(room_option.item_count - 1, room.room_id)
		room_option.select(0)
	_refresh_room_controls()

func _refresh_room_controls() -> void:
	if room_option == null or room_refresh_button == null: return
	var locked := scene_state.entered or entering_room
	room_option.disabled = locked or not _can_change_room() or rooms.is_empty()
	room_refresh_button.disabled = locked or connection == null or connection.status != "已登录"
	enter_button.disabled = not _can_change_room() or _selected_room_id().is_empty()

func _leave_clicked() -> void:
	if scene_state.entered: connection.leave_scene(scene_state.membership)

func _request_leaderboard() -> void:
	if connection != null and connection.status in ["已登录", "场景中"]:
		connection.request_leaderboard()

func _input(event: InputEvent) -> void:
	var focus_owner: Control = get_viewport().gui_get_focus_owner()
	if not _should_send_bomb_input(event, focus_owner): return
	bomb_sequence += 1
	connection.send_place_bomb(scene_state.membership, str(bomb_sequence))

func _should_send_bomb_input(event: InputEvent, focus_owner: Control) -> bool:
	# 文本编辑控件应优先接收空格，避免输入地址或票据时意外触发战斗操作。
	if not (event is InputEventKey) or not event.pressed or event.echo or event.keycode != KEY_SPACE:
		return false
	if focus_owner is LineEdit or focus_owner is TextEdit:
		return false
	return scene_state.can_place_bomb()

func _process(delta: float) -> void:
	if not scene_state.entered: return
	input_elapsed += delta
	heartbeat_elapsed += delta
	var direction := Vector2i.ZERO
	if Input.is_key_pressed(KEY_A) or Input.is_key_pressed(KEY_LEFT): direction.x -= 1
	if Input.is_key_pressed(KEY_D) or Input.is_key_pressed(KEY_RIGHT): direction.x += 1
	if Input.is_key_pressed(KEY_W) or Input.is_key_pressed(KEY_UP): direction.y -= 1
	if Input.is_key_pressed(KEY_S) or Input.is_key_pressed(KEY_DOWN): direction.y += 1
	if direction != last_direction and direction == Vector2i.ZERO:
		_send_direction(Vector2i.ZERO)
		input_elapsed = 0.0
	elif input_elapsed >= 0.05 and direction != Vector2i.ZERO:
		_send_direction(direction)
		input_elapsed = 0.0
	if heartbeat_elapsed >= 1.0:
		connection.send_heartbeat_for_generation(scene_state.membership, scene_state.membership_generation, scene_state.stream_seq)
		heartbeat_elapsed = 0.0
	last_direction = direction

func _send_direction(direction: Vector2i) -> void:
	input_sequence += 1
	connection.send_move(scene_state.membership, str(input_sequence), direction.x, direction.y)

func _notification(what: int) -> void:
	if what == NOTIFICATION_APPLICATION_FOCUS_OUT: _stop_movement()

func _on_focus_lost() -> void:
	_stop_movement()

func _stop_movement() -> void:
	if scene_state.entered and last_direction != Vector2i.ZERO:
		_send_direction(Vector2i.ZERO)
	last_direction = Vector2i.ZERO
	input_elapsed = 0.0

func _on_connection_state(value: String) -> void:
	status_label.text = value
	if value == "场景中": entering_room = false
	if value == "登录成功，但主动推送不可用":
		error_label.text = "此连接未协商场景推送，无法进入共享场景。请重新连接支持推送的服务端。"
	if value in ["已断开", "连接失败"]:
		entering_room = false
		_clear_rooms()
		_clear_leaderboard()
		scene_state.reset_for_reconnect()
		_refresh_scene()
	else:
		_refresh_room_controls()

func _on_connection_failed(message: String) -> void:
	error_label.text = message

func _on_authenticated(_id: String) -> void:
	error_label.text = ""
	_clear_leaderboard()

func _clear_leaderboard() -> void:
	# 榜单属于登录身份的区服；重新认证后必须重新查询，不能沿用旧区服内容。
	leaderboard_label.text = LEADERBOARD_PLACEHOLDER

func _on_response(envelope: Dictionary) -> void:
	var command := int(envelope.command)
	if int(envelope.code) != 0:
		if command == 1009008:
			_clear_rooms()
			error_label.text = str(envelope.decoded_body.get("error", "房间列表刷新失败，已清除旧列表。"))
			_refresh_room_controls()
			return
		if command == 1009003:
			if _is_current_heartbeat(envelope):
				_recover_from_heartbeat_failure(str(envelope.decoded_body.get("error", "场景心跳失败")))
			return
		if command == 1009001:
			entering_room = false
			_refresh_room_controls()
		error_label.text = str(envelope.decoded_body.get("error", "服务端返回错误"))
		return
	if command == 1009001:
		if scene_state.enter_succeeded(connection.player_id, envelope.decoded_body):
			entering_room = false
			connection.confirm_scene_entered()
			bomb_sequence = 0
			scene_view.local_player_id = scene_state.local_player_id
			_refresh_scene()
		else:
			entering_room = false
			connection.cancel_scene_entry()
			error_label.text = "场景入场响应无效"
		_refresh_room_controls()
	elif command == 1009003 and not bool(envelope.decoded_body.get("accepted", false)):
		if _is_current_heartbeat(envelope):
			_recover_from_heartbeat_failure("场景成员关系已失效，请重新进入场景。")
	elif command == 1009003 and _is_current_heartbeat(envelope):
		if scene_state.heartbeat_is_behind(str(envelope.decoded_body.get("latest_seq", "0")), str(envelope.get("_membership", ""))):
			if connection.request_snapshot(scene_state.membership, scene_state.membership_generation) < 0:
				error_label.text = "AOI 同步落后，完整快照请求未发送；下次心跳将重试。"
	elif command == 1009005:
		if scene_state.entered and str(envelope.get("_membership", "")) == scene_state.membership and int(envelope.get("_membership_generation", -1)) == scene_state.membership_generation:
			var result: Dictionary = envelope.decoded_body
			var snapshot: Dictionary = result.get("snapshot", {})
			if not snapshot.is_empty() and scene_state.apply_snapshot(snapshot):
				error_label.text = ""
				_refresh_scene()
			else:
				error_label.text = "完整 AOI 快照无效，等待下一次心跳重试。"
	elif command == 1009004:
		entering_room = false
		scene_state.reset_for_reconnect()
		_refresh_scene()
		_refresh_room_controls()
	elif command == 1009007:
		var entries: Array = envelope.decoded_body.get("entries", [])
		var lines := ["胜场榜（同区服前十）"]
		for index in range(entries.size()):
			lines.append("%d. 玩家 %s　%d 胜" % [index + 1, entries[index].player_id, entries[index].wins])
		if entries.is_empty(): lines.append("暂无上榜玩家")
		leaderboard_label.text = "\n".join(lines)
	elif command == 1009008:
		if envelope.decoded_body.is_empty():
			_clear_rooms()
			error_label.text = "房间列表响应无效，已清除旧列表。"
		else:
			_show_rooms(envelope.decoded_body.get("rooms", []))
			error_label.text = "" if not rooms.is_empty() else "当前没有可用房间。"

func _recover_from_heartbeat_failure(message: String) -> void:
	_stop_movement()
	scene_state.reset_for_reconnect()
	heartbeat_elapsed = 0.0
	connection.release_stale_scene_membership()
	error_label.text = "%s 可重新进入场景。" % message
	_refresh_scene()

func _is_current_heartbeat(envelope: Dictionary) -> bool:
	return scene_state.entered \
		and str(envelope.get("_membership", "")) == scene_state.membership \
		and int(envelope.get("_membership_generation", -1)) == scene_state.membership_generation

func _on_push(envelope: Dictionary) -> void:
	if scene_state.apply_push(envelope.decoded_body):
		_refresh_scene()
	elif scene_state.needs_resync:
		if connection.request_snapshot(scene_state.membership, scene_state.membership_generation) < 0:
			error_label.text = "AOI 序号或区块修订不连续，完整快照请求未发送。"

func _refresh_scene() -> void:
	count_label.text = "人数：%d" % scene_state.players.size()
	_refresh_room_controls()
	leave_button.disabled = not scene_state.entered
	if scene_state.entered:
		battle_label.text = "%s　血量：%d　炸弹：%d%s" % [scene_state.status, scene_state.players.get(scene_state.local_player_id, {}).get("hp", 0), _owned_bomb_count(), _rules_summary()]
		var view_data: Dictionary = scene_state.current_snapshot.duplicate(true)
		view_data["players"] = scene_state.players.values()
		view_data["players_by_id"] = scene_state.players
		view_data["bombs_by_id"] = scene_state.bombs
		view_data["chunks"] = scene_state.chunks
		view_data["blast_chunks"] = scene_state.blast_chunks
		scene_view.apply_snapshot(view_data)
	else:
		battle_label.text = "等待进入场景"
		scene_view.apply_snapshot({})

func _owned_bomb_count() -> int:
	var total := 0
	for bomb in scene_state.current_snapshot.get("bombs", []):
		if str(bomb.get("owner_id", "0")) == scene_state.local_player_id: total += 1
	return total

func _rules_summary() -> String:
	var rules: Dictionary = scene_state.current_snapshot.get("rules", {})
	if rules.is_empty(): return ""
	return "\n规则 %s：引信 %.1f 秒 / 上限 %d 枚 / 伤害 %d / 初始 HP %d" % [str(rules.get("config_version", "未知版本")), float(rules.get("fuse_ms", 0)) / 1000.0, int(rules.get("max_bombs", 0)), int(rules.get("damage", 0)), int(rules.get("initial_hp", 0))]
