// Package auth 提供短期 HMAC 登录票据，签发端只用于受信管理边界。
package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/player/ownership"
	"strings"
	"time"
)

// ErrInvalidTicket 表示票据格式、签名、身份或有效期校验失败。
var ErrInvalidTicket = errors.New("invalid or expired ticket")

// Claims 是已通过 HMAC 和有效期校验的票据身份。
type Claims struct {
	Version   int    `json:"v"`      // 票据格式版本。
	RealmID   uint32 `json:"realm"`  // 票据允许登录的区服。
	PlayerID  int64  `json:"player"` // 票据代表的玩家。
	IssuedAt  int64  `json:"iat"`    // Unix 秒签发时间。
	ExpiresAt int64  `json:"exp"`    // Unix 秒失效时间。
}

type Signer struct {
	key   []byte // 构造时复制的 HMAC 密钥，不向调用者暴露。
	realm uint32 // 此签名器允许签发和验证的区服。
}

// New 创建绑定指定区服的 HMAC 签名器；密钥至少需要 32 字节。
func New(key []byte, realm uint32) (*Signer, error) {
	if len(key) < 32 || realm == 0 {
		return nil, errors.New("auth key must have at least 32 bytes and realm must be positive")
	}
	return &Signer{key: append([]byte(nil), key...), realm: realm}, nil
}

// Sign 为玩家签发短期票据；有效期必须为正且不超过 24 小时。
func (s *Signer) Sign(playerID int64, now time.Time, ttl time.Duration) (string, error) {
	if playerID == 0 || ttl < time.Second || ttl > 24*time.Hour {
		return "", ErrInvalidTicket
	}
	c := Claims{Version: 1, RealmID: s.realm, PlayerID: playerID, IssuedAt: now.Unix(), ExpiresAt: now.Add(ttl).Unix()}
	data, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(data)
	return payload + "." + base64.RawURLEncoding.EncodeToString(s.mac(payload)), nil
}

// Verify 校验签名、区服和有效期；无效或过期票据统一返回 ErrInvalidTicket。
func (s *Signer) Verify(token string, now time.Time) (Claims, error) {
	var c Claims
	if len(token) > 2048 {
		return c, ErrInvalidTicket
	}
	payload, signature, ok := strings.Cut(token, ".")
	if !ok {
		return c, ErrInvalidTicket
	}
	sig, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil || !hmac.Equal(sig, s.mac(payload)) {
		return c, ErrInvalidTicket
	}
	data, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil || json.Unmarshal(data, &c) != nil {
		return Claims{}, ErrInvalidTicket
	}
	sec := now.Unix()
	if c.Version != 1 || c.RealmID != s.realm || c.PlayerID == 0 || c.IssuedAt > sec || c.ExpiresAt <= sec || c.ExpiresAt <= c.IssuedAt || c.ExpiresAt-c.IssuedAt > 86400 {
		return Claims{}, ErrInvalidTicket
	}
	return c, nil
}

func (s *Signer) mac(payload string) []byte {
	h := hmac.New(sha256.New, s.key)
	// 域分离，避免相同密钥用于其他应用格式时被误接收。
	_, _ = h.Write([]byte("game-login-v1:"))
	_, _ = h.Write([]byte(payload))
	return h.Sum(nil)
}

// Authenticate 实现玩家认证契约，使用当前时间校验票据且尊重请求取消。
func (s *Signer) Authenticate(ctx context.Context, ticket string) (ownership.Key, error) {
	if err := ctx.Err(); err != nil {
		return ownership.Key{}, err
	}
	c, err := s.Verify(ticket, time.Now())
	if err != nil {
		return ownership.Key{}, err
	}
	return ownership.Key{RealmID: c.RealmID, PlayerID: c.PlayerID}, nil
}
