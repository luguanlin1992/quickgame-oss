extends Node
class_name SceneConnection

signal response_received(envelope: Dictionary)
signal push_received(envelope: Dictionary)
signal connection_failed(message: String)
signal state_changed(state: String)
signal authenticated(player_id: String)

const Protocol = preload("res://scripts/scene_protocol.gd")
const MAX_FRAME := 262144
const REQUEST_TIMEOUT_MS := 5000
const ROOM_LIST_TIMEOUT_MS := 4500
const MAX_PENDING_REQUESTS := 128
const PUSH_SCENE_SNAPSHOT := 5002
const PUSH_SCENE_PATCH := 5003

var peer: StreamPeerTCP
var status := "已断开"
var request_timeout_ms := REQUEST_TIMEOUT_MS
var send_budget_bytes := 65536
var max_send_queue_bytes := 1048576
var max_send_queue_frames := 16
var request_id := 0
var player_id := "0"
var push_enabled := false
var _frame_buffer := PackedByteArray()
var _pending: Dictionary = {}
var _expired_room_requests: Dictionary = {}
var _connect_deadline := 0
var _ticket := ""
var _reading := false
var _send_queue: Array[PackedByteArray] = []
var _send_offset := 0
var _send_queued_bytes := 0

func connect_to_demo(host: String, port: int, ticket: String) -> void:
	disconnect_from_demo()
	if not _is_loopback(host) or port < 1 or port > 65535 or ticket.is_empty():
		_fail("仅允许连接回环地址，且端口和票据必须有效")
		return
	peer = StreamPeerTCP.new()
	var err := peer.connect_to_host(host, port)
	if err != OK:
		_fail("连接初始化失败: %s" % error_string(err))
		return
	peer.set_no_delay(true)
	_ticket = ticket
	_connect_deadline = Time.get_ticks_msec() + request_timeout_ms
	request_id = 0
	player_id = "0"
	push_enabled = false
	_frame_buffer.clear()
	_pending.clear()
	_expired_room_requests.clear()
	_set_status("连接中")

func request(command: int, body: PackedByteArray, timeout_ms: int = 0) -> int:
	if peer == null or peer.get_status() != StreamPeerTCP.STATUS_CONNECTED or status not in ["登录中", "已登录", "场景中"] or (status == "登录中" and command != 1):
		_fail("连接尚未完成登录")
		return -1
	if _pending.size() >= MAX_PENDING_REQUESTS:
		_fail("在途请求数量超限")
		return -1
	if request_id >= 9223372036854775807:
		_fail("请求编号耗尽，请重新连接")
		return -1
	var id := request_id + 1
	var envelope := {"protocol_version": 1, "command": command, "request_id": str(id), "kind": 1, "body": body}
	var payload: PackedByteArray = Protocol.encode_envelope(envelope)
	if payload.is_empty() or payload.size() > MAX_FRAME:
		_fail("请求帧超出限制")
		return -1
	var frame := PackedByteArray([payload.size() >> 24 & 255, payload.size() >> 16 & 255, payload.size() >> 8 & 255, payload.size() & 255])
	frame.append_array(payload)
	if _send_queue.size() >= max_send_queue_frames or _send_queued_bytes + frame.size() > max_send_queue_bytes:
		_fail("发送队列已满，连接已重置")
		return -1
	request_id = id
	var effective_timeout := timeout_ms if timeout_ms > 0 else request_timeout_ms
	_pending[str(id)] = {"command": command, "deadline": Time.get_ticks_msec() + effective_timeout}
	_send_queue.append(frame)
	_send_queued_bytes += frame.size()
	return id

func disconnect_from_demo() -> void:
	if peer != null:
		var closing_peer := peer
		peer = null
		closing_peer.disconnect_from_host()
	_frame_buffer.clear()
	_pending.clear()
	_expired_room_requests.clear()
	_send_queue.clear()
	_send_offset = 0
	_send_queued_bytes = 0
	player_id = "0"
	push_enabled = false
	_ticket = ""
	request_id = 0
	_connect_deadline = 0
	_reading = false
	_set_status("已断开")

func enter_scene(sequence: String) -> int:
	if status != "已登录" or not push_enabled: return -1
	return request(1009001, Protocol.encode_enter_request(sequence))

func enter_room(sequence: String, room_id: String) -> int:
	if status != "已登录" or not push_enabled or room_id.is_empty(): return -1
	return request(1009001, Protocol.encode_enter_request(sequence, room_id))

func request_scene_rooms() -> int:
	if status not in ["已登录", "场景中"]: return -1
	return request(1009008, PackedByteArray(), ROOM_LIST_TIMEOUT_MS)

func leave_scene(membership: String) -> int:
	return request(1009004, Protocol.encode_leave_request(membership))

func send_move(membership: String, sequence: String, dx: int, dy: int) -> int:
	return request(1009002, Protocol.encode_move_request(membership, sequence, dx, dy))

func send_heartbeat(membership: String) -> int:
	return send_heartbeat_for_generation(membership, 0)

func send_heartbeat_for_generation(membership: String, membership_generation: int, last_applied_seq: String = "0") -> int:
	var id := request(1009003, Protocol.encode_heartbeat_request(membership, last_applied_seq))
	if id > 0:
		_pending[str(id)]["membership"] = membership
		_pending[str(id)]["membership_generation"] = membership_generation
		_pending[str(id)]["last_applied_seq"] = last_applied_seq
	return id

func confirm_scene_entered() -> void:
	if status == "已登录" and push_enabled:
		_set_status("场景中")

func cancel_scene_entry() -> void:
	# 只有已登录状态允许入场；该恢复也覆盖曾被旧响应切换的场景状态。
	if status == "场景中" and push_enabled:
		_set_status("已登录")

func request_snapshot(membership: String, membership_generation: int = 0) -> int:
	for key in _pending:
		if int(_pending[key].command) == 1009005 and str(_pending[key].get("membership", "")) == membership: return int(key)
	var id := request(1009005, Protocol.encode_snapshot_request(membership))
	if id > 0:
		_pending[str(id)]["membership"] = membership
		_pending[str(id)]["membership_generation"] = membership_generation
	return id

func send_place_bomb(membership: String, sequence: String) -> int:
	return request(1009006, Protocol.encode_place_bomb_request(membership, sequence))

func request_leaderboard() -> int:
	return request(1009007, PackedByteArray())

func release_stale_scene_membership() -> void:
	# 心跳拒绝或实例失效后，本地成员关系不可复用；保留已认证连接以允许重新入场。
	if peer != null and peer.get_status() == StreamPeerTCP.STATUS_CONNECTED and push_enabled:
		_set_status("已登录")

func _process(_delta: float) -> void:
	if peer == null: return
	var poll_error := peer.poll()
	if poll_error != OK:
		_fail("TCP 轮询失败: %s" % error_string(poll_error))
		return
	if peer == null: return
	var socket_status := peer.get_status()
	if socket_status == StreamPeerTCP.STATUS_ERROR or socket_status == StreamPeerTCP.STATUS_NONE:
		_fail("TCP 连接已关闭")
		return
	if status == "连接中" and Time.get_ticks_msec() >= _connect_deadline:
		_fail("TCP 连接超时")
		return
	if socket_status == StreamPeerTCP.STATUS_CONNECTED and status == "连接中":
		_connect_deadline = 0
		_set_status("登录中")
		if request(1, Protocol.encode_login(_ticket)) < 0: return
		_ticket = ""
	if socket_status != StreamPeerTCP.STATUS_CONNECTED or _reading: return
	if not _flush_send_queue(): return
	if peer == null: return
	_reading = true
	while peer != null and peer.get_available_bytes() > 0:
		var capacity := MAX_FRAME + 4 - _frame_buffer.size()
		if capacity <= 0:
			_reading = false
			_fail("接收缓存超出限制")
			return
		var amount := mini(peer.get_available_bytes(), capacity)
		var received: Array = peer.get_partial_data(amount)
		if received[0] == ERR_BUSY:
			break
		if received[0] != OK:
			_reading = false
			_fail("读取 TCP 数据失败")
			return
		_frame_buffer.append_array(received[1])
		if not _consume_frames():
			_reading = false
			if peer != null: _fail("收到格式错误的协议帧")
			return
	_reading = false
	process_request_timeouts(Time.get_ticks_msec())

func process_request_timeouts(now: int) -> void:
	for key in _pending.keys():
		if now >= int(_pending[key].deadline):
			if int(_pending[key].command) == 1009008:
				_pending.erase(key)
				_expired_room_requests[key] = true
				while _expired_room_requests.size() > MAX_PENDING_REQUESTS:
					_expired_room_requests.erase(_expired_room_requests.keys()[0])
				response_received.emit({"command": 1009008, "code": -1, "message": "房间列表请求超时", "decoded_body": {"error": "房间列表请求超时"}})
				continue
			_fail("请求超时，连接已重置")
			return

func _consume_frames() -> bool:
	var decoded := Protocol.decode_tcp_frames(_frame_buffer)
	if not decoded.ok: return false
	_frame_buffer = decoded.buffer
	for payload in decoded.frames:
		var envelope: Dictionary = Protocol.decode_envelope(payload)
		if envelope.is_empty() or int(envelope.protocol_version) != 1: return false
		if int(envelope.kind) == 3:
			if not push_enabled or str(envelope.request_id) != "0" or int(envelope.code) != 0 or int(envelope.command) not in [PUSH_SCENE_SNAPSHOT, PUSH_SCENE_PATCH]: return false
			var decoded_push := Protocol.decode_patch_push(envelope.body) if int(envelope.command) == PUSH_SCENE_PATCH else Protocol.decode_push(envelope.body)
			if decoded_push.is_empty(): return false
			envelope["decoded_body"] = decoded_push
			push_received.emit(envelope)
			if peer == null: return false
			continue
		if int(envelope.kind) != 2: return false
		var key := str(envelope.request_id)
		if not _pending.has(key):
			if _expired_room_requests.has(key):
				_expired_room_requests.erase(key)
				continue
			return false
		var pending: Dictionary = _pending[key]
		if int(envelope.command) != int(pending.command): return false
		_pending.erase(key)
		if int(envelope.command) in [1009003, 1009005]:
			envelope["_membership"] = str(pending.get("membership", ""))
			envelope["_membership_generation"] = int(pending.get("membership_generation", 0))
		if int(envelope.command) == 1009003:
			envelope["_last_applied_seq"] = str(pending.get("last_applied_seq", "0"))
		if int(envelope.code) != 0:
			envelope["decoded_body"] = {"error": str(envelope.message), "code": int(envelope.code)}
			if int(envelope.command) == 1:
				response_received.emit(envelope)
				_fail("登录失败: %s" % str(envelope.message))
				return false
		else:
			envelope["decoded_body"] = _decode_response(int(envelope.command), envelope.body)
			if int(envelope.command) == 1:
				if envelope.decoded_body.is_empty(): return false
				player_id = str(envelope.decoded_body.player_id)
				push_enabled = bool(envelope.decoded_body.push_enabled)
				_set_status("已登录" if push_enabled else "登录成功，但主动推送不可用")
				authenticated.emit(player_id)
			elif int(envelope.command) == 1009004 and int(envelope.code) == 0:
				_set_status("已登录")
		response_received.emit(envelope)
		if peer == null: return false
	return true

func _flush_send_queue() -> bool:
	var budget := maxi(0, send_budget_bytes)
	while peer != null and not _send_queue.is_empty() and budget > 0:
		var frame: PackedByteArray = _send_queue[0]
		var available := mini(frame.size() - _send_offset, budget)
		if available <= 0: break
		var chunk := frame.slice(_send_offset, _send_offset + available)
		var sent: Array = peer.put_partial_data(chunk)
		if sent[0] == ERR_BUSY: return true
		if sent[0] != OK:
			_fail("发送 TCP 数据失败: %s" % error_string(sent[0]))
			return false
		var count := int(sent[1])
		if count < 0 or count > available:
			_fail("TCP 返回无效的部分写入长度")
			return false
		if count == 0: break
		_send_offset += count
		_send_queued_bytes -= count
		budget -= count
		if _send_offset == frame.size():
			_send_queue.pop_front()
			_send_offset = 0
	return peer != null

func _decode_response(command: int, body: PackedByteArray) -> Dictionary:
	if command == 1:
		var decoded := Protocol.decode_login_response(body)
		return decoded
	if command == 1009001: return Protocol.decode_enter_response(body)
	if command == 1009002: return Protocol.decode_move_response(body)
	if command == 1009003: return Protocol.decode_heartbeat_response(body)
	if command == 1009004: return Protocol.decode_leave_response(body)
	if command == 1009005: return Protocol.decode_snapshot_response(body)
	if command == 1009006: return Protocol.decode_place_bomb_response(body)
	if command == 1009007: return Protocol.decode_leaderboard_response(body)
	if command == 1009008: return Protocol.decode_scene_rooms_response(body)
	return {"raw_body": body}

func _is_loopback(host: String) -> bool:
	var value := host.strip_edges()
	if value == "::1": return true
	var octets := value.split(".")
	if octets.size() != 4: return false
	for octet in octets:
		if octet.is_empty() or octet.length() > 3 or (octet.length() > 1 and octet.begins_with("0")):
			return false
		for i in range(octet.length()):
			var digit := octet.unicode_at(i)
			if digit < 48 or digit > 57: return false
		if int(octet) > 255: return false
	return int(octets[0]) == 127

func _set_status(value: String) -> void:
	status = value
	state_changed.emit(value)

func _fail(message: String) -> void:
	connection_failed.emit(message)
	disconnect_from_demo()
	_set_status("连接失败")
