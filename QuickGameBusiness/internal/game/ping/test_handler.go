package ping

import (
	"context"
	api "example.local/demo/gen/client/v1"
	state "example.local/demo/internal/game/state"
	"fmt"
)

// Test test。
// 由玩家串行运行时调用；不要保留状态或请求用于后台访问。
func Test(ctx context.Context, p *state.Player, req *api.TestRequest) (*api.TestResponse, error) {
	return nil, fmt.Errorf("协议 Test 尚未实现")
}
