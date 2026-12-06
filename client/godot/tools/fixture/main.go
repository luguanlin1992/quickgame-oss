// fixture 生成供 Godot headless 测试消费的 protobuf 黄金样本。
package main

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"os"
	"strconv"
	"time"

	gamev1 "example.local/demo/gen/client/v1"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire"
	"google.golang.org/protobuf/proto"
)

type envelopeFixture struct {
	Hex       string `json:"hex"`
	RequestID string `json:"request_id"`
}
type rawFixture struct {
	Hex string `json:"hex"`
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "ticket" {
		ticketFixture(false)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "verify-ticket" {
		ticketFixture(true)
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "verify" {
		verify()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "verify-fixture" {
		verifyFixture()
		return
	}
	unknown := protowireTag(99, 0)
	unknown = appendVarint(unknown, 7)
	items := []envelopeFixture{}
	var frames bytes.Buffer
	for _, id := range []uint64{9007199254740993, ^uint64(0)} {
		msg := &fw.Envelope{ProtocolVersion: 1, Command: 1009002, RequestId: id, Kind: fw.Kind_KIND_REQUEST, Body: []byte{0x10, 0x01}}
		msg.ProtoReflect().SetUnknown(unknown)
		must(wire.Write(&frames, msg, 256<<10))
		b, err := proto.MarshalOptions{Deterministic: true}.Marshal(msg)
		must(err)
		items = append(items, envelopeFixture{Hex: hex(b), RequestID: uint64String(id)})
	}
	scene := &gamev1.SceneSnapshot{InstanceId: "instance-A", RealmId: 1, SceneId: 1, Version: ^uint64(0), MapWidth: 1024, MapHeight: 768, MoveSpeed: 180, Players: []*gamev1.ScenePlayer{{PlayerId: int64(^uint64(0) >> 1), Generation: 9007199254740993, X: 1.25, Y: -2.5}}}
	scene.ProtoReflect().SetUnknown(unknown)
	sceneBytes, err := proto.MarshalOptions{Deterministic: true}.Marshal(scene)
	must(err)
	patch := &gamev1.ScenePatch{
		InstanceId: "instance-A", BaseSeq: 4, StreamSeq: 5,
		ChunksEntered:      []*gamev1.SceneMapChunk{{X: 1, Y: 1, Width: 2, Height: 3, Revision: 9, Tiles: []byte{0, 1, 2, 0, 1, 2}}},
		TileChanges:        []*gamev1.SceneTileChange{{X: 17, Y: 18, Tile: 2, Revision: 10}},
		BlastChunksChanged: []*gamev1.SceneBlastChunk{{X: 1, Y: 1, Width: 2, Height: 3, ExpiresAtUnixMsLe: encodeBlastTimes([]uint64{100, 200, 300, 400, 500, 600})}},
		PlayersChanged:     []*gamev1.ScenePlayerChange{{PlayerId: 42, Hp: proto.Uint32(0), Participating: proto.Bool(false)}},
		PlayersLeft:        []int64{42, 9007199254740993},
	}
	must(validateScenePatch(patch))
	patchBytes, err := proto.MarshalOptions{Deterministic: true}.Marshal(patch)
	must(err)
	var decodedPatch gamev1.ScenePatch
	must(proto.Unmarshal(patchBytes, &decodedPatch))
	must(validateScenePatch(&decodedPatch))
	moveBytes, err := proto.MarshalOptions{Deterministic: true}.Marshal(&gamev1.SceneMoveRequest{Membership: "m-1", InputSequence: 9007199254740993, DirectionX: -1, DirectionY: 1})
	must(err)
	defaultBytes, err := proto.MarshalOptions{Deterministic: true}.Marshal(&gamev1.SceneHeartbeatResponse{})
	must(err)
	out := struct {
		Envelopes []envelopeFixture `json:"envelopes"`
		Frames    rawFixture        `json:"frames"`
		Scene     rawFixture        `json:"scene"`
		Patch     rawFixture        `json:"patch"`
		Move      rawFixture        `json:"move"`
		Default   rawFixture        `json:"default"`
		Malformed []string          `json:"malformed"`
	}{items, rawFixture{hex(frames.Bytes())}, rawFixture{hex(sceneBytes)}, rawFixture{hex(patchBytes)}, rawFixture{hex(moveBytes)}, rawFixture{hex(defaultBytes)}, []string{"80", "ffffffffffffffffff02", "0f"}}
	b, err := json.MarshalIndent(out, "", "  ")
	must(err)
	must(os.WriteFile("godot/tests/fixtures.json", b, 0644))
}

// ticketFixture 以固定测试密钥和时间验证 Go 与 Godot 的票据格式互通。
func ticketFixture(verify bool) {
	path := os.Getenv("GAME_GODOT_TICKET_FIXTURE")
	if path == "" {
		panic("GAME_GODOT_TICKET_FIXTURE 未设置")
	}
	const key = "0123456789abcdef0123456789abcdef"
	const player = "9223372036854775807"
	const realm = 4294967295
	const now = 1800000000
	if !verify {
		signer, err := auth.New([]byte(key), realm)
		must(err)
		id, err := strconv.ParseInt(player, 10, 64)
		must(err)
		token, err := signer.Sign(id, time.Unix(now, 0), 5*time.Minute)
		must(err)
		b, err := json.Marshal(struct {
			Key    string `json:"key"`
			Token  string `json:"token"`
			Player string `json:"player"`
			Realm  string `json:"realm"`
			Now    string `json:"now"`
		}{key, token, player, strconv.FormatUint(uint64(realm), 10), strconv.FormatInt(now, 10)})
		must(err)
		must(os.WriteFile(path, b, 0600))
		must(os.Chmod(path, 0600))
		return
	}
	var fixture struct {
		Key             string `json:"key"`
		Token           string `json:"token"`
		Player          string `json:"player"`
		Realm           string `json:"realm"`
		Now             string `json:"now"`
		GodotToken      string `json:"godot_token"`
		GodotSmallToken string `json:"godot_small_token"`
	}
	b, err := os.ReadFile(path)
	must(err)
	must(json.Unmarshal(b, &fixture))
	realmValue, err := strconv.ParseUint(fixture.Realm, 10, 32)
	must(err)
	nowValue, err := strconv.ParseInt(fixture.Now, 10, 64)
	must(err)
	signer, err := auth.New([]byte(fixture.Key), uint32(realmValue))
	must(err)
	for name, token := range map[string]string{"Go": fixture.Token, "Godot": fixture.GodotToken} {
		claims, err := signer.Verify(token, time.Unix(nowValue, 0))
		if err != nil || strconv.FormatInt(claims.PlayerID, 10) != fixture.Player || claims.RealmID != uint32(realmValue) {
			panic(name + " 票据未通过 Go 验证或身份不匹配")
		}
	}
	smallClaims, err := signer.Verify(fixture.GodotSmallToken, time.Unix(nowValue, 0))
	if err != nil || smallClaims.PlayerID != 1 || smallClaims.RealmID != uint32(realmValue) {
		panic("Godot 前导零票据未规范化为合法身份")
	}
	println("Go/Godot ticket interoperability: PASS (int64 玩家上限、uint32 最大区服)")
}

func verify() {
	var fixtures struct {
		Envelopes []envelopeFixture `json:"envelopes"`
		Frames    rawFixture        `json:"frames"`
		Scene     rawFixture        `json:"scene"`
		Patch     rawFixture        `json:"patch"`
		Move      rawFixture        `json:"move"`
		Default   rawFixture        `json:"default"`
	}
	readJSON("godot/tests/fixtures.json", &fixtures)
	var result struct {
		Envelopes []rawFixture `json:"envelopes"`
		Scene     rawFixture   `json:"scene"`
		Patch     rawFixture   `json:"patch"`
		Move      rawFixture   `json:"move"`
		Default   rawFixture   `json:"default"`
	}
	readJSON("godot/tests/godot_result.json", &result)
	if fixtures.Patch.Hex == "" {
		panic("ScenePatch 黄金样本缺失")
	}
	if len(result.Envelopes) != len(fixtures.Envelopes) {
		panic("Envelope fixture 数量不匹配")
	}
	for i := range fixtures.Envelopes {
		if result.Envelopes[i].Hex != fixtures.Envelopes[i].Hex {
			panic("Envelope 字节往返不匹配")
		}
	}
	if result.Scene.Hex != fixtures.Scene.Hex {
		panic("SceneSnapshot 字节往返不匹配")
	}
	if result.Patch.Hex == "" || result.Patch.Hex != fixtures.Patch.Hex {
		panic("ScenePatch 字节往返不匹配")
	}
	if result.Default.Hex != fixtures.Default.Hex {
		panic("proto3 默认字段字节与 Go 不一致")
	}
	var move gamev1.SceneMoveRequest
	must(proto.Unmarshal(decodeHex(result.Move.Hex), &move))
	if move.DirectionX != -1 || move.InputSequence != 9007199254740993 {
		panic("SceneMoveRequest sint32/u64 校验失败")
	}
	var defaultResponse gamev1.SceneHeartbeatResponse
	must(proto.Unmarshal(decodeHex(result.Default.Hex), &defaultResponse))
	println("Go verifier: PASS (Envelope u64/unknown、Snapshot float/u64、Patch optional/区块、Move sint32、默认字段)")
}

// verifyFixture 独立校验已提交的 Go/Godot 共用黄金 Patch 样本，不依赖 Godot 运行结果文件。
func verifyFixture() {
	var fixtures struct {
		Patch rawFixture `json:"patch"`
	}
	readJSON("godot/tests/fixtures.json", &fixtures)
	if fixtures.Patch.Hex == "" {
		panic("ScenePatch 黄金样本缺失")
	}
	encoded := decodeHex(fixtures.Patch.Hex)
	var patch gamev1.ScenePatch
	must(proto.Unmarshal(encoded, &patch))
	must(validateScenePatch(&patch))
	reencoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(&patch)
	must(err)
	if hex(reencoded) != fixtures.Patch.Hex {
		panic("ScenePatch 黄金样本 Go 字节往返不一致")
	}
	if len(patch.ChunksEntered) != 1 || patch.ChunksEntered[0].Width != 2 || patch.ChunksEntered[0].Height != 3 || string(patch.ChunksEntered[0].Tiles) != string([]byte{0, 1, 2, 0, 1, 2}) {
		panic("ScenePatch 边缘区块或按行展开的 tiles 样本不匹配")
	}
	if len(patch.TileChanges) != 1 || patch.TileChanges[0].X != 17 || patch.TileChanges[0].Y != 18 {
		panic("SceneTileChange 全局格子坐标样本不匹配")
	}
	if len(patch.PlayersChanged) != 1 || patch.PlayersChanged[0].Hp == nil || *patch.PlayersChanged[0].Hp != 0 || patch.PlayersChanged[0].Participating == nil || *patch.PlayersChanged[0].Participating {
		panic("ScenePatch optional 零值/false presence 样本不匹配")
	}
	if len(patch.BlastChunksChanged) != 1 || binary.LittleEndian.Uint64(patch.BlastChunksChanged[0].ExpiresAtUnixMsLe) != 100 || binary.LittleEndian.Uint64(patch.BlastChunksChanged[0].ExpiresAtUnixMsLe[40:]) != 600 {
		panic("SceneBlastChunk 小端时间或行序样本不匹配")
	}
	println("ScenePatch fixture: PASS (Go 字节往返、边缘区块、行序、全局格坐标、小端爆炸时间、optional presence)")
}

// validateScenePatch 检查局部视图中格子负载的面积、行序数据长度和爆炸时间字节数。
func validateScenePatch(patch *gamev1.ScenePatch) error {
	for _, chunk := range patch.ChunksEntered {
		if chunk.Width == 0 || chunk.Height == 0 || chunk.Width > 16 || chunk.Height > 16 || len(chunk.Tiles) != int(chunk.Width*chunk.Height) {
			return fmt.Errorf("地图区块 (%d,%d) 尺寸与 tiles 字节数不一致", chunk.X, chunk.Y)
		}
	}
	for _, chunk := range patch.BlastChunksChanged {
		if chunk.Width == 0 || chunk.Height == 0 || chunk.Width > 16 || chunk.Height > 16 || len(chunk.ExpiresAtUnixMsLe) != int(chunk.Width*chunk.Height*8) {
			return fmt.Errorf("爆炸区块 (%d,%d) 尺寸与过期时间字节数不一致", chunk.X, chunk.Y)
		}
	}
	return nil
}

func encodeBlastTimes(values []uint64) []byte {
	encoded := make([]byte, len(values)*8)
	for index, value := range values {
		binary.LittleEndian.PutUint64(encoded[index*8:], value)
	}
	return encoded
}

func readJSON(path string, target any) {
	b, err := os.ReadFile(path)
	must(err)
	must(json.Unmarshal(b, target))
}
func decodeHex(s string) []byte {
	out := make([]byte, len(s)/2)
	for i := range out {
		var v byte
		for _, c := range []byte(s[i*2 : i*2+2]) {
			v = v*16 + hexDigit(c)
		}
		out[i] = v
	}
	return out
}
func hexDigit(c byte) byte {
	if c >= '0' && c <= '9' {
		return c - '0'
	}
	if c >= 'a' && c <= 'f' {
		return c - 'a' + 10
	}
	panic("invalid hex")
}

func protowireTag(field, wire uint64) []byte { return appendVarint(nil, field<<3|wire) }
func appendVarint(out []byte, v uint64) []byte {
	for v >= 0x80 {
		out = append(out, byte(v)|0x80)
		v >>= 7
	}
	return append(out, byte(v))
}
func hex(b []byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, len(b)*2)
	for i, v := range b {
		out[i*2], out[i*2+1] = digits[v>>4], digits[v&15]
	}
	return string(out)
}
func uint64String(v uint64) string {
	if v == 0 {
		return "0"
	}
	b := make([]byte, 0, 20)
	for v > 0 {
		b = append(b, byte('0'+v%10))
		v /= 10
	}
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
	return string(b)
}
func must(err error) {
	if err != nil {
		panic(err)
	}
}
