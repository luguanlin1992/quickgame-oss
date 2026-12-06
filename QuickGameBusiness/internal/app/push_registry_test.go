package app

import (
	gamev1 "example.local/demo/gen/client/v1"
	"testing"
)

func TestPushRegistryEncodesScenePatch(t *testing.T) {
	// 使用生产启动同一注册函数；不能用只记录 Send 参数的桩替代编码验证。
	r, err := newPushRegistry(64<<10, true)
	if err != nil {
		t.Fatal(err)
	}
	patch := &gamev1.ScenePatchPush{Membership: "member", Patch: &gamev1.ScenePatch{InstanceId: "instance", BaseSeq: 1, StreamSeq: 2}}
	if _, err = r.Encode(uint32(gamev1.PushCommand_PUSH_SCENE_PATCH), patch); err != nil {
		t.Fatalf("生产推送注册表无法编码 ScenePatchPush: %v", err)
	}
}
