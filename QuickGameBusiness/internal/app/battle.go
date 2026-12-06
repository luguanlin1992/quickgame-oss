package app

import (
	"context"
	"time"

	scenev1 "example.local/demo/gen/scene/v1"
	"example.local/demo/internal/battle"
	"example.local/demo/internal/sceneregistry"
)

// battleResultStore 是 sceneRuntime 所需的最小 PostgreSQL 结算接口。
type battleResultStore interface {
	SaveBattleResult(context.Context, battle.Result) (bool, int64, error)
}

// settlePendingResults 从场景服务读取有界待确认结果；只在数据库明确确认提交后回执。
func (s *sceneRuntime) settlePendingResults(ctx context.Context) {
	if s.battleStore == nil {
		s.failures.Add(1)
		return
	}
	if s.discovery {
		s.settleDiscoveredRooms(ctx)
		return
	}
	call, cancel := s.callContext(ctx)
	resp, err := s.client.PendingResults(call, &scenev1.PendingResultsRequest{Limit: 64})
	cancel()
	if err != nil {
		s.failures.Add(1)
		s.markUnavailable(err)
		return
	}
	if resp == nil || resp.GetStatus() != scenev1.Status_STATUS_OK {
		s.failures.Add(1)
		return
	}
	for _, pending := range resp.GetResults() {
		result, ok := battleResultFromPending(pending)
		if !ok {
			s.failures.Add(1)
			continue
		}
		saveCtx, saveCancel := s.callContext(ctx)
		_, _, err = s.battleStore.SaveBattleResult(saveCtx, result)
		saveCancel()
		if err != nil {
			// 包括提交结果未知：保留场景端待确认状态，以相同 battle_id 重试。
			s.failures.Add(1)
			continue
		}
		// PostgreSQL 已提交后尽力更新榜单缓存；Redis 故障不得阻止向场景确认结果。
		if s.leaderboard != nil {
			refreshCtx, refreshCancel := s.callContext(ctx)
			s.leaderboard.Refresh(refreshCtx, result.RealmID)
			refreshCancel()
		}
		ackCtx, ackCancel := s.callContext(ctx)
		ack, err := s.client.AckResult(ackCtx, &scenev1.AckResultRequest{RealmId: result.RealmID, BattleId: result.BattleID})
		ackCancel()
		if err != nil || ack == nil || ack.GetStatus() != scenev1.Status_STATUS_OK {
			s.failures.Add(1)
			s.markUnavailable(err)
		}
	}
}

// settleDiscoveredRooms 按订阅保存的房间客户端逐一读取和回执，确保战果只回到其来源进程。
func (s *sceneRuntime) settleDiscoveredRooms(ctx context.Context) {
	rooms, err := sceneregistry.List(ctx, s.registry, s.namespace, s.realmID)
	if err != nil {
		s.failures.Add(1)
		return
	}
	s.pruneDiscoveredClients(rooms)
	for _, room := range rooms {
		client, err := s.discoveredRoomClient(room)
		if err != nil {
			s.failures.Add(1)
			continue
		}
		s.settleClientResultsForRoom(ctx, client, &room)
	}
}

// pruneDiscoveredClients 目录集合变化时释放下线实例连接，避免房间持续更替导致客户端进程内资源增长。
func (s *sceneRuntime) pruneDiscoveredClients(rooms []sceneregistry.Room) {
	registered := make(map[string]bool, len(rooms))
	for _, room := range rooms {
		registered[room.RoomID+"\x00"+room.Incarnation] = true
	}
	s.mu.Lock()
	var stale []sceneClient
	for key, client := range s.roomClients {
		if !registered[key] {
			delete(s.roomClients, key)
			stale = append(stale, client)
		}
	}
	s.mu.Unlock()
	for _, client := range stale {
		_ = client.Close()
	}
}

func (s *sceneRuntime) settleClientResults(ctx context.Context, client sceneClient) {
	s.settleClientResultsForRoom(ctx, client, nil)
}

func (s *sceneRuntime) settleClientResultsForRoom(ctx context.Context, client sceneClient, room *sceneregistry.Room) {
	call, cancel := s.callContext(ctx)
	resp, err := client.PendingResults(call, &scenev1.PendingResultsRequest{Limit: 64})
	cancel()
	if err != nil || resp == nil || resp.GetStatus() != scenev1.Status_STATUS_OK {
		s.failures.Add(1)
		return
	}
	for _, pending := range resp.GetResults() {
		result, ok := battleResultFromPending(pending)
		if !ok {
			s.failures.Add(1)
			continue
		}
		saveCtx, saveCancel := s.callContext(ctx)
		_, _, err = s.battleStore.SaveBattleResult(saveCtx, result)
		saveCancel()
		if err != nil {
			s.failures.Add(1)
			continue
		}
		if s.leaderboard != nil {
			refreshCtx, refreshCancel := s.callContext(ctx)
			s.leaderboard.Refresh(refreshCtx, result.RealmID)
			refreshCancel()
		}
		if room != nil {
			current, resolveErr := sceneregistry.Resolve(ctx, s.registry, s.namespace, room.RoomID, room.RealmID)
			if resolveErr != nil || current.Incarnation != room.Incarnation {
				// 登记 incarnation 已变化时，禁止把旧结果 ACK 给同地址的新进程。
				continue
			}
		}
		ackCtx, ackCancel := s.callContext(ctx)
		ack, err := client.AckResult(ackCtx, &scenev1.AckResultRequest{RealmId: result.RealmID, BattleId: result.BattleID})
		ackCancel()
		if err != nil || ack == nil || ack.GetStatus() != scenev1.Status_STATUS_OK {
			s.failures.Add(1)
		}
	}
}

// battleResultFromPending 将场景端不可变结算快照转换为持久层值；无效快照不能回执。
func battleResultFromPending(p *scenev1.PendingResult) (battle.Result, bool) {
	if p == nil || p.GetRealmId() == 0 || p.GetBattleId() == "" || p.GetConfigVersion() == "" || p.GetStartedAtUnixMs() <= 0 || p.GetEndedAtUnixMs() < p.GetStartedAtUnixMs() || len(p.GetParticipants()) < 2 {
		return battle.Result{}, false
	}
	r := battle.Result{RealmID: p.GetRealmId(), BattleID: p.GetBattleId(), ConfigVersion: p.GetConfigVersion(), StartedAt: time.UnixMilli(p.GetStartedAtUnixMs()), EndedAt: time.UnixMilli(p.GetEndedAtUnixMs()), WinnerID: p.GetWinnerId(), Players: make([]battle.PlayerResult, 0, len(p.GetParticipants()))}
	for _, participant := range p.GetParticipants() {
		if participant == nil || participant.GetPlayerId() == 0 || participant.GetFinalHp() > uint32(^uint32(0)>>1) {
			return battle.Result{}, false
		}
		left := participant.GetLeft()
		hp := int32(participant.GetFinalHp())
		r.Players = append(r.Players, battle.PlayerResult{PlayerID: participant.GetPlayerId(), HP: hp, Left: left, Alive: hp > 0 && !left})
	}
	return r, true
}
