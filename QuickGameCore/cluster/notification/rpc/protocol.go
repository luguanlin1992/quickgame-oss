// Package rpc 提供经过认证的单跳 gRPC 投递，不配置业务重试，保留 gRPC 未交付应用时的透明重试。
package rpc

import (
	"errors"
	n "github.com/luguanlin1992/quickgame-oss/QuickGameCore/cluster/notification"
	fw "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"net"
	"net/url"
	"strconv"
)

var statuses = map[fw.PushStatus]error{fw.PushStatus_PUSH_OFFLINE: n.ErrOffline, fw.PushStatus_PUSH_STALE_OWNER: n.ErrStaleOwner, fw.PushStatus_PUSH_BACKPRESSURE: n.ErrBackpressure, fw.PushStatus_PUSH_DRAINING: n.ErrDraining, fw.PushStatus_PUSH_UNAVAILABLE: n.ErrUnavailable, fw.PushStatus_PUSH_RESULT_UNKNOWN: n.ErrResultUnknown, fw.PushStatus_PUSH_INVALID_MESSAGE: n.ErrInvalidMessage, fw.PushStatus_PUSH_UNAUTHORIZED: n.ErrUnauthorized, fw.PushStatus_PUSH_UNSUPPORTED: n.ErrUnsupported, fw.PushStatus_PUSH_DISABLED: n.ErrDisabled, fw.PushStatus_PUSH_NOT_READY: n.ErrNotReady}

func statusFor(err error) fw.PushStatus {
	if err == nil {
		return fw.PushStatus_PUSH_ACCEPTED
	}
	for code, e := range statuses {
		if errors.Is(err, e) {
			return code
		}
	}
	return fw.PushStatus_PUSH_UNAVAILABLE
}

// ValidateAddress 校验公告地址，防止明文跨主机传送内部密钥或跟随任意路径。
func ValidateAddress(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || u.Port() == "" {
		return errors.New("invalid RPC address")
	}
	ip := net.ParseIP(u.Hostname())
	port, portErr := strconv.Atoi(u.Port())
	if ip == nil || ip.IsUnspecified() || portErr != nil || port <= 0 || port > 65535 {
		return errors.New("RPC address requires literal IP")
	}
	if u.Scheme != "https" && (u.Scheme != "http" || !ip.IsLoopback()) {
		return errors.New("non-loopback RPC requires TLS")
	}
	return nil
}
