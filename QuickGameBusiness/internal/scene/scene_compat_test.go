package scene

import (
	"encoding/binary"
	"fmt"
	"testing"

	gamev1 "example.local/demo/gen/client/v1"
	scenev1 "example.local/demo/gen/scene/v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestSceneSnapshotKeepsLegacyWireFieldsAndAddsUniqueFields(t *testing.T) {
	// 旧版仅包含字段 1-8；新版本必须继续按原编号解码这些字段。
	legacy := []byte{0x0a, 3, 'o', 'l', 'd', 0x10, 7, 0x18, 1, 0x20, 9, 0x28, 0x80, 0x08, 0x30, 0xe0, 0x05, 0x3d, 0, 0, 0x34, 0x43, 0x42, 0x0e, 0x08, 42, 0x10, 1, 0x1d, 0, 0, 0x80, 0x3f, 0x25, 0, 0, 0, 0x40}
	var snapshot gamev1.SceneSnapshot
	if err := proto.Unmarshal(legacy, &snapshot); err != nil {
		t.Fatal(err)
	}
	if snapshot.InstanceId != "old" || snapshot.RealmId != 7 || snapshot.SceneId != 1 || snapshot.Version != 9 || snapshot.MapWidth != 1024 || snapshot.MapHeight != 736 {
		t.Fatalf("legacy fields decoded incorrectly: instance=%q realm=%d scene=%d version=%d map=%dx%d", snapshot.InstanceId, snapshot.RealmId, snapshot.SceneId, snapshot.Version, snapshot.MapWidth, snapshot.MapHeight)
	}
	if len(snapshot.Players) != 1 {
		t.Fatalf("legacy player count = %d, want 1", len(snapshot.Players))
	}
	if snapshot.Players[0].PlayerId != 42 || snapshot.Players[0].Hp != 0 || snapshot.Players[0].Participating {
		t.Fatalf("legacy player decoded incorrectly: player_id=%d hp=%d participating=%t", snapshot.Players[0].PlayerId, snapshot.Players[0].Hp, snapshot.Players[0].Participating)
	}

	for _, message := range []proto.Message{&gamev1.SceneSnapshot{}, &gamev1.ScenePlayer{}} {
		fields := message.ProtoReflect().Descriptor().Fields()
		seen := map[protoreflect.FieldNumber]string{}
		for i := 0; i < fields.Len(); i++ {
			field := fields.Get(i)
			if previous, ok := seen[field.Number()]; ok {
				t.Fatalf("%s and %s share field number %d", previous, field.Name(), field.Number())
			}
			seen[field.Number()] = string(field.Name())
		}
	}

	for name, number := range map[protoreflect.Name]protoreflect.FieldNumber{
		"rules": 9, "bombs": 10, "explosions": 11, "phase": 12, "result": 13, "battle_id": 14,
		"map_chunks": 15, "stream_seq": 16, "blast_chunks": 17,
	} {
		field := (&gamev1.SceneSnapshot{}).ProtoReflect().Descriptor().Fields().ByName(name)
		if field == nil || field.Number() != number {
			t.Errorf("SceneSnapshot.%s has field number %v, want %d", name, field, number)
		}
	}
	assertFields := func(message protoreflect.MessageDescriptor, expected map[protoreflect.Name]protoreflect.FieldNumber) {
		for name, number := range expected {
			field := message.Fields().ByName(name)
			if field == nil || field.Number() != number {
				t.Errorf("%s.%s has field number %v, want %d", message.Name(), name, field, number)
			}
		}
	}
	assertFields((&gamev1.ScenePatch{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{
		"instance_id": 1, "base_seq": 2, "stream_seq": 3, "chunks_entered": 4, "chunks_left": 5,
		"tile_changes": 6, "players_entered": 7, "players_changed": 8, "players_left": 9,
		"bombs_entered": 10, "bombs_left": 11, "blast_chunks_changed": 12, "battle": 13,
	})
	assertFields((&gamev1.BattleRules{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"blast_range": 6})
	assertFields((&gamev1.SceneHeartbeatRequest{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"last_applied_seq": 2})
	assertFields((&gamev1.SceneHeartbeatResponse{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"latest_seq": 2})
	assertFields((&scenev1.HeartbeatRequest{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"identity": 1, "membership": 2, "last_applied_seq": 3})
	assertFields((&scenev1.HeartbeatResponse{}).ProtoReflect().Descriptor(), map[protoreflect.Name]protoreflect.FieldNumber{"status": 1, "latest_seq": 2})
	request := (&gamev1.ScenePlaceBombRequest{}).ProtoReflect().Descriptor().Fields()
	if request.ByName("membership").Number() != 1 || request.ByName("input_sequence").Number() != 2 || gamev1.CommandScenePlaceBomb != 1009006 {
		t.Fatal("ScenePlaceBomb request fields or command number changed")
	}
	if gamev1.PushCommand_PUSH_SCENE_PATCH != 5003 {
		t.Fatalf("ScenePatch push command = %d, want 5003", gamev1.PushCommand_PUSH_SCENE_PATCH)
	}
}

func TestScenePatchRoundTripPreservesPresenceAndUnknownFields(t *testing.T) {
	patch := &gamev1.ScenePatch{InstanceId: "room-1", BaseSeq: 4, StreamSeq: 5,
		PlayersChanged: []*gamev1.ScenePlayerChange{{PlayerId: 7, Hp: proto.Uint32(0), Participating: proto.Bool(false)}},
		ChunksEntered:  []*gamev1.SceneMapChunk{{X: 1, Y: 2, Width: 16, Height: 16, Revision: 9, Tiles: make([]byte, 256)}},
	}
	wire, err := proto.Marshal(patch)
	if err != nil {
		t.Fatal(err)
	}
	var decoded gamev1.ScenePatch
	if err := proto.Unmarshal(append(wire, 0x98, 0x06, 0x01), &decoded); err != nil {
		t.Fatal(err)
	}
	knownFields := proto.Clone(&decoded).(*gamev1.ScenePatch)
	knownFields.ProtoReflect().SetUnknown(nil)
	if !proto.Equal(patch, knownFields) {
		t.Fatalf("patch round trip mismatch: got %v want %v", knownFields, patch)
	}
	change := decoded.PlayersChanged[0]
	if change.Hp == nil || *change.Hp != 0 || change.Participating == nil || *change.Participating {
		t.Fatalf("optional zero/false values lost presence: hp=%v participating=%v", change.Hp, change.Participating)
	}
	if len(decoded.ProtoReflect().GetUnknown()) == 0 {
		t.Fatal("unknown protobuf field was not retained for forward compatibility")
	}
	if len(decoded.ChunksEntered[0].Tiles) != 16*16 {
		t.Fatalf("tile payload has %d bytes, want one 16x16 block", len(decoded.ChunksEntered[0].Tiles))
	}
}

func TestScenePollViewsBatchStaysWithinMessageLimit(t *testing.T) {
	const maxMessageBytes = 256 << 10
	refs := make([]*scenev1.ViewRef, 192)
	for i := range refs {
		refs[i] = &scenev1.ViewRef{Identity: &scenev1.Identity{RealmId: 1, PlayerId: int64(i + 1), NodeId: "node", Epoch: 1, Generation: 1}, Membership: "membership-token"}
	}
	request := &scenev1.PollViewsRequest{Views: refs}
	if size := proto.Size(request); size > maxMessageBytes {
		t.Fatalf("192-member PollViews request is %d bytes, exceeds %d-byte RPC limit", size, maxMessageBytes)
	}

	// 每名成员的最坏 AOI 包含九个满尺寸地图区块和九个满尺寸爆炸区块；批次必须按编码字节数拆分。
	response := &scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK}
	updatesBelowLimit := 0
	for i := 0; i < 192; i++ {
		response.Updates = append(response.Updates, maximalViewUpdate(int64(i+1)))
		size := proto.Size(response)
		if size > maxMessageBytes {
			if updatesBelowLimit == 0 || proto.Size(&scenev1.PollViewsResponse{Status: scenev1.Status_STATUS_OK, Updates: response.Updates[:len(response.Updates)-1]}) > maxMessageBytes {
				t.Fatalf("poll response crossed 256 KiB without a preceding bounded batch at %d updates", len(response.Updates))
			}
			break
		}
		updatesBelowLimit++
	}
	if updatesBelowLimit == 0 || updatesBelowLimit == len(response.Updates) {
		t.Fatalf("maximal AOI response did not exercise the 256 KiB boundary: bounded=%d total=%d", updatesBelowLimit, len(response.Updates))
	}
}

func TestSceneMapAndBlastChunksHaveBoundedPayloads(t *testing.T) {
	const maxChunkTiles = 16 * 16
	const maxChunkBlastBytes = maxChunkTiles * 8
	fullMap := &gamev1.SceneMapChunk{X: 31, Y: 30, Width: 16, Height: 16, Tiles: make([]byte, maxChunkTiles)}
	for i := range fullMap.Tiles {
		fullMap.Tiles[i] = byte(i % 3)
	}
	fullWire, err := proto.Marshal(fullMap)
	if err != nil {
		t.Fatal(err)
	}
	var fullDecoded gamev1.SceneMapChunk
	if err := proto.Unmarshal(fullWire, &fullDecoded); err != nil {
		t.Fatal(err)
	}
	if err := validateMapChunkPayload(&fullDecoded); err != nil {
		t.Fatalf("valid full chunk rejected: %v", err)
	}
	if len(fullDecoded.Tiles) != maxChunkTiles {
		t.Fatalf("maximum tile payload = %d, want %d bytes", len(fullDecoded.Tiles), maxChunkTiles)
	}

	// 右下边缘区块为 2×3，tiles 按 y 行优先存储，跨格坐标后续仍用地图全局值。
	edge := &gamev1.SceneMapChunk{X: 1, Y: 1, Width: 2, Height: 3, Tiles: []byte{1, 2, 3, 4, 5, 6}}
	edgeWire, err := proto.Marshal(edge)
	if err != nil {
		t.Fatal(err)
	}
	var edgeDecoded gamev1.SceneMapChunk
	if err := proto.Unmarshal(edgeWire, &edgeDecoded); err != nil {
		t.Fatal(err)
	}
	if err := validateMapChunkPayload(&edgeDecoded); err != nil {
		t.Fatalf("valid edge chunk rejected: %v", err)
	}
	for index, want := range []byte{1, 2, 3, 4, 5, 6} {
		if got := edgeDecoded.Tiles[index]; got != want {
			t.Fatalf("row-major tile[%d] = %d, want %d", index, got, want)
		}
	}
	change := &gamev1.SceneTileChange{X: 18, Y: 19, Tile: 2}
	changeWire, err := proto.Marshal(change)
	if err != nil {
		t.Fatal(err)
	}
	var decodedChange gamev1.SceneTileChange
	if err := proto.Unmarshal(changeWire, &decodedChange); err != nil {
		t.Fatal(err)
	}
	if decodedChange.X != 18 || decodedChange.Y != 19 {
		t.Fatalf("tile change coordinates = (%d,%d), want global map coordinates (18,19)", decodedChange.X, decodedChange.Y)
	}

	for _, malformed := range []*gamev1.SceneMapChunk{
		{X: 1, Y: 1, Width: 0, Height: 1},
		{X: 1, Y: 1, Width: 17, Height: 1, Tiles: make([]byte, 17)},
		{X: 1, Y: 1, Width: 2, Height: 3, Tiles: make([]byte, 5)},
		{X: 1, Y: 1, Width: 2, Height: 3, Tiles: make([]byte, 7)},
	} {
		var decodedMalformed gamev1.SceneMapChunk
		wire, err := proto.Marshal(malformed)
		if err != nil {
			t.Fatal(err)
		}
		if err := proto.Unmarshal(wire, &decodedMalformed); err != nil {
			t.Fatal(err)
		}
		if err := validateMapChunkPayload(&decodedMalformed); err == nil {
			t.Errorf("malformed map chunk width=%d height=%d bytes=%d was accepted", malformed.Width, malformed.Height, len(malformed.Tiles))
		}
	}

	values := []uint64{100, 200, 300, 400, 500, 600}
	blast := &gamev1.SceneBlastChunk{X: 1, Y: 1, Width: 2, Height: 3, ExpiresAtUnixMsLe: make([]byte, len(values)*8)}
	for index, value := range values {
		binary.LittleEndian.PutUint64(blast.ExpiresAtUnixMsLe[index*8:], value)
	}
	blastWire, err := proto.Marshal(blast)
	if err != nil {
		t.Fatal(err)
	}
	var blastDecoded gamev1.SceneBlastChunk
	if err := proto.Unmarshal(blastWire, &blastDecoded); err != nil {
		t.Fatal(err)
	}
	if err := validateBlastChunkPayload(&blastDecoded); err != nil {
		t.Fatalf("valid blast chunk rejected: %v", err)
	}
	for index, want := range values {
		if got := binary.LittleEndian.Uint64(blastDecoded.ExpiresAtUnixMsLe[index*8:]); got != want {
			t.Fatalf("little-endian expiry[%d] = %d, want %d", index, got, want)
		}
	}
	for _, malformed := range []*gamev1.SceneBlastChunk{
		{Width: 0, Height: 1},
		{Width: 1, Height: 17, ExpiresAtUnixMsLe: make([]byte, 17*8)},
		{Width: 2, Height: 3, ExpiresAtUnixMsLe: make([]byte, 47)},
		{Width: 2, Height: 3, ExpiresAtUnixMsLe: make([]byte, 49)},
	} {
		var decodedMalformed gamev1.SceneBlastChunk
		wire, err := proto.Marshal(malformed)
		if err != nil {
			t.Fatal(err)
		}
		if err := proto.Unmarshal(wire, &decodedMalformed); err != nil {
			t.Fatal(err)
		}
		if err := validateBlastChunkPayload(&decodedMalformed); err == nil {
			t.Errorf("malformed blast chunk width=%d height=%d bytes=%d was accepted", malformed.Width, malformed.Height, len(malformed.ExpiresAtUnixMsLe))
		}
	}
}

func validateMapChunkPayload(chunk *gamev1.SceneMapChunk) error {
	if chunk.Width == 0 || chunk.Height == 0 || chunk.Width > 16 || chunk.Height > 16 || len(chunk.Tiles) != int(chunk.Width*chunk.Height) {
		return fmt.Errorf("invalid tile chunk dimensions or payload")
	}
	return nil
}

func validateBlastChunkPayload(chunk *gamev1.SceneBlastChunk) error {
	if chunk.Width == 0 || chunk.Height == 0 || chunk.Width > 16 || chunk.Height > 16 || len(chunk.ExpiresAtUnixMsLe) != int(chunk.Width*chunk.Height*8) {
		return fmt.Errorf("invalid blast chunk dimensions or payload")
	}
	return nil
}

func maximalViewUpdate(playerID int64) *scenev1.ViewUpdate {
	patch := &gamev1.ScenePatch{InstanceId: "room-1", BaseSeq: 1, StreamSeq: 2}
	for y := uint32(0); y < 3; y++ {
		for x := uint32(0); x < 3; x++ {
			patch.ChunksEntered = append(patch.ChunksEntered, &gamev1.SceneMapChunk{X: x, Y: y, Width: 16, Height: 16, Tiles: make([]byte, 16*16)})
			patch.BlastChunksChanged = append(patch.BlastChunksChanged, &gamev1.SceneBlastChunk{X: x, Y: y, Width: 16, Height: 16, ExpiresAtUnixMsLe: make([]byte, 16*16*8)})
		}
	}
	return &scenev1.ViewUpdate{
		Identity:   &scenev1.Identity{RealmId: 1, PlayerId: playerID, NodeId: "node", Epoch: 1, Generation: 1},
		Membership: "membership-token", Patch: patch,
	}
}
