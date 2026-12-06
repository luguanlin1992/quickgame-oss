extends SceneTree

const TicketScript = preload("res://scripts/login_ticket.gd")
var failures := 0

func _initialize() -> void:
	call_deferred("_run")

func _run() -> void:
	var fixture_path := OS.get_environment("GAME_GODOT_TICKET_FIXTURE")
	var file := FileAccess.open(fixture_path, FileAccess.READ)
	check(file != null, "Go 票据 fixture 必须可读取")
	if file == null:
		quit(1)
		return
	var fixture: Dictionary = JSON.parse_string(file.get_as_text())
	file.close()
	var key := str(fixture.key)
	var now := int(fixture.now)
	var ticket := TicketScript.sign_ticket(key, str(fixture.player), fixture.realm, now)
	check(not ticket.is_empty(), "最大正 int64 玩家 ID 应可签发")
	var verified := TicketScript.verify_ticket(ticket, key, now)
	check(verified.ok, "GDScript 票据应能通过自身格式校验")
	check(verified.claims.player == "9223372036854775807", "玩家 ID 必须以十进制字符串保真")
	check(TicketScript.verify_ticket(str(fixture.token), key, now).ok, "GDScript 应能校验 Go 签发票据")
	fixture["godot_token"] = ticket
	fixture["godot_small_token"] = TicketScript.sign_ticket(key, "001", "0004294967295", now)
	check(not fixture.godot_small_token.is_empty(), "带前导零的合法身份应规范化后签发")
	check(TicketScript.sign_ticket(key, "0000", "1", now).is_empty(), "全零玩家 ID 必须拒绝")
	check(TicketScript.sign_ticket(key, "1", "0000", now).is_empty(), "全零区服 ID 必须拒绝")
	check(TicketScript.sign_ticket(key, "000" + str(fixture.player), "000" + fixture.realm, now) == ticket, "带多个前导零的 int64/u32 最大值应规范化为同一票据")
	var output := FileAccess.open(fixture_path, FileAccess.WRITE)
	output.store_string(JSON.stringify(fixture))
	output.close()
	check(TicketScript.sign_ticket(key, "18446744073709551616", "1", now).is_empty(), "越界 int64 玩家 ID 必须拒绝")
	check(TicketScript.sign_ticket(key, "9223372036854775807x", "1", now).is_empty(), "非十进制玩家 ID 必须拒绝")
	check(TicketScript.sign_ticket(key, "0", "1", now).is_empty(), "零玩家 ID 必须拒绝")
	check(TicketScript.sign_ticket(key, "1", "0", now).is_empty(), "零区服必须拒绝")
	check(TicketScript.sign_ticket("short", "1", "1", now).is_empty(), "短密钥必须拒绝")
	check(not TicketScript.verify_ticket(ticket, key, now + 300).ok, "票据过期时必须拒绝")
	if failures > 0:
		printerr("ticket_test: FAIL (%d)" % failures)
		quit(1)
	else:
		print("ticket_test: PASS")
		quit(0)

func check(condition: bool, message: String) -> void:
	if not condition:
		push_error(message)
		failures += 1
