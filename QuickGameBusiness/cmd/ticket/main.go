// ticket 只应由受信任管理员或认证服务运行，不能开放为免认证的公开接口。
package main

import (
	"example.local/demo/internal/platform/dotenv"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
)

func main() {
	if err := dotenv.Load(".env"); err != nil {
		fail(err)
	}
	player := flag.Int64("player", 1, "玩家 ID")
	realm := flag.Uint("realm", 1, "区服 ID")
	ttl := flag.Duration("ttl", 5*time.Minute, "票据有效期，最多 24h")
	flag.Parse()
	if *player <= 0 || *realm == 0 || uint64(*realm) > uint64(^uint32(0)) {
		fail(fmt.Errorf("invalid realm"))
	}
	signer, err := auth.New([]byte(os.Getenv("GAME_AUTH_KEY")), uint32(*realm))
	if err != nil {
		fail(err)
	}
	token, err := signer.Sign(*player, time.Now(), *ttl)
	if err != nil {
		fail(err)
	}
	if err := writeClientToken(token); err != nil {
		fail(err)
	}
	fmt.Println("登录票据已写入 .env_client")
}

// writeClientToken 将短期登录票据保存在客户端专用文件，并限制文件权限以避免与服务端密钥混放。
func writeClientToken(token string) error {
	const path = ".env_client"
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("无法写入 .env_client: %w", err)
	}
	if err := file.Chmod(0o600); err != nil {
		_ = file.Close()
		return fmt.Errorf("无法保护 .env_client 权限: %w", err)
	}
	_, writeErr := fmt.Fprintf(file, "# 客户端短期登录票据，由 ticket 签发；过期后重新签发。\nGAME_TOKEN=%s\n", token)
	closeErr := file.Close()
	if writeErr != nil {
		return fmt.Errorf("写入 .env_client 失败: %w", writeErr)
	}
	if closeErr != nil {
		return fmt.Errorf("关闭 .env_client 失败: %w", closeErr)
	}
	return nil
}

// fail 将票据签发错误写入标准错误并以失败状态退出。
func fail(err error) { fmt.Fprintln(os.Stderr, err); os.Exit(1) }
