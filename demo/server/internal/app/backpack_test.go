package app

import (
	"bytes"
	"testing"

	"google.golang.org/protobuf/proto"

	api "pj0.local/server/gen/game/v1"
)

func TestWebSocketBackpackExpansion(t *testing.T) {
	url := testWebSocketServer(t)
	send := testWebSocket(t, url)
	var requestID uint64
	request := func(command uint32, in, out proto.Message) *api.Envelope {
		t.Helper()
		body, err := proto.Marshal(in)
		if err != nil {
			t.Fatal(err)
		}
		requestID++
		reply := send(requestID, command, body)
		if out != nil {
			if reply.Code != 0 {
				t.Fatalf("命令 %d 返回 %v", command, reply)
			}
			if err := proto.Unmarshal(reply.Body, out); err != nil {
				t.Fatal(err)
			}
		}
		return reply
	}
	get := func(want api.BackpackResult) *api.BackpackState {
		t.Helper()
		out := new(api.GetBackpackResponse)
		request(api.CommandGetBackpack, new(api.GetBackpackRequest), out)
		if out.Result != want {
			t.Fatalf("查询结果 %v，预期 %v", out, want)
		}
		return out.Backpack
	}
	expand := func(id string, level int32, want api.BackpackResult) (*api.BackpackState, []byte) {
		t.Helper()
		out := new(api.ExpandBackpackResponse)
		reply := request(api.CommandExpandBackpack, &api.ExpandBackpackRequest{OperationId: id, ExpectedLevel: level}, out)
		if out.Result != want {
			t.Fatalf("扩容结果 %v，预期 %v", out, want)
		}
		return out.Backpack, reply.Body
	}
	move := func(id string, from, to int32, want api.BackpackResult) (*api.BackpackState, []byte) {
		t.Helper()
		out := new(api.MoveBackpackSlotResponse)
		reply := request(api.CommandMoveBackpackSlot, &api.MoveBackpackSlotRequest{
			OperationId: id,
			Source:      &api.BackpackSlot{Slot: from, ItemId: 1003, Quantity: 3},
			Target:      &api.BackpackSlot{Slot: to},
		}, out)
		if out.Result != want {
			t.Fatalf("移动格子结果 %v，预期 %v", out, want)
		}
		return out.Backpack, reply.Body
	}

	get(api.BackpackResult_BACKPACK_RESULT_LOGIN_REQUIRED)
	expand("guest", 0, api.BackpackResult_BACKPACK_RESULT_LOGIN_REQUIRED)
	move("guest-move", 1, 5, api.BackpackResult_BACKPACK_RESULT_LOGIN_REQUIRED)
	login := &api.QuickLoginRequest{Username: "背包测试"}
	request(api.CommandQuickLogin, login, new(api.QuickLoginResponse))
	get(api.BackpackResult_BACKPACK_RESULT_ROLE_REQUIRED)
	expand("no-role", 0, api.BackpackResult_BACKPACK_RESULT_ROLE_REQUIRED)
	move("no-role-move", 1, 5, api.BackpackResult_BACKPACK_RESULT_ROLE_REQUIRED)
	request(api.CommandCreateRole, &api.CreateRoleRequest{Name: "小鹿", OperationId: "role"}, new(api.CreateRoleResponse))

	initial := get(api.BackpackResult_BACKPACK_RESULT_OK)
	if initial.GetCapacity() != 20 || len(initial.GetSlots()) != 1 || initial.Slots[0].Quantity != 3 || initial.GetNextExpansion().GetCosts()[1003] != 1 || initial.GetItemNames()[1003] != "背包扩容券" {
		t.Fatalf("初始背包 %v", initial)
	}
	if detail := initial.GetItemDetails()[1003]; detail.GetCategory() != "扩容道具" || detail.GetDescription() != "用于扩容背包。" || len(detail.GetAttributes()) != 0 {
		t.Fatalf("扩容券详情 %v", detail)
	}
	moved, movedReply := move("move", 1, 5, api.BackpackResult_BACKPACK_RESULT_OK)
	if len(moved.GetSlots()) != 1 || moved.Slots[0].Slot != 5 || moved.Slots[0].Quantity != 3 || !proto.Equal(get(api.BackpackResult_BACKPACK_RESULT_OK), moved) {
		t.Fatalf("格子移动未保存: %v", moved)
	}
	move("stale-move", 1, 6, api.BackpackResult_BACKPACK_RESULT_SLOT_CHANGED)
	move("out-of-range", 5, 21, api.BackpackResult_BACKPACK_RESULT_INVALID_SLOT)
	organized := new(api.OrganizeBackpackResponse)
	request(api.CommandOrganizeBackpack, &api.OrganizeBackpackRequest{OperationId: "organize"}, organized)
	if organized.Result != api.BackpackResult_BACKPACK_RESULT_OK || !proto.Equal(organized.Backpack, initial) {
		t.Fatalf("整理背包结果 %v，预期恢复连续格子 %v", organized, initial)
	}
	_, replayMove := move("move", 1, 5, api.BackpackResult_BACKPACK_RESULT_OK)
	if !bytes.Equal(movedReply, replayMove) || !proto.Equal(get(api.BackpackResult_BACKPACK_RESULT_OK), initial) {
		t.Fatal("移动重试应重放原响应，保留整理结果")
	}
	first, original := expand("expand-1", 0, api.BackpackResult_BACKPACK_RESULT_OK)
	if first.GetCapacity() != 25 || first.GetExpansionLevel() != 1 || len(first.GetSlots()) != 1 || first.Slots[0].Quantity != 2 {
		t.Fatalf("首次扩容 %v", first)
	}
	expand("stale", 0, api.BackpackResult_BACKPACK_RESULT_LEVEL_CHANGED)
	conflict := request(api.CommandExpandBackpack, &api.ExpandBackpackRequest{OperationId: "expand-1", ExpectedLevel: 1}, nil)
	if conflict.Code != 13 {
		t.Fatalf("期望操作 ID 冲突，收到 %v", conflict)
	}
	second, _ := expand("expand-2", 1, api.BackpackResult_BACKPACK_RESULT_OK)
	if second.GetCapacity() != 30 || second.GetExpansionLevel() != 2 || len(second.GetSlots()) != 0 {
		t.Fatalf("第二次扩容 %v", second)
	}
	_, replay := expand("expand-1", 0, api.BackpackResult_BACKPACK_RESULT_OK)
	if !bytes.Equal(replay, original) {
		t.Fatal("扩容重试未返回原响应")
	}

	send = testWebSocket(t, url)
	request(api.CommandQuickLogin, login, new(api.QuickLoginResponse))
	after, _ := expand("expand-3", 2, api.BackpackResult_BACKPACK_RESULT_INSUFFICIENT_ITEMS)
	if !proto.Equal(after, second) || !proto.Equal(get(api.BackpackResult_BACKPACK_RESULT_OK), second) {
		t.Fatalf("材料不足时背包发生变化: %v", after)
	}
}
