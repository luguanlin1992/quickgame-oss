extends SceneTree

const ConnectionScript = preload("res://scripts/scene_connection.gd")
const Protocol = preload("res://scripts/scene_protocol.gd")
const MainScript = preload("res://scripts/main.gd")

var failures := 0
var server := TCPServer.new()
var server_peer: StreamPeerTCP
var server_buffer := PackedByteArray()
var connection
var login_mode := "push"
var pause_server_read := false
var process_frames_seen := 0
var failures_seen: Array[String] = []
var responses: Array[Dictionary] = []

func _initialize() -> void:
	call_deferred("_run")

func _run() -> void:
	check(server.listen(0, "127.0.0.1") == OK, "本机测试对端必须能监听随机端口")
	if server.is_listening():
		connection = ConnectionScript.new()
		root.add_child(connection)
		connection.connection_failed.connect(func(message: String): failures_seen.append(message))
		connection.response_received.connect(func(envelope: Dictionary): responses.append(envelope))
		check(connection._is_loopback("127.0.0.1"), "必须允许合法 127/8 IPv4 字面量")
		check(connection._is_loopback("::1"), "必须允许 IPv6 回环字面量")
		check(not connection._is_loopback("127.0.0.1.example.com"), "不得把 127.* 域名当作回环 IP")
		check(not connection._is_loopback("127.999.0.1"), "不得接受无效 IPv4 地址")
		check(connection._decode_response(1009006, PackedByteArray([8, 1])).get("accepted", false), "放弹响应必须经过命令解码路由")
		check(connection._decode_response(1009007, PackedByteArray()).get("entries", []).is_empty(), "空榜单响应必须经过命令解码路由")
		var heartbeat_body := Protocol.encode_heartbeat_request("member-A", "9007199254740993")
		var heartbeat := Protocol.decode_heartbeat_request(heartbeat_body)
		check(heartbeat.get("membership", "") == "member-A" and heartbeat.get("last_applied_seq", "") == "9007199254740993", "心跳必须精确携带最后已应用序号")
		check(Protocol.decode_heartbeat_response(Protocol._u64_field(2, "12") + PackedByteArray([8, 1])).get("latest_seq", "") == "12", "心跳响应必须提供服务端最近已发序号")
		await _test_successful_login()
		await _test_push_gate()
		await _test_failed_login_cleanup()
		await _test_partial_send_timeout()
		connection.disconnect_from_demo()
		connection.queue_free()
		server.stop()
	if failures > 0:
		printerr("connection_test: FAIL (%d)" % failures)
		quit(1)
	else:
		print("connection_test: PASS")
		quit(0)

func _test_successful_login() -> void:
	login_mode = "push"
	_connect_client()
	var logged_in := await _until(func(): return connection.status == "已登录", 3000)
	check(logged_in, "真实 loopback TCP 必须完成 poll 建连和成功登录")
	check(not responses.is_empty() and int(responses.back().command) == 1, "成功登录响应必须经过唯一读循环分发")
	if logged_in:
		var enter_id: int = connection.enter_scene("1")
		check(enter_id > 0, "推送协商成功后应允许入场请求")
		var entered := await _until(func(): return not responses.is_empty() and int(responses.back().command) == 1009001, 1000)
		check(entered and connection.status == "已登录", "入场响应必须先交由场景状态验证，不得提前提交连接状态")
		connection.confirm_scene_entered()
		check(connection.status == "场景中", "场景状态接受快照后才能切换到场景中")
		await _test_heartbeat_recovery()
	connection.disconnect_from_demo()
	_reset_server_peer()

func _test_heartbeat_recovery() -> void:
	var main = MainScript.new()
	root.add_child(main)
	await process_frame
	main._show_rooms([{"room_id": "room-recovery", "name": "恢复测试房间", "member_count": 1}])
	var unused_connection = main.connection
	unused_connection.queue_free()
	main.connection = connection
	connection.state_changed.connect(main._on_connection_state)
	main.scene_state.entered = true
	main.scene_state.membership = "stale-membership"
	main.scene_state.instance_id = "mock-server"
	main.scene_state.version = "1"
	main.scene_state.players["42"] = {"player_id": "42"}
	main._on_response({"command": 1009003, "code": 2, "_membership": "stale-membership", "_membership_generation": main.scene_state.membership_generation, "decoded_body": {"error": "instance unavailable"}})
	check(not main.scene_state.entered and main.scene_state.membership.is_empty(), "心跳服务错误必须清除失效 membership")
	check(connection.status == "已登录" and not main.enter_button.disabled, "在线的已认证连接必须恢复到可重新入场状态")
	check(main.error_label.text.contains("可重新进入场景") and main.scene_state.players.is_empty(), "心跳恢复必须提示用户并清除旧玩家")
	main.queue_free()

func _test_push_gate() -> void:
	login_mode = "no_push"
	_connect_client()
	var authenticated_without_push := await _until(func(): return connection.status == "登录成功，但主动推送不可用", 3000)
	check(authenticated_without_push, "push_enabled=false 必须显示明确的推送不可用状态")
	check(connection.enter_scene("2") == -1, "未协商主动推送时必须拒绝入场")
	if authenticated_without_push:
		_send_server_envelope({"protocol_version": 1, "command": 5002, "request_id": "0", "kind": 3, "body": PackedByteArray()})
		var rejected := await _until(func(): return connection.status == "连接失败", 1000)
		check(rejected, "未协商主动推送时必须拒绝推送帧")
	connection.disconnect_from_demo()
	_reset_server_peer()

func _test_failed_login_cleanup() -> void:
	login_mode = "error"
	_connect_client()
	var rejected := await _until(func(): return connection.status == "连接失败", 3000)
	check(rejected, "错误登录响应必须关闭连接")
	check(connection.peer == null and connection._pending.is_empty(), "错误登录后必须释放 peer 并清空在途请求")
	_reset_server_peer()

func _test_partial_send_timeout() -> void:
	login_mode = "push"
	_connect_client()
	var logged_in := await _until(func(): return connection.status == "已登录", 3000)
	check(logged_in, "背压测试前必须先完成真实登录")
	if not logged_in:
		return
	pause_server_read = true
	connection.request_timeout_ms = 180
	connection.send_budget_bytes = 4096
	var body := PackedByteArray()
	body.resize(240 * 1024)
	body.fill(0x5a)
	var started := Time.get_ticks_msec()
	var request: int = connection.request(77, body)
	check(request > 0 and Time.get_ticks_msec() - started < 50, "背压下 request 必须快速入有界发送队列，不得阻塞 UI")
	await process_frame
	await process_frame
	check(connection._send_offset > 0 and connection._send_queued_bytes > 0, "单帧发送预算必须留下部分待发字节")
	var frames_before_timeout := process_frames_seen
	var timed_out := await _until(func(): return connection.status == "连接失败", 1500)
	check(timed_out and process_frames_seen - frames_before_timeout > 2, "请求超时期间主循环仍应持续推进并完成清理")
	check(connection.peer == null and connection._send_queue.is_empty(), "背压超时后连接和发送队列必须清理")
	pause_server_read = false
	_reset_server_peer()

func _connect_client() -> void:
	server_peer = null
	server_buffer.clear()
	pause_server_read = false
	connection.connect_to_demo("127.0.0.1", server.get_local_port(), "local-test-ticket")

func _reset_server_peer() -> void:
	if server_peer != null:
		server_peer.disconnect_from_host()
	server_peer = null
	server_buffer.clear()
	pause_server_read = false

func _until(predicate: Callable, timeout_ms: int) -> bool:
	var deadline := Time.get_ticks_msec() + timeout_ms
	while Time.get_ticks_msec() < deadline:
		await process_frame
		process_frames_seen += 1
		_pump_server()
		if predicate.call(): return true
	return false

func _pump_server() -> void:
	if server_peer == null and server.is_connection_available():
		server_peer = server.take_connection()
	if server_peer == null: return
	server_peer.poll()
	if server_peer.get_status() != StreamPeerTCP.STATUS_CONNECTED: return
	if pause_server_read: return
	var available := server_peer.get_available_bytes()
	if available <= 0: return
	var read: Array = server_peer.get_partial_data(available)
	if read[0] != OK: return
	server_buffer.append_array(read[1])
	var frames := Protocol.decode_tcp_frames(server_buffer)
	if not frames.ok: return
	server_buffer = frames.buffer
	for raw in frames.frames:
		var envelope: Dictionary = Protocol.decode_envelope(raw)
		if int(envelope.get("kind", 0)) != 1: continue
		if int(envelope.command) == 1: _respond_login(envelope)
		elif int(envelope.command) == 1009001: _respond_enter(envelope)

func _respond_login(request: Dictionary) -> void:
	if login_mode == "error":
		_send_server_envelope({"protocol_version": 1, "command": 1, "request_id": request.request_id, "kind": 2, "code": 2, "message": "unauthenticated"})
		return
	var body := PackedByteArray([8, 1, 16, 42, 24, 1])
	if login_mode == "push": body.append_array(PackedByteArray([32, 1]))
	_send_server_envelope({"protocol_version": 1, "command": 1, "request_id": request.request_id, "kind": 2, "body": body})

func _respond_enter(request: Dictionary) -> void:
	var snapshot := Protocol.encode_scene_snapshot({"instance_id": "mock-server", "realm_id": 1, "scene_id": 1, "version": "1", "map_width": 1024, "map_height": 768, "move_speed": 180.0, "players": []})
	var body := Protocol._string_field(1, "mock-membership") + Protocol._bytes_field(2, snapshot)
	_send_server_envelope({"protocol_version": 1, "command": 1009001, "request_id": request.request_id, "kind": 2, "body": body})

func _send_server_envelope(envelope: Dictionary) -> void:
	if server_peer == null: return
	var payload: PackedByteArray = Protocol.encode_envelope(envelope)
	var frame := PackedByteArray([payload.size() >> 24 & 255, payload.size() >> 16 & 255, payload.size() >> 8 & 255, payload.size() & 255])
	frame.append_array(payload)
	server_peer.put_data(frame)

func check(condition: bool, message: String) -> void:
	if not condition:
		push_error(message)
		failures += 1
