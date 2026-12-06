extends SceneTree

const MainScript = preload("res://scripts/main.gd")
var failures := 0

func _initialize() -> void:
	call_deferred("_run")

func _run() -> void:
	var main = MainScript.new()
	root.add_child(main)
	await process_frame
	check(main.host_edit.text == "127.0.0.1", "本机验收环境应预填 demo 回环地址")
	check(main.port_edit.text == "19001", "本机验收环境应预填 demo 端口")
	check(main.ticket_edit.text == "fixture-file-ticket", "短期票据应从临时文件读取并由密码字段遮挡")
	check(main.ticket_edit.secret, "票据输入必须保持密码显示")
	check(main.login_mode.selected == 0 and main.ticket_edit.visible, "默认应保留手动票据登录模式")
	main.leaderboard_label.text = "旧区服榜单"
	main._on_connection_state("已断开")
	check(main.leaderboard_label.text.contains("尚未查询") and not main.leaderboard_label.text.contains("旧区服榜单"), "断线后必须清除旧榜单内容")
	main.leaderboard_label.text = "旧区服榜单"
	main._on_authenticated("42")
	check(main.leaderboard_label.text.contains("尚未查询") and not main.leaderboard_label.text.contains("旧区服榜单"), "重新登录后必须清除旧榜单内容")
	main.scene_state.entered = true
	main.scene_state.local_player_id = "42"
	main.scene_state.status = "对局进行中"
	main.scene_state.players["42"] = {"player_id": "42", "hp": 80, "participating": true}
	main.scene_state.current_snapshot = {"rules": {"config_version": "cfg-7", "fuse_ms": 3000, "max_bombs": 4, "damage": 10, "initial_hp": 100}, "bombs": []}
	main._refresh_scene()
	for rule in ["cfg-7", "3", "4", "10", "100"]:
		check(main.battle_label.text.contains(rule), "对局状态栏必须显示规则属性：%s" % rule)
	var space := InputEventKey.new(); space.keycode = KEY_SPACE; space.pressed = true
	check(main._should_send_bomb_input(space, null), "存活参战且没有文本输入焦点时允许放弹按键")
	var line_focus := LineEdit.new()
	var text_focus := TextEdit.new()
	check(not main._should_send_bomb_input(space, line_focus), "LineEdit 获得焦点时空格必须作为文本输入")
	check(not main._should_send_bomb_input(space, text_focus), "TextEdit 获得焦点时空格必须作为文本输入")
	line_focus.free(); text_focus.free()
	main.login_mode.select(1)
	main._update_login_mode()
	check(not main.ticket_edit.visible and main.test_player_edit.get_parent().visible, "选择测试登录后应显示玩家与区服配置")
	check(main._test_ticket_error("", "1", "1").contains("GAME_AUTH_KEY"), "测试登录缺少密钥时应显示友好错误")
	var env_path := "res://tests/ticket-env-test.tmp"
	var env_physical_path := ProjectSettings.globalize_path(env_path)
	var env_file := FileAccess.open(env_physical_path, FileAccess.WRITE)
	env_file.store_string("GAME_TOKEN=dotenv-ticket\nUNRELATED=ignored\n")
	env_file.close()
	OS.set_environment("GAME_TOKEN", "environment-ticket")
	check(main._read_allowed_env(env_path, ["GAME_TOKEN"]).get("GAME_TOKEN") == "environment-ticket", "进程环境变量应优先于 .env_client")
	OS.unset_environment("GAME_TOKEN")
	check(main._read_allowed_env(env_path, ["GAME_TOKEN"]).get("GAME_TOKEN") == "dotenv-ticket", ".env_client 应只提供手动票据回退值")
	check(main._choose_manual_ticket("environment-ticket", "file-ticket", "dotenv-ticket") == "environment-ticket", "GAME_TOKEN 环境变量应优先于票据文件")
	check(main._choose_manual_ticket("", "file-ticket", "dotenv-ticket") == "file-ticket", "显式 GAME_TOKEN_FILE 应优先于 .env_client")
	check(main._choose_manual_ticket("", "", "dotenv-ticket") == "dotenv-ticket", ".env_client 应作为无其他票据时的回退")
	check(main._choose_manual_ticket("  ", "file-ticket", "dotenv-ticket") == "file-ticket", "纯空白环境票据应像 Go 客户端一样视为空值")
	main.manual_ticket_from_environment = true
	main.ticket_edit.clear()
	main.login_mode.select(1)
	main._update_login_mode()
	main._connect_clicked()
	check(main.error_label.text.contains("GAME_TOKEN") and main.error_label.text.contains("互斥"), "切换测试模式后即使密码框已清空也必须识别环境票据冲突")
	DirAccess.remove_absolute(env_physical_path)
	var project_env_path: String = MainScript.BUSINESS_CONFIG_DIR + ".godot-ticket-test-env-%d" % OS.get_process_id()
	var physical_env_path := ProjectSettings.globalize_path(project_env_path)
	var project_env := FileAccess.open(physical_env_path, FileAccess.WRITE)
	project_env.store_string("GAME_AUTH_KEY=fixture-key-only\nUNRELATED=ignored\n")
	project_env.close()
	check(main._read_allowed_env(project_env_path, ["GAME_AUTH_KEY"]).get("GAME_AUTH_KEY") == "fixture-key-only", "Godot 工程应可定位 demo 根目录 dotenv 文件")
	DirAccess.remove_absolute(physical_env_path)
	main.queue_free()
	if failures > 0:
		printerr("environment_test: FAIL (%d)" % failures)
		quit(1)
	else:
		print("environment_test: PASS")
		quit(0)

func check(condition: bool, message: String) -> void:
	if not condition:
		push_error(message)
		failures += 1
