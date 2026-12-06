package main

import (
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"example.local/demo/client/internal/clientconfig"
	"example.local/demo/client/internal/guiprotocol"
	gamev1 "example.local/demo/gen/client/v1"
	"example.local/demo/internal/platform/dotenv"
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/app"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"
	frameworkv1 "github.com/luguanlin1992/quickgame-oss/QuickGameCore/gen/framework/v1"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/protocol/wire/clientwire"
	"github.com/luguanlin1992/quickgame-oss/QuickGameCore/server/auth"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const guiHeartbeatInterval = 30 * time.Second

type guiConfig struct {
	playerID int64
	realmID  uint32
	authKey  string
}

// parseGUIConfig 校验测试登录所需的本地参数；密钥只从环境映射读取，不进入 GUI 表单。
func parseGUIConfig(values map[string]string, args ...string) (guiConfig, error) {
	if len(args) == 0 || strings.TrimSpace(args[0]) == "" {
		return guiConfig{}, fmt.Errorf("必须填写测试玩家 ID")
	}
	playerID, err := strconv.ParseInt(strings.TrimSpace(args[0]), 10, 64)
	if err != nil || playerID <= 0 {
		return guiConfig{}, fmt.Errorf("测试玩家 ID 必须是正整数")
	}
	realmID := uint64(1)
	if len(args) > 1 && strings.TrimSpace(args[1]) != "" {
		realmID, err = strconv.ParseUint(strings.TrimSpace(args[1]), 10, 32)
		if err != nil || realmID == 0 {
			return guiConfig{}, fmt.Errorf("区服 ID 必须是正整数")
		}
	}
	authKey := strings.TrimSpace(values["GAME_AUTH_KEY"])
	if authKey == "" {
		return guiConfig{}, fmt.Errorf("GAME_AUTH_KEY 未设置，无法生成测试登录票据")
	}
	return guiConfig{playerID: playerID, realmID: uint32(realmID), authKey: authKey}, nil
}

type requestIDs struct{ value atomic.Uint64 }

func (ids *requestIDs) Next() uint64 { return ids.value.Add(1) }

// runHeartbeat 按固定间隔发送无状态 Ping；stop 关闭后不再发起新的请求。
// ping 返回错误时立即结束，避免在已失效的连接上持续创建请求。
func runHeartbeat(stop <-chan struct{}, interval time.Duration, ping func(uint64) error, nextID func() uint64) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			if err := ping(nextID()); err != nil {
				return
			}
		}
	}
}

type guiApp struct {
	window fyne.Window

	address       *widget.Entry
	player        *widget.Entry
	realm         *widget.Entry
	caFile        *widget.Entry
	tls           *widget.Check
	connect       *widget.Button
	protocol      *widget.Select
	form          *fyne.Container
	send          *widget.Button
	records       *widget.RichText
	recordsScroll *container.Scroll
	status        *widget.Label
	recordText    string

	definitions   []guiprotocol.Definition
	fields        map[protoreflect.FieldNumber]*widget.Entry
	selected      *guiprotocol.Definition
	unsupported   bool
	client        *clientwire.Client
	clientTimeout time.Duration // 单次请求等待响应的时限，来自 GAME_CLIENT_TIMEOUT。
	ids           requestIDs
}

func newApp() *guiApp {
	application := app.NewWithID("example.local.demo.gui-client")
	records, recordsScroll := newRequestRecords()
	a := &guiApp{
		address:       widget.NewEntry(),
		player:        widget.NewEntry(),
		realm:         widget.NewEntry(),
		caFile:        widget.NewEntry(),
		connect:       widget.NewButton("连接并登录", nil),
		protocol:      widget.NewSelect(nil, nil),
		form:          container.NewVBox(),
		send:          widget.NewButton("发送请求", nil),
		records:       records,
		recordsScroll: recordsScroll,
		status:        widget.NewLabel("未连接"),
		definitions:   guiprotocol.Definitions(),
		fields:        make(map[protoreflect.FieldNumber]*widget.Entry),
	}
	a.window = application.NewWindow("Demo 协议客户端")
	a.address.SetText("127.0.0.1:9000")
	a.realm.SetText("1")
	a.address.SetPlaceHolder("服务地址，例如 127.0.0.1:9000")
	a.player.SetPlaceHolder("测试玩家 ID")
	a.caFile.SetPlaceHolder("TLS CA 文件，可选")
	a.tls = widget.NewCheck("启用 TLS", nil)
	a.protocol.Options = make([]string, len(a.definitions))
	for i := range a.definitions {
		a.protocol.Options[i] = a.definitions[i].Name
	}
	a.protocol.OnChanged = func(string) { a.rebuildForm() }
	a.connect.OnTapped = a.connectAsync
	a.send.OnTapped = a.sendAsync
	a.protocol.Disable()
	a.send.Disable()
	return a
}

func (a *guiApp) buildWindow() fyne.Window {
	a.window.Resize(fyne.NewSize(1100, 760))
	connection := container.NewVBox(
		widget.NewLabel("连接设置"),
		container.NewGridWithColumns(2, widget.NewLabel("服务地址"), a.address, widget.NewLabel("测试玩家 ID"), a.player, widget.NewLabel("区服 ID"), a.realm, a.tls, a.caFile, a.connect),
	)
	protocol := container.NewBorder(widget.NewLabel("协议"), nil, nil, a.send, container.NewVBox(a.protocol, a.form))
	content := container.NewBorder(connection, a.status, nil, nil, container.NewHSplit(protocol, container.NewBorder(widget.NewLabel("请求记录"), nil, nil, nil, a.recordsScroll)))
	a.window.SetContent(content)
	a.window.SetCloseIntercept(func() {
		if a.client != nil {
			a.client.Close()
			a.client = nil
		}
		a.window.Close()
	})
	return a.window
}

func (a *guiApp) connectAsync() {
	a.connect.Disable()
	a.status.SetText("连接中…")
	go func() {
		if err := a.connectClient(); err != nil {
			a.setStatusError(err)
			fyne.Do(func() { a.connect.Enable() })
			return
		}
		fyne.Do(func() {
			a.status.SetText("已连接并登录")
			a.connect.SetText("已连接")
			a.protocol.Enable()
			a.send.Enable()
			a.rebuildForm()
		})
	}()
}

func (a *guiApp) connectClient() error {
	if err := dotenv.Load(".env"); err != nil {
		return err
	}
	if err := dotenv.Load(".env_client"); err != nil {
		return err
	}
	clientTimeout, err := clientconfig.LoadTimeout()
	if err != nil {
		return err
	}
	a.clientTimeout = clientTimeout
	env := make(map[string]string)
	for _, item := range os.Environ() {
		key, value, ok := strings.Cut(item, "=")
		if ok {
			env[key] = value
		}
	}
	settings, err := parseGUIConfig(env, a.player.Text, a.realm.Text)
	if err != nil {
		return err
	}
	signer, err := auth.New([]byte(settings.authKey), settings.realmID)
	if err != nil {
		return fmt.Errorf("创建测试登录签发器失败: %w", err)
	}
	token, err := signer.Sign(settings.playerID, time.Now(), 5*time.Minute)
	if err != nil {
		return fmt.Errorf("生成测试登录票据失败: %w", err)
	}
	addr := strings.TrimSpace(a.address.Text)
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	conn, err := dialGUIConnection(dialer, addr, a.tls.Checked, strings.TrimSpace(a.caFile.Text))
	if err != nil {
		return err
	}
	client := clientwire.New(conn, func(msg *frameworkv1.Envelope) error {
		a.appendRecord(formatPush(msg))
		return nil
	})
	a.client = client
	if err := client.Exchange(a.ids.Next(), 1, &frameworkv1.LoginRequest{Ticket: token, AcceptPush: true}, new(frameworkv1.LoginResponse), clientTimeout); err != nil {
		client.Close()
		a.client = nil
		return fmt.Errorf("登录失败: %w", err)
	}
	go runHeartbeat(client.Done(), guiHeartbeatInterval, func(id uint64) error {
		return client.Exchange(id, uint32(gamev1.CommandPing), &gamev1.PingRequest{}, new(gamev1.PingResponse), clientTimeout)
	}, a.ids.Next)
	a.appendRecord(fmt.Sprintf("登录成功 player=%d realm=%d", settings.playerID, settings.realmID))
	return nil
}

func formatPush(msg *frameworkv1.Envelope) string {
	if msg == nil {
		return "推送：空消息"
	}
	if msg.Command == uint32(gamev1.PushCommand_PUSH_NOTICE) {
		notice := new(gamev1.NoticePush)
		if err := proto.Unmarshal(msg.Body, notice); err == nil {
			body, formatErr := guiprotocol.FormatMessage(notice)
			if formatErr == nil {
				return fmt.Sprintf("推送 command=%d\n%s", msg.Command, body)
			}
		}
	}
	return fmt.Sprintf("推送 command=%d\n无法解析推送内容（%d 字节）", msg.Command, len(msg.Body))
}

func dialGUIConnection(dialer *net.Dialer, address string, useTLS bool, caFile string) (net.Conn, error) {
	if useTLS {
		cfg := &tls.Config{MinVersion: tls.VersionTLS12}
		if caFile != "" {
			data, err := os.ReadFile(caFile)
			if err != nil {
				return nil, err
			}
			cfg.RootCAs = x509.NewCertPool()
			if !cfg.RootCAs.AppendCertsFromPEM(data) {
				return nil, fmt.Errorf("无有效 CA 证书")
			}
		}
		return tls.DialWithDialer(dialer, "tcp", address, cfg)
	}
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("非回环地址必须启用 TLS")
	}
	return dialer.Dial("tcp", address)
}

func (a *guiApp) rebuildForm() {
	index := a.protocol.SelectedIndex()
	if index < 0 || index >= len(a.definitions) {
		return
	}
	a.selected = &a.definitions[index]
	a.fields = make(map[protoreflect.FieldNumber]*widget.Entry)
	a.unsupported = false
	items := []fyne.CanvasObject{}
	descriptor := a.selected.NewRequest().ProtoReflect().Descriptor()
	fields := descriptor.Fields()
	if fields.Len() == 0 {
		items = append(items, widget.NewLabel("该协议无需填写字段"))
	}
	for i := 0; i < fields.Len(); i++ {
		field := fields.Get(i)
		entry := widget.NewEntry()
		entry.SetPlaceHolder(field.JSONName())
		a.fields[field.Number()] = entry
		label := widget.NewLabel(fmt.Sprintf("%s (%s)", field.JSONName(), field.Kind()))
		if field.IsMap() || field.Cardinality() == protoreflect.Repeated || field.Kind() == protoreflect.MessageKind {
			a.unsupported = true
			label.SetText(fmt.Sprintf("%s (%s，暂不支持)", field.JSONName(), field.Kind()))
			entry.Disable()
		}
		items = append(items, container.NewGridWithColumns(2, label, entry))
	}
	a.form.Objects = items
	a.form.Refresh()
	if a.client != nil && !a.unsupported {
		a.send.Enable()
	} else {
		a.send.Disable()
	}
}

func (a *guiApp) sendAsync() {
	if a.client == nil || a.selected == nil {
		return
	}
	definition := *a.selected
	values := make(map[protoreflect.FieldNumber]string, len(a.fields))
	for number, entry := range a.fields {
		values[number] = entry.Text
	}
	id := a.ids.Next()
	go func() {
		request := definition.NewRequest()
		if err := guiprotocol.BuildRequest(request, values); err != nil {
			a.appendRecord(fmt.Sprintf("请求构造失败 command=%d: %v", definition.Command, err))
			return
		}
		requestText, _ := guiprotocol.FormatMessage(request)
		a.appendRecord(fmt.Sprintf("请求 #%d %s\n%s", id, definition.Name, requestText))
		response := definition.NewResponse()
		if err := a.client.Exchange(id, definition.Command, request, response, a.clientTimeout); err != nil {
			a.appendRecord(fmt.Sprintf("响应 #%d 失败：%v", id, err))
			return
		}
		responseText, _ := guiprotocol.FormatMessage(response)
		a.appendRecord(fmt.Sprintf("响应 #%d 成功\n%s", id, responseText))
	}()
}

func (a *guiApp) appendRecord(text string) {
	fyne.Do(func() {
		a.recordText += time.Now().Format("15:04:05 ") + text + "\n\n"
		a.records.Segments = []widget.RichTextSegment{&widget.TextSegment{
			Style: widget.RichTextStyleInline,
			Text:  a.recordText,
		}}
		a.records.Refresh()
		a.recordsScroll.ScrollToBottom()
	})
}

// newRequestRecords 创建请求记录展示区。RichText 不参与输入，也不使用 disabled 状态，
// 避免 Fyne 将正常记录文本按禁用控件的低对比度颜色渲染。
func newRequestRecords() (*widget.RichText, *container.Scroll) {
	records := widget.NewRichTextWithText("")
	records.Wrapping = fyne.TextWrapWord
	return records, container.NewVScroll(records)
}

func (a *guiApp) setStatusError(err error) {
	a.appendRecord("错误：" + err.Error())
	fyne.Do(func() { a.status.SetText("错误：" + err.Error()) })
}
