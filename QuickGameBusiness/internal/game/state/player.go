// Package state 定义玩家拥有的业务状态，不包含连接和调度实现。
package state

import (
	"example.local/demo/internal/game/model"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"log/slog"
)

// Player 只允许在所属玩家 actor 内访问；不能交给后台 goroutine，
// 也不能作为跨玩家修改的共享指针。跨玩家效果必须通过框架提供的
// 延迟效果机制表达。
// Transient handler 使用常驻 Counter，出错不会回滚。
// Read/Write handler 使用存储提供的独立 Assets，不能保存指针或依赖 Counter。
type Player struct {
	Entities *entity.Session // 当前请求的实体会话，框架自动加载/保存，禁止替换或跨请求保存指针。
	Counter  int64           // 仅供示例使用的进程内临时计数器。
	Assets   *model.Assets   // 仅在当前请求中有效的资产工作副本。
	Logger   *slog.Logger    // 业务 handler 记录资产操作日志时使用。
}
