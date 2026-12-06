extends RefCounted

const DOMAIN := "game-login-v1:"
const MAX_UINT32 := "4294967295"
const MAX_PLAYER_ID := "9223372036854775807"

# 生成与 auth.Signer 相同的 5 分钟票据；玩家 ID 只做十进制字符串校验，避免浮点精度损失。
static func sign_ticket(key: String, player_id: String, realm_id: String, now: int) -> String:
	var player := _normalize_decimal(player_id, MAX_PLAYER_ID)
	var realm := _normalize_decimal(realm_id, MAX_UINT32)
	if key.to_utf8_buffer().size() < 32 or player.is_empty() or player == "0" or realm.is_empty() or realm == "0" or now < 0:
		return ""
	var payload_json := '{"v":1,"realm":%s,"player":%s,"iat":%d,"exp":%d}' % [realm, player, now, now + 300]
	var payload := Marshalls.raw_to_base64(payload_json.to_utf8_buffer()).trim_suffix("=").replace("+", "-").replace("/", "_")
	var mac := Crypto.new().hmac_digest(HashingContext.HASH_SHA256, key.to_utf8_buffer(), (DOMAIN + payload).to_utf8_buffer())
	return payload + "." + Marshalls.raw_to_base64(mac).trim_suffix("=").replace("+", "-").replace("/", "_")

# 校验互操作样本时从原始 JSON 文本提取 player，不能让 JSON 数字解析器舍入完整 int64。
static func verify_ticket(token: String, key: String, now: int) -> Dictionary:
	var parts := token.split(".")
	if parts.size() != 2 or token.length() > 2048 or key.to_utf8_buffer().size() < 32:
		return {"ok": false, "claims": {}}
	var payload_bytes := _decode_base64url(parts[0])
	var signature := _decode_base64url(parts[1])
	if payload_bytes.is_empty() or signature.size() != 32:
		return {"ok": false, "claims": {}}
	var expected := Crypto.new().hmac_digest(HashingContext.HASH_SHA256, key.to_utf8_buffer(), (DOMAIN + parts[0]).to_utf8_buffer())
	if not expected == signature:
		return {"ok": false, "claims": {}}
	var payload := payload_bytes.get_string_from_utf8()
	var player_match := RegEx.new()
	player_match.compile('"player":([0-9]+)')
	var matches := player_match.search(payload)
	var parser := JSON.new()
	if parser.parse(payload) != OK or matches == null:
		return {"ok": false, "claims": {}}
	var claims: Dictionary = parser.data
	var player := _normalize_decimal(matches.get_string(1), MAX_PLAYER_ID)
	var realm := int(claims.get("realm", 0))
	var issued := int(claims.get("iat", -1))
	var expires := int(claims.get("exp", 0))
	if claims.get("v") != 1 or player.is_empty() or player == "0" or realm < 1 or realm > 4294967295 or issued < 0 or issued > now or expires <= now or expires <= issued or expires - issued > 86400:
		return {"ok": false, "claims": {}}
	claims["player"] = player
	return {"ok": true, "claims": claims}

static func _normalize_decimal(raw: String, maximum: String) -> String:
	if raw.is_empty(): return ""
	for index in raw.length():
		if raw.unicode_at(index) < 48 or raw.unicode_at(index) > 57: return ""
	var value := raw
	while value.length() > 1 and value.begins_with("0"):
		value = value.substr(1)
	if value.length() > maximum.length() or (value.length() == maximum.length() and value > maximum): return ""
	return value

static func _decode_base64url(value: String) -> PackedByteArray:
	var normalized := value.replace("-", "+").replace("_", "/")
	while normalized.length() % 4 != 0: normalized += "="
	return Marshalls.base64_to_raw(normalized)
