// Package profile 演示修改当前玩家资料并持久化到数据库的业务接入；
// handler 只操作事务工作副本，无 SQL 或事务样板。
package profile

import (
	"context"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/game/state"
	"example.local/demo/models"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"strings"
)

// ProfileGet 返回当前事务工作副本中的玩家资料。
func ProfileGet(_ context.Context, p *state.Player, _ *gamev1.ProfileGetRequest) (*gamev1.ProfileGetResponse, error) {
	v, err := entity.Get[models.Profile](p.Entities)
	if err != nil {
		return nil, err
	}
	return &gamev1.ProfileGetResponse{Nickname: v.Nickname, Level: v.Level, TutorialDone: v.TutorialDone}, nil
}

// ProfileRename 校验昵称并更新事务工作副本；持久化由框架事务边界负责。
func ProfileRename(_ context.Context, p *state.Player, req *gamev1.ProfileRenameRequest) (*gamev1.ProfileRenameResponse, error) {
	v, err := entity.Get[models.Profile](p.Entities)
	if err != nil {
		return nil, err
	}
	candidate := *v
	candidate.Nickname = strings.TrimSpace(req.Nickname)
	if candidate.Nickname == "" {
		return nil, dispatch.ErrBadRequest
	}
	if err := candidate.Validate(); err != nil {
		return nil, dispatch.ErrBadRequest
	}
	*v = candidate
	return &gamev1.ProfileRenameResponse{Nickname: v.Nickname}, nil
}
