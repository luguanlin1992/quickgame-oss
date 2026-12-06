// Package social 提供玩家点赞的提交、接收和查询业务。
package social

import (
	"context"
	"fmt"
	"math"

	commandv1 "example.local/demo/gen/command/v1"
	"example.local/demo/internal/game/state"
	"example.local/demo/models"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
)

// LikeReceivedCommand 是内部点赞命令编号，来源身份只从已验证的命令信封读取。
const LikeReceivedCommand uint32 = 0x70000001

// RegisterCommands 将点赞接收载荷绑定到冻结前的内部白名单。
func RegisterCommands(r *playercmd.Registry[state.Player]) error {
	return playercmd.Register(r, LikeReceivedCommand, new(commandv1.LikeReceived), LikeReceived)
}

// LikeReceived 在目标玩家 actor 的 Deferred 工作副本中增加一次点赞。
func LikeReceived(ctx context.Context, p *state.Player, _ *commandv1.LikeReceived) error {
	// 来源只能来自内部信封校验后注入的 context，不能由空载荷或客户端字段声明。
	if _, ok := playercmd.Source(ctx); !ok {
		return fmt.Errorf("%w: 点赞处理缺少可信来源", playercmd.ErrBusinessRejected)
	}
	if p == nil || p.Entities == nil {
		return fmt.Errorf("%w: 点赞处理缺少玩家实体会话", playercmd.ErrBusinessRejected)
	}
	current, err := entity.Get[models.Social](p.Entities)
	if err != nil {
		return err
	}
	if current.Likes < 0 || current.Likes == math.MaxInt64 {
		return fmt.Errorf("%w: 点赞计数无效或已溢出", playercmd.ErrBusinessRejected)
	}
	candidate := *current
	candidate.Likes++
	*current = candidate
	return nil
}
