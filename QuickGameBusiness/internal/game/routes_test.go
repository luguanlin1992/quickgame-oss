package game

import (
	api "example.local/demo/gen/client/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"google.golang.org/protobuf/proto"
	"testing"
)

// 协议编号按模块前缀编码，同时保持持久化/离线回收语义。
func TestGeneratedRouteModes(t *testing.T) {
	r, e := Routes()
	if e != nil {
		t.Fatal(e)
	}
	r.Freeze()
	for _, tc := range []struct {
		id, want uint32
		mode     dispatch.Mode
		retains  bool
		request  proto.Message
	}{
		{api.CommandPing, api.CommandPing, dispatch.Transient, false, &api.PingRequest{}},
		{api.CommandCounterAdd, api.CommandCounterAdd, dispatch.Transient, true, &api.CounterAddRequest{}},
		{api.CommandCounterGet, api.CommandCounterGet, dispatch.Transient, true, &api.CounterGetRequest{}},
		{api.CommandCounterReset, api.CommandCounterReset, dispatch.Transient, true, &api.CounterResetRequest{}},
		{api.CommandShopGet, api.CommandShopGet, dispatch.Transient, true, &api.ShopGetRequest{}},
		{api.CommandShopBuy, api.CommandShopBuy, dispatch.Write, false, &api.ShopBuyRequest{OperationId: "test-1"}},
		{api.CommandAssetsGet, api.CommandAssetsGet, dispatch.Read, false, &api.AssetsGetRequest{}},
		{api.CommandProfileGet, api.CommandProfileGet, dispatch.Read, false, &api.ProfileGetRequest{}},
		{api.CommandProfileRename, api.CommandProfileRename, dispatch.Write, false, &api.ProfileRenameRequest{OperationId: "test-2"}},
		{api.CommandNotifySend, api.CommandNotifySend, dispatch.Transient, false, &api.NotifySendRequest{}},
		{api.CommandSocialLike, api.CommandSocialLike, dispatch.Transient, false, &api.SocialLikeRequest{RealmId: 1, PlayerId: 2, OperationId: "like-test"}},
		{api.CommandSocialGet, api.CommandSocialGet, dispatch.Read, false, &api.SocialGetRequest{}},
		{api.CommandGMExecute, api.CommandGMExecute, dispatch.Write, false, &api.GMExecuteRequest{OperationId: "gm-1"}},
	} {
		b, e := proto.Marshal(tc.request)
		if e != nil {
			t.Fatal(e)
		}
		p, e := r.Prepare(tc.id, b)
		if tc.id != tc.want || e != nil || p.Mode != tc.mode || p.RetainsState != tc.retains {
			t.Fatalf("command=%d want=%d mode=%v retains=%v err=%v", tc.id, tc.want, p.Mode, p.RetainsState, e)
		}
	}
}
