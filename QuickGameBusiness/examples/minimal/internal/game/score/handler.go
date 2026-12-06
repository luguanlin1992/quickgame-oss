// Package score 实现最小项目的积分业务。
package score

import (
	"context"
	"errors"
	api "example.local/minimal/gen/client/v1"
	"example.local/minimal/gen/tables"
	"example.local/minimal/internal/game/state"
	"example.local/minimal/models"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/bootstrap"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/dispatch"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/storage/entity"
	"math"
)

// AddScore 在玩家串行执行范围内修改积分并拒绝溢出。
func AddScore(_ context.Context, s *state.State, req *api.AddScoreRequest) (*api.AddScoreResponse, error) {
	if req.Delta > 0 && s.Score > math.MaxInt64-req.Delta || req.Delta < 0 && s.Score < math.MinInt64-req.Delta {
		return nil, dispatch.ErrBadRequest
	}
	s.Score += req.Delta
	return &api.AddScoreResponse{Score: s.Score}, nil
}

// UpdateNickname 在单玩家写事务中修改玩家资料，成功响应与实体变化一并延迟写回。
func UpdateNickname(ctx context.Context, s *state.State, req *api.UpdateNicknameRequest) (*api.UpdateNicknameResponse, error) {
	profile, err := entity.Get[models.Profile](s.Session)
	if err != nil {
		return nil, err
	}
	if len(req.Nickname) == 0 || len(req.Nickname) > 48 {
		return nil, dispatch.ErrBadRequest
	}
	profile.Nickname = req.Nickname
	return &api.UpdateNicknameResponse{Nickname: profile.Nickname}, nil
}

// GetItem 从本请求固定的 Excel 快照读取道具配置。
func GetItem(ctx context.Context, _ *state.State, req *api.GetItemRequest) (*api.GetItemResponse, error) {
	snapshot, ok := bootstrap.SnapshotFromContext[*tables.Snapshot](ctx)
	if !ok {
		return nil, errors.New("configuration snapshot is unavailable")
	}
	item, ok := snapshot.LookupItems(req.ItemId)
	if !ok {
		return nil, &dispatch.ClientError{Code: 1001}
	}
	return &api.GetItemResponse{ItemId: item.ID, Name: item.Name, MaxStack: item.MaxStack}, nil
}
