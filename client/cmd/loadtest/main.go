// loadtest 使用独立玩家模拟逐步加压与持续在线，测量当前负载下的容量表现。
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"example.local/demo/internal/platform/dotenv"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	var o options
	var realm uint
	var envFile, output string
	flag.StringVar(&envFile, "env", ".env", "受信任压测机的配置文件，读取 GAME_AUTH_KEY 和 GAME_REALM_ID")
	flag.StringVar(&o.addr, "addr", "127.0.0.1:9000", "TCP 服务地址")
	flag.IntVar(&o.clients, "clients", 1000, "目标客户端数")
	flag.IntVar(&o.ramp, "ramp", 100, "每秒新增客户端数")
	flag.DurationVar(&o.duration, "duration", time.Minute, "全部登录尝试结束后的保压时间")
	flag.DurationVar(&o.interval, "interval", time.Second, "每客户端请求开始之间的最小间隔")
	flag.DurationVar(&o.timeout, "timeout", 5*time.Second, "建连或单次请求超时")
	flag.DurationVar(&o.reportEvery, "report-every", 5*time.Second, "进度输出间隔")
	flag.StringVar(&o.scenario, "scenario", "ping", "场景：ping 或 counter")
	flag.UintVar(&realm, "realm", 0, "区服 ID，默认读取 GAME_REALM_ID，未设置则为 1")
	flag.Int64Var(&o.startPlayer, "start-player", 1000000, "起始玩家 ID，不同压测进程使用不重叠区间")
	flag.BoolVar(&o.useTLS, "tls", false, "启用 TLS 并验证服务端证书")
	flag.StringVar(&o.ca, "ca", "", "可选 CA PEM 文件")
	flag.StringVar(&o.serverName, "server-name", "", "TLS 证书名称")
	flag.StringVar(&output, "output", "", "可选最终 JSON 报告路径")
	flag.Parse()
	if flag.NArg() != 0 {
		return fmt.Errorf("不接受位置参数")
	}
	if err := dotenv.Load(envFile); err != nil {
		return err
	}
	o.key = os.Getenv("GAME_AUTH_KEY")
	if realm == 0 {
		realm = 1
		if value := os.Getenv("GAME_REALM_ID"); value != "" {
			n, err := strconv.ParseUint(value, 10, 32)
			if err != nil || n == 0 {
				return fmt.Errorf("GAME_REALM_ID 必须是正 uint32")
			}
			realm = uint(n)
		}
	}
	if uint64(realm) > uint64(^uint32(0)) {
		return fmt.Errorf("realm 超出 uint32 范围")
	}
	o.realm = uint32(realm)
	if err := o.validate(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	fmt.Printf("开始压测 addr=%s scenario=%s clients=%d ramp=%d/s interval=%s hold=%s players=%d..%d\n", o.addr, o.scenario, o.clients, o.ramp, o.interval, o.duration, o.startPlayer, o.startPlayer+int64(o.clients-1))
	r, err := runLoad(ctx, o, printReport)
	if err != nil {
		return err
	}
	fmt.Printf("最终报告：停止前在线=%d 保压=%.1fs\n", r.OnlineAtStop, r.HoldSeconds)
	printReport(r)
	data, err := json.MarshalIndent(struct {
		Scenario    string `json:"scenario"`
		Target      int    `json:"target_clients"`
		Ramp        int    `json:"ramp_per_second"`
		Interval    string `json:"request_interval"`
		Duration    string `json:"requested_hold"`
		Interrupted bool   `json:"interrupted"`
		Report      report `json:"report"`
	}{o.scenario, o.clients, o.ramp, o.interval.String(), o.duration.String(), ctx.Err() != nil, r}, "", "  ")
	if err != nil {
		return err
	}
	if output != "" {
		if err = os.WriteFile(output, append(data, '\n'), 0600); err != nil {
			return err
		}
		fmt.Printf("JSON 报告：%s\n", output)
	}
	if len(r.Errors) > 0 {
		b, _ := json.Marshal(r.Errors)
		fmt.Printf("错误分类：%s\n", b)
	}
	if ctx.Err() != nil {
		return fmt.Errorf("压测已中断，已输出部分报告")
	}
	if r.LoginFailed > 0 || r.Failed > 0 || r.Disconnected > 0 || r.OnlineAtStop < o.clients {
		return fmt.Errorf("本次负载存在失败或未达到目标在线数，请检查统计")
	}
	return nil
}

func printReport(r report) {
	fmt.Printf("%.1fs 尝试=%d 登录=%d 失败=%d 在线=%d 峰值=%d 断线=%d 登录成功率=%.2f%% 请求成功=%d 失败=%d 取消=%d 成功率=%.2f%% 累计成功RPS=%.1f P95=%dms P99=%dms\n", r.ElapsedSeconds, r.Attempted, r.LoggedIn, r.LoginFailed, r.Online, r.PeakOnline, r.Disconnected, r.LoginSuccessPercent, r.Succeeded, r.Failed, r.Canceled, r.RequestSuccessPercent, r.SuccessRPS, r.P95Millis, r.P99Millis)
}
