// client 连接本地游戏服务，演示登录及常见请求的协议交互。
package main

import (
	"crypto/tls"
	"crypto/x509"
	"example.local/demo/internal/platform/dotenv"
	"flag"
	"fmt"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"net"
	"os"
	"strconv"
	"strings"
	"time"

	"example.local/demo/client/internal/clientconfig"
	gamev1 "example.local/demo/gen/client/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire/clientwire"
	"google.golang.org/protobuf/proto"
	"os/signal"
	"syscall"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

// run 根据命令行参数建立连接，并按顺序发送演示请求。
func run() error {
	if err := dotenv.Load(".env_client"); err != nil {
		return err
	}
	clientTimeout, err := clientconfig.LoadTimeout()
	if err != nil {
		return err
	}
	addr := flag.String("addr", "127.0.0.1:9000", "TCP 服务地址")
	useTLS := flag.Bool("tls", false, "启用 TLS 并验证服务端证书")
	caFile := flag.String("ca", "", "可选 PEM CA 文件")
	serverName := flag.String("server-name", "", "TLS 证书名称，默认使用地址中的主机")
	delta := flag.Int64("delta", 1, "内存计数器增量")
	buyOffer := flag.Int64("buy-offer", 0, "可选购买商品 ID，需要服务启用数据库")
	quantity := flag.Int64("quantity", 1, "购买数量")
	operationID := flag.String("operation-id", "", "购买幂等 ID；重试同一次操作时必须保持不变")
	nickname := flag.String("nickname", "", "可选修改昵称，演示自动模型持久化")
	testPlayer := flag.Int64("test-player", 0, "测试登录玩家 ID；指定后无需设置 GAME_TOKEN")
	listen := flag.Bool("listen", false, "持续接收推送，Ctrl+C 退出")
	notifyPlayer := flag.Int64("notify-player", 0, "目标玩家 ID")
	notifyRealm := flag.Uint("notify-realm", 1, "目标区服")
	notifyText := flag.String("notify-text", "", "通知内容，最多 1024 UTF-8 字节")
	likePlayer := flag.Int64("like-player", 0, "可选点赞目标玩家 ID")
	likeRealm := flag.Uint("like-realm", 1, "点赞目标区服")
	likeOperationID := flag.String("like-operation-id", "", "点赞幂等 ID；重试同一次操作时必须保持不变")
	likeQuery := flag.Bool("like-query", false, "查询当前登录玩家收到的累计点赞数")
	flag.Parse()
	if *notifyRealm > uint(^uint32(0)) || *likeRealm > uint(^uint32(0)) {
		return fmt.Errorf("区服超出范围")
	}
	if (*buyOffer != 0 || *nickname != "") && *operationID == "" {
		return fmt.Errorf("购买或改名必须显式提供 -operation-id")
	}
	if *likePlayer != 0 && *likeOperationID == "" {
		return fmt.Errorf("点赞必须显式提供 -like-operation-id")
	}
	if *testPlayer != 0 {
		// 测试登录仍使用服务端同一密钥签发短期票据，只省略手工获取票据的步骤。
		if err := dotenv.Load(".env"); err != nil {
			return err
		}
	}
	realm := uint32(1)
	if raw := strings.TrimSpace(os.Getenv("GAME_REALM_ID")); raw != "" {
		value, err := strconv.ParseUint(raw, 10, 32)
		if err != nil || value == 0 {
			return fmt.Errorf("GAME_REALM_ID 必须是正整数")
		}
		realm = uint32(value)
	}
	token, err := resolveLoginToken(*testPlayer, os.Getenv("GAME_TOKEN"), os.Getenv("GAME_AUTH_KEY"), realm, time.Now())
	if err != nil {
		return err
	}
	d := &net.Dialer{Timeout: 5 * time.Second}
	var conn net.Conn
	if *useTLS {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: *serverName}
		if *caFile != "" {
			data, e := os.ReadFile(*caFile)
			if e != nil {
				return e
			}
			cfg.RootCAs = x509.NewCertPool()
			if !cfg.RootCAs.AppendCertsFromPEM(data) {
				return fmt.Errorf("无有效 CA 证书")
			}
		}
		conn, err = tls.DialWithDialer(d, "tcp", *addr, cfg)
	} else {
		host, _, e := net.SplitHostPort(*addr)
		if e != nil {
			return e
		}
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			return fmt.Errorf("非回环地址必须使用 -tls")
		}
		conn, err = d.Dial("tcp", *addr)
	}
	if err != nil {
		return err
	}
	defer conn.Close()
	client := clientwire.New(conn, func(msg *frameworkv1.Envelope) error {
		if msg.Command != uint32(gamev1.PushCommand_PUSH_NOTICE) {
			fmt.Printf("未知推送编号：%d\n", msg.Command)
			return nil
		}
		var notice gamev1.NoticePush
		if err := proto.Unmarshal(msg.Body, &notice); err != nil {
			return err
		}
		fmt.Printf("推送：%s\n", &notice)
		return nil
	})
	defer client.Close()
	type step struct {
		cmd       uint32
		req, resp proto.Message
	}
	steps := []step{
		{uint32(gamev1.Command_COMMAND_LOGIN), &frameworkv1.LoginRequest{Ticket: token, AcceptPush: true}, new(frameworkv1.LoginResponse)},
		{uint32(gamev1.CommandPing), &gamev1.PingRequest{}, new(gamev1.PingResponse)},
		{uint32(gamev1.CommandCounterAdd), &gamev1.CounterAddRequest{Delta: *delta}, new(gamev1.CounterAddResponse)},
		{uint32(gamev1.CommandCounterGet), &gamev1.CounterGetRequest{}, new(gamev1.CounterGetResponse)},
		{uint32(gamev1.CommandShopGet), &gamev1.ShopGetRequest{OfferId: 1001}, new(gamev1.ShopGetResponse)},
	}
	if *buyOffer != 0 {
		steps = append(steps, step{uint32(gamev1.CommandShopBuy), &gamev1.ShopBuyRequest{OperationId: *operationID, OfferId: *buyOffer, Quantity: *quantity}, new(gamev1.ShopBuyResponse)}, step{uint32(gamev1.CommandAssetsGet), &gamev1.AssetsGetRequest{}, new(gamev1.AssetsGetResponse)})
	}
	if *nickname != "" {
		steps = append(steps, step{uint32(gamev1.CommandProfileRename), &gamev1.ProfileRenameRequest{OperationId: *operationID, Nickname: *nickname}, new(gamev1.ProfileRenameResponse)}, step{uint32(gamev1.CommandProfileGet), &gamev1.ProfileGetRequest{}, new(gamev1.ProfileGetResponse)})
	}
	if *notifyPlayer != 0 {
		steps = append(steps, step{uint32(gamev1.CommandNotifySend), &gamev1.NotifySendRequest{RealmId: uint32(*notifyRealm), PlayerId: *notifyPlayer, Text: *notifyText}, new(gamev1.NotifySendResponse)})
	}
	if *likePlayer != 0 {
		steps = append(steps, step{uint32(gamev1.CommandSocialLike), &gamev1.SocialLikeRequest{RealmId: uint32(*likeRealm), PlayerId: *likePlayer, OperationId: *likeOperationID}, new(gamev1.SocialLikeResponse)})
	}
	if *likeQuery {
		steps = append(steps, step{uint32(gamev1.CommandSocialGet), &gamev1.SocialGetRequest{}, new(gamev1.SocialGetResponse)})
	}
	for i, step := range steps {
		if err := client.Exchange(uint64(i+1), step.cmd, step.req, step.resp, clientTimeout); err != nil {
			return err
		}
		fmt.Printf("%d: %s\n", step.cmd, step.resp)
	}
	if *listen {
		signals := make(chan os.Signal, 1)
		signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
		defer signal.Stop(signals)
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		id := uint64(len(steps) + 1)
		for {
			select {
			case <-signals:
				return nil
			case <-client.Done():
				return client.Err()
			case <-ticker.C:
				if err := client.Exchange(id, uint32(gamev1.CommandPing), &gamev1.PingRequest{}, &gamev1.PingResponse{}, clientTimeout); err != nil {
					return err
				}
				id++
			}
		}
	}
	return nil
}

// resolveLoginToken 解析普通登录和本地测试登录；测试登录只在客户端本地生成短期票据，线上协议仍然只接收正常票据。
func resolveLoginToken(testPlayer int64, provided, authKey string, realm uint32, now time.Time) (string, error) {
	provided = strings.TrimSpace(provided)
	if testPlayer < 0 {
		return "", fmt.Errorf("-test-player 必须是正数")
	}
	if testPlayer != 0 && provided != "" {
		return "", fmt.Errorf("-test-player 不能与 GAME_TOKEN 同时使用")
	}
	if testPlayer == 0 {
		if provided == "" {
			return "", fmt.Errorf("请在 GAME_TOKEN 设置登录票据，或使用 -test-player")
		}
		return provided, nil
	}
	if authKey == "" {
		return "", fmt.Errorf("测试登录需要 GAME_AUTH_KEY；请在 .env 或环境变量中设置")
	}
	signer, err := auth.New([]byte(authKey), realm)
	if err != nil {
		return "", fmt.Errorf("创建测试登录签发器失败: %w", err)
	}
	token, err := signer.Sign(testPlayer, now, 5*time.Minute)
	if err != nil {
		return "", fmt.Errorf("生成测试登录票据失败: %w", err)
	}
	return token, nil
}
