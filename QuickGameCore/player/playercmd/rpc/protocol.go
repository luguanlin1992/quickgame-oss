// Package rpc 提供经过内部认证的玩家命令单跳执行协议。
package rpc

import (
	"context"
	"errors"

	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/playercmd"
)

// statusToError 将稳定业务状态映射回 worker 可识别的命令错误。
var statusToError = map[fw.PlayerCommandStatus]error{
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_APPLIED:           nil,
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_STALE_OWNER:       playercmd.ErrStaleOwner,
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_BUSY:              playercmd.ErrBusy,
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_NOT_FOUND:         playercmd.ErrNotFound,
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_CONFLICT:          playercmd.ErrConflict,
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_BUSINESS_REJECTED: playercmd.ErrBusinessRejected,
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_INVALID:           playercmd.ErrInvalid,
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_RESULT_UNKNOWN:    playercmd.ErrResultUnknown,
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_UNAVAILABLE:       playercmd.ErrUnavailable,
	fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_UNAUTHORIZED:      playercmd.ErrUnauthorized,
}

func statusForError(err error) fw.PlayerCommandStatus {
	if err == nil {
		return fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_APPLIED
	}
	if errors.Is(err, playercmd.ErrDraining) {
		return fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_BUSY
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, playercmd.ErrResultUnknown) {
		return fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_RESULT_UNKNOWN
	}
	for status, target := range statusToError {
		if target != nil && errors.Is(err, target) {
			return status
		}
	}
	return fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_UNAVAILABLE
}

func errorForStatus(status fw.PlayerCommandStatus) error {
	if status == fw.PlayerCommandStatus_PLAYER_COMMAND_STATUS_APPLIED {
		return nil
	}
	if err, ok := statusToError[status]; ok && err != nil {
		return err
	}
	return playercmd.ErrUnavailable
}
