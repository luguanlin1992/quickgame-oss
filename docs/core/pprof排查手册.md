# pprof 排查手册

本文面向本仓库的 Go 服务。`pprof` 用采样数据回答“CPU 时间花在哪里、哪些分配还活着、哪里持续分配、goroutine 卡在哪里”；它不能单凭一张图证明内存泄漏或解释一次请求的完整耗时。先确认症状和时间窗口，再选对应的 profile。

## 1. 本项目怎样开启

| 进程 | 开关与监听地址 | 采集地址 |
|---|---|---|
| Demo 主服务 | `QuickGameBusiness/.env` 中设 `GAME_PPROF=true`，重启；管理端地址由 `GAME_HTTP_ADDR` 指定，默认 `127.0.0.1:9001` | `http://127.0.0.1:9001/debug/pprof/` |
| 独立 scene-server | 设 `GAME_PPROF=true`，并为**每个实例**设置不同的 `GAME_SCENE_PPROF_ADDR`，重启；多房间模板例子为 `127.0.0.1:6061`、`127.0.0.1:6062` | `http://<该实例地址>/debug/pprof/` |
| 框架接入方 | 装配 `server.Options{PProf: true, HTTPAddr: "127.0.0.1:9001", ...}`；如何切换取决于接入方是否把 `PProf` 接到运行时配置 | 对应管理 HTTP 地址 |

从**运行该进程的机器**检查，`curl -fsS http://127.0.0.1:9001/debug/pprof/` 应返回 profile 索引。以下命令以 Demo 主服务为例；分析 scene-server 时，把端口换成该实例的 pprof 端口。`GAME_PPROF` 默认关闭；采集结束后改回 `false` 并重启。管理端只允许绑定回环地址，但还要确认没有端口转发、反向代理或 sidecar 将其暴露出去。profile 可能包含堆内容、源码路径和进程参数，保存的文件也按敏感诊断资料处理。长时间 `profile`/`trace` 请求会保持连接，可能影响优雅停机等待。

> `block` 和 `mutex` 的 HTTP 端点可访问，不代表已经启用采样。当前仓库没有调用 `runtime.SetBlockProfileRate` 或 `runtime.SetMutexProfileFraction`；默认情况下这两类 profile 通常没有有用数据。若确需分析锁竞争，须在目标进程启动时加入采样设置，评估额外开销后再采集；仅改 `GAME_PPROF` 不会启用它们。

## 2. 浏览器页面逐项说明

这里区分两种网页：直接访问服务的 `/debug/pprof/` 是 Go 标准库的**采集入口和文本索引**；访问 `go tool pprof -http=127.0.0.1:8081 ...` 启动的本地网页才是**交互分析界面**。前者不会自动画火焰图。下面先解释你直接在浏览器里看到的页面。

### `/debug/pprof/` 首页：Count、Profile、Descriptions

首页的 `Count | Profile` 表由运行时当前注册的 profile 生成。点击名称默认进入 `?debug=1` 的文本输出；`Profile Descriptions` 是各项的简短英文说明。**Count 的含义因条目而异，不能把整列看成“资源用了多少”。**

| 页面条目 | 首页 Count 的含义 | 点开能看到什么、用于什么 |
|---|---|---|
| `allocs` | 内存分配 profile 的**栈记录数**，不是总分配次数或字节数 | 按分配调用栈列出历史分配；看累计分配压力。 |
| `heap` | 堆 profile 的**栈记录数**，不是当前堆字节数 | 按分配调用栈列出存活和累计分配；可加 `?gc=1&debug=1` 看 GC 后快照。 |
| `goroutine` | 当前 goroutine 数，包含处理本次 pprof 请求的 goroutine | `?debug=1` 把相同栈归组；页面底部的 `full goroutine stack dump` 链接对应 `?debug=2`，逐个展开完整栈。 |
| `block` | 阻塞 profile 的**栈记录数**，不是等待中的 goroutine 数 | 查同步原语等待位置；当前项目默认未启用采样，`0` 不能证明没有阻塞。 |
| `mutex` | 互斥竞争 profile 的**栈记录数**，不是锁数量 | 查导致竞争的持锁栈；当前项目默认未启用采样。 |
| `threadcreate` | 线程创建 profile 的**栈记录数**，不是当前 OS 线程数 | 查哪些栈曾引发线程创建。 |
| `profile` | 通常显示 `0`；它是采集 CPU 的入口，不是常驻计数 profile | 点开后等待默认 30 秒，浏览器通常下载二进制 CPU profile；用 `?seconds=5` 可缩短。 |
| `trace` | 通常显示 `0`；它是运行时事件采集入口 | 默认采 1 秒并下载二进制 trace，需 `go tool trace` 分析。 |
| `cmdline` | 通常显示 `0` | 返回进程启动命令行，参数以 NUL 字节分隔；可能含敏感参数。 |
| `symbol` | 通常显示 `0` | 地址到函数名的符号解析接口，供工具使用，不是性能指标。 |

如果运行时或应用注册了其他 profile，首页还会多出相应条目；例如较新 Go 版本可能出现 `goroutineleak`。其 `Count` 和输出需按该 profile 的定义解释，不能套用上述其他条目的单位。首页计数只是**打开页面那一刻的快照**；刷新才能得到新值。尤其 `heap=50` 不能解释成 50 MB，`block=10` 不能解释成 10 个 goroutine 被卡住。计数定义来自 [`runtime/pprof.Profile.Count`](https://pkg.go.dev/runtime/pprof#Profile.Count)，首页生成方式见 [`net/http/pprof.Index`](https://pkg.go.dev/net/http/pprof#Index)。

### 点进 `heap?debug=1` 后的数字

页面开头形如 `heap profile: A: B [C: D] @ heap/R`，每条栈记录也有 `a: b [c: d] @ ...`：前一组是**仍存活的对象数、字节数**，方括号内是**累计分配的对象数、字节数**；`R` 是 legacy 文本格式的采样率标记，出于兼容原因不等于实际 `runtime.MemProfileRate`。它们是采样数据，不能当作精确内存账本。栈下面的函数和源码位置表示**对象当初在哪里分配**，不表示现在由哪个字段引用。若要减少尚未回收对象的干扰，在地址末尾加 `?gc=1&debug=1`；这会触发 GC，可能造成短时扰动。`heap?debug=1` 与 `allocs?debug=1` 都会显示存活值和累计值；看方括号中的累计列可分析历史分配，但不能直接证明泄漏。二者的默认观察维度区别主要体现在 `debug=0` 的二进制 profile 中。

文本底部常见的 `# runtime.MemStats` 是另一组**进程级运行时统计**；它与上面的堆采样数据来源和精度不同。常用字段：

| 字段 | 单位 | 怎么看 |
|---|---|---|
| `Alloc` / `HeapAlloc` | 字节 | 当前已分配的 Go 堆对象字节；二者相同。可能包含尚未完成回收的不可达对象。 |
| `TotalAlloc` | 字节 | 进程启动以来累计分配的堆字节，只增不减；看两次采样的差值。 |
| `Mallocs` / `Frees` | 次 | 累计分配和释放对象数；`Mallocs - Frees` 是当前对象数。 |
| `HeapObjects` | 个 | 当前堆对象数；与 `Mallocs - Frees` 对应。 |
| `HeapSys` | 字节 | Go 运行时向 OS 为堆保留的虚拟地址空间，不等于 RSS。 |
| `HeapIdle` | 字节 | 当前空闲堆 span；可能仍留在进程，也可能已返还 OS。 |
| `HeapInuse` | 字节 | 正在使用的堆 span 容量，包含对象间未用空间；通常大于 `HeapAlloc`。 |
| `HeapReleased` | 字节 | 空闲堆中已返还 OS 的物理内存；`HeapIdle - HeapReleased` 可粗看仍留作复用的空闲容量。 |
| `Stack` | 字节 | `StackInuse / StackSys`，goroutine/线程栈相关用量。 |
| `Sys` | 字节 | Go 运行时从 OS 获取或保留的总虚拟地址空间统计，不等于进程 RSS。 |
| `NextGC` / `NumGC` | 字节 / 次 | 下一次 GC 目标阈值、已完成的 GC 次数；结合时间差判断 GC 频率。 |
| `GCCPUFraction` | 比例 | 自进程启动起，GC 使用的可用 CPU 时间比例；不是当前一秒的 GC CPU。 |

字段的精确定义见 [runtime.MemStats](https://pkg.go.dev/runtime#MemStats)。若页面还有 `MaxRSS`，它是支持该平台时报告的**历史最大** RSS，不是当前 RSS。`TotalAlloc` 持续上升是正常现象；判断泄漏更要看相近负载下 GC 后的 `HeapAlloc` / `HeapObjects` 是否持续抬高。

### 纯浏览器怎么初步排查

1. **goroutine 增长**：从首页 `goroutine` 的 Count，或 `goroutine?debug=1` 的 `goroutine profile: total N` 记录数量；再打开 `goroutine?debug=2` 查看逐条完整栈。隔一段时间、在相近流量下重复记录；数量持续涨且同类栈越积越多，再沿启动、取消和退出路径排查。
2. **内存增长**：分别打开两次 `heap?gc=1&debug=1`，记录采集时间、流量、`HeapAlloc`、`HeapObjects`、`NumGC`，再看前面的分配栈。文本可以初步定位，但两份二进制 profile 做差分更容易看热点增量。
3. **CPU 高**：打开 `profile?seconds=15` 会下载采样文件，**服务自带首页不会解释这份二进制**；需要 pprof 分析界面或命令行看热点。
4. **请求慢但 CPU 不高**：看 `goroutine?debug=2` 中的重复等待栈；`trace?seconds=5` 下载后需交给 trace 查看调度和等待时序。`block`、`mutex` 默认未启用采样，不要拿首页的 `0` 直接下结论。

### 如果看到的是 `go tool pprof -http` 网页

这个网页读取的是**已采集的一份 profile**，并不自动代表实时状态。左上角或页面标题先确认 profile 类型和单位；CPU 是时间，heap 可切换存活字节/对象数，allocs 可看累计分配。常见视图如下，菜单名称可能随 pprof 版本略变：

| 视图 | 看什么 | 如何读 |
|---|---|---|
| `Top` | 函数排名 | `Flat` 是函数自身，`Cum` 含下游调用；点 `Cum` 可按累计值排序。 |
| `Graph` | 调用图 | 框是函数，箭头是调用关系；边上的值是沿这条调用路径归因的样本值，不是调用次数。 |
| `Flame Graph` | 调用栈宽度 | 宽度与该 profile 的样本值成比例；**不是请求耗时的时间轴**。颜色通常用于区分包，不代表严重程度。 |
| `Peek` | 某函数的调用者和被调用者 | 先找热点，再查是谁调用它。 |
| `Source` / `Disassemble` | 源码行 / 汇编级采样值 | 每行的自身值和累计值可帮助定位语句；需要匹配的源码或二进制。 |
| `Tags` | 样本标签及分布 | 仅在采集时有标签才有分析价值。 |

页面的 `Focus` / `Ignore` 是按**包含匹配函数的整条样本栈**筛选；`Show` / `Hide` 主要控制显示的节点。筛选可能改变 `Total` 或隐藏路径，比较前先清空筛选。图太空或找不到小热点时检查 `nodefraction`、`edgefraction`、`nodecount`；图太乱时适当提高阈值。细节参见 [pprof 上游网页说明](https://github.com/google/pprof/blob/main/doc/README.md#views)。

## 3. 先按症状选工具

| 现象 | 首选 | 想回答的问题 |
|---|---|---|
| 某实例 CPU 持续高 | `profile`（CPU） | 正在运行的代码把 CPU 用在何处？ |
| Go 堆持续增长、GC 后仍不回落 | `heap` 的 `inuse_space` / `inuse_objects`，分时段比较 | 哪些分配点留住了对象？ |
| GC 频繁、吞吐下降，但堆不一定增长 | `allocs` 的 `alloc_space` / `alloc_objects` | 哪些路径制造分配压力？ |
| goroutine 数持续增长 | 两次 `goroutine` 快照、`debug=2` 栈 | 哪类 goroutine 未退出、在等待什么？ |
| CPU 不高但请求慢 | goroutine 栈、`trace`；必要时启用 `block`/`mutex` | 是调度、同步等待、系统调用还是外部依赖？ |
| 锁竞争明显 | 启用采样后看 `mutex`，必要时看 `block` | 哪个持锁路径导致等待；等待发生在哪里？ |
| 线程数量异常 | `threadcreate`，结合 trace 和系统指标 | 哪些栈引发 OS 线程创建？ |

对本项目，先把 `/debug/stats`、请求延迟、吞吐、CPU、RSS 和 goroutine 数在同一时间轴上对齐。`/debug/stats` 是业务与框架统计，不是 pprof 数据；它可帮助判断是玩家队列、出站积压或数据库准入等业务现象，再用 profile 定位代码路径。选择**正在出问题的那个进程**和能覆盖问题的窗口；一台机器上多个 scene-server 的样本不能混看。

## 4. 采集命令与 HTTP 参数

以下命令把样本保存为文件，便于复盘和比较。短暂故障可先采 5 秒；CPU 热点通常以能覆盖稳定负载的 15–30 秒样本更可靠。不要同时叠加多种高开销采集；在相近负载下顺序采集。

```sh
# CPU：seconds 是采样持续时间；不写时默认 30 秒。
curl -fsS -o cpu.pprof 'http://127.0.0.1:9001/debug/pprof/profile?seconds=15'
go tool pprof -top cpu.pprof

# 堆：gc=1 先执行一次 GC；适合确认 GC 后仍存活的对象，但会扰动现场。
curl -fsS -o heap.pprof 'http://127.0.0.1:9001/debug/pprof/heap?gc=1'
go tool pprof -sample_index=inuse_space -top heap.pprof

# 分配：可用 seconds=30 获取此窗口内的增量 profile，避免把进程启动以来的分配混进来。
curl -fsS -o allocs.pprof 'http://127.0.0.1:9001/debug/pprof/allocs?seconds=30'
go tool pprof -sample_index=alloc_space -top allocs.pprof

# 当前 goroutine；debug=2 输出可读的完整栈文本，供搜索重复等待点。
curl -fsS -o goroutines.txt 'http://127.0.0.1:9001/debug/pprof/goroutine?debug=2'
# 如需 pprof 聚合视图，采二进制格式（debug=0）。
curl -fsS -o goroutine.pprof 'http://127.0.0.1:9001/debug/pprof/goroutine'
go tool pprof -top goroutine.pprof

# 运行时 trace 是另一种格式，交给 go tool trace，而不是 go tool pprof。
curl -fsS -o trace.out 'http://127.0.0.1:9001/debug/pprof/trace?seconds=5'
go tool trace trace.out
```

HTTP 查询参数：

| 参数 | 适用端点 | 含义与注意点 |
|---|---|---|
| `seconds=N` | `profile`、`trace` | 采集 N 秒；`profile` 默认 30 秒，`trace` 默认 1 秒。采集时请求保持打开。 |
| `seconds=N` | `allocs`、`block`、`goroutine`、`heap`、`mutex`、`threadcreate` | 返回该时间段的**增量** profile；适合看一段负载期间的变化。不要把增量与累计快照直接比百分比。 |
| `gc=1` | `heap` | 取样前触发一次 GC，以减少尚未回收对象对存活堆判断的干扰；会改变现场及短时延迟。 |
| `debug=0/1/2` | profile 端点 | `0` 为 pprof 二进制格式（默认，供 `go tool pprof`）；`>0` 为文本。`goroutine?debug=2` 适合直接看各 goroutine 栈，文本不要再交给 pprof。 |

参数不能随意组合：`seconds` 增量采集与 `debug>0` 同时使用会返回 HTTP 400；`heap?seconds=N&gc=1` 走增量采集分支，**不会先执行 GC**。需要比较 GC 后存活堆时，分别用不带 `seconds` 的 `heap?gc=1` 采样。

浏览器打开 `/debug/pprof/` 可看当前 profile 列表和计数。`/cmdline` 返回进程启动参数；`/symbol` 用于符号解析，通常不需要手工调用。本文命令均使用 GET；本项目将标准 pprof 处理器显式挂到自建 mux，不能以标准库默认 mux 的路由规则推断这里的 HTTP 方法限制。具体参数定义见 [net/http/pprof 官方文档](https://pkg.go.dev/net/http/pprof)。

## 5. 读懂 pprof 的数字

先辨认文件头里的 `Type`、`Sample type`、`Total` 和单位；**同一列在不同 profile 里可能是 CPU 时间、字节、对象数或等待时间**。`go tool pprof -top 文件名` 的典型列如下：

| 列 | 意义 | 容易误读的地方 |
|---|---|---|
| `flat` | 样本直接落在该函数自身的值 | CPU 中是函数自身的采样时间；heap 中常是该分配点自身的估算量。`flat` 小不表示调用链不重要。 |
| `flat%` | `flat / Total` | 是本份 profile 的占比，不是整台机器 CPU 使用率或请求耗时占比。 |
| `sum%` | 按当前排序从上到下累加的 `flat%` | 用来判断前几项覆盖了多少样本；不是该函数的独立指标。 |
| `cum` | 函数自身及其调用链下游的累计值 | 同一个样本可计入多个上层函数的 `cum`；不能把多行 `cum` 相加。 |
| `cum%` | `cum / Total` | 高 `cum` 帮助找到业务入口和调用链，高 `flat` 帮助找到具体热点。 |

`Total` 对 CPU 是采到的**运行中 CPU 时间**，不等于墙钟时间：多核并行时可大于 `seconds`；进程在等待 I/O 时可能远小于 `seconds`。5 秒样本在低负载下可能只有少量 CPU 样本，百分比容易波动。`Dropped`、`nodefraction` 等过滤设置会隐藏小节点；看到的几行不一定覆盖全部开销。CPU profile 不衡量网络、数据库或锁等待的墙钟时长。官方图文示例见 [Profiling Go Programs](https://go.dev/blog/pprof)。

常用查看命令：

```sh
go tool pprof -top cpu.pprof                   # 自身热点，按 flat 排序
go tool pprof -top -cum cpu.pprof              # 上层调用链，按 cum 排序
go tool pprof -list='Handle|Execute' cpu.pprof # 匹配函数的源码行开销
go tool pprof -http=127.0.0.1:8081 cpu.pprof  # 本机 Web UI：图、火焰图、源码视图
```

交互模式可运行 `top`、`top -cum`、`list 函数名`、`web`、`help`；`web` 绘图可能需要 Graphviz，`-http` 可直接在浏览器中看多种视图。源码行、符号和调用关系最好用**生成该 profile 的同版本二进制/源码**分析；构建不同、内联或被裁剪的符号会影响定位。关注“业务调用者 → 库函数 → 运行时”的整条路径，例如 `runtime.mallocgc` 高时继续找是谁不断分配。

常用 `go tool pprof` 选项（属于**分析命令**，不要写进采集 URL）：

| 选项 | 用途 | 使用提示 |
|---|---|---|
| `-top` / `-top -cum` | 按自身开销 / 含下游开销排序 | 先找热点，再找调用者。 |
| `-list=正则` | 在匹配函数的源码行上标注样本 | 找到函数后看具体语句；源码版本必须匹配。 |
| `-http=127.0.0.1:8081` | 启动本机分析界面 | 可切换火焰图、调用图和源码视图；避免绑定公网地址。 |
| `-sample_index=名称` | 选择一份 profile 中的样本维度 | 内存常用下面四种；不要混淆字节与对象数。 |
| `-focus=正则` / `-ignore=正则` | 只保留 / 排除**经过匹配栈帧的整个样本** | 会改变 `Total`，比较前后须使用相同过滤条件。 |
| `-show=正则` / `-hide=正则` | 只显示 / 隐藏匹配的**节点** | 与 `focus`/`ignore` 不同，不是按整个样本筛选。隐藏节点不会让那段开销凭空消失。 |
| `-nodecount=N`、`-nodefraction=F`、`-edgefraction=F` | 控制报告中可见节点/边的数量和阈值 | 图太杂时收紧；查低频路径时放宽过滤。 |
| `-diff_base=旧文件` | 用旧样本作为基线显示新旧差值 | 两份样本需同类型、相近负载与采集条件；重点看绝对差值。 |

这些选项的准确定义见 [pprof 官方使用文档](https://github.com/google/pprof/blob/main/doc/README.md)。若本机运行 `go tool pprof` 报 `no such tool "pprof"`，先用 `go tool` 确认该 Go 安装是否包含它；可安装官方上游独立命令 `go install github.com/google/pprof@latest`，然后用 `$(go env GOPATH)/bin/pprof` 替换示例里的 `go tool pprof`。安装依赖网络，需在允许下载依赖的环境操作。

### 内存四种 sample index

`heap` 默认显示 `inuse_space`；`allocs` 默认显示 `alloc_space`。两者是同一批堆分配样本的不同默认观察角度，均为**采样估算**，不是逐字节账本。可显式切换：

| `-sample_index=` | 单位 | 用来回答 |
|---|---|---|
| `inuse_space` | 字节 | 哪些分配点的对象仍占着最多 Go 堆？ |
| `inuse_objects` | 个 | 哪些分配点留下最多对象？适合小对象数量问题。 |
| `alloc_space` | 字节 | 哪些分配点累计制造最多字节分配？适合 GC/分配压力。 |
| `alloc_objects` | 个 | 哪些分配点累计创建最多对象？适合频繁小分配。 |

`heap` 通常反映最近一次完成的 GC 时仍活着的对象；`gc=1` 可强制先回收一次。`alloc_space`/`alloc_objects` 是累计分配，**即使对象已经释放也会计入**，所以不能把 allocs 高直接判定为泄漏。反过来，RSS 包含栈、运行时元数据、尚未归还操作系统的内存及非 Go 内存；`inuse_space` 与 RSS 不应直接相等。判断泄漏要在相似负载、相同 GC 条件下比较多个时间点的存活堆和对象数，再沿分配栈检查引用是否仍有业务必要。定义见 [runtime/pprof 官方文档](https://pkg.go.dev/runtime/pprof)。

### 阻塞、锁与 goroutine

| profile | 样本值与归因位置 | 解读方式 |
|---|---|---|
| `goroutine` | 当前存活 goroutine 的栈，计数单位是 goroutine | 一次快照包含正常等待者；在相近负载下重复采集，查持续增长的同类栈。 |
| `block` | 被采样的**同步原语等待时间**；栈指向发生阻塞的位置 | 需先启用 `runtime.SetBlockProfileRate`。它不是所有 I/O 等待的通用计时器。 |
| `mutex` | 其他 goroutine 等待某锁的累计时间估算；栈主要指向结束争用的**持锁方** | 需先启用 `runtime.SetMutexProfileFraction`。多个等待者同时等 1 秒，累计值可超过 1 秒墙钟时间。 |
| `threadcreate` | 触发 OS 线程创建的栈与计数 | 不等于当前线程总数，需结合系统线程数及 trace 判断。 |

`block` 采样率单位是纳秒：`runtime.SetBlockProfileRate(1_000_000)` 的目标约为每 1 毫秒阻塞采一个样本；`0` 关闭。`runtime.SetMutexProfileFraction(5)` 平均约采 1/5 次竞争事件，`0` 关闭。这是**代码级运行时设置**，不是 pprof URL 参数；当前项目未提供环境变量直接调整。高采样率可能影响性能，临时诊断结束应关闭或回退。详见 [runtime 包文档](https://pkg.go.dev/runtime#SetBlockProfileRate)和 [runtime/pprof 文档](https://pkg.go.dev/runtime/pprof)。

## 6. 按故障现象操作

### CPU 飙高

1. 先核对 OS/容器 CPU、吞吐和异常实例，采覆盖高负载窗口的 `cpu.pprof`，记录开始时间、持续时间、流量与版本。
2. 用 `-top` 找自身热点，再用 `-top -cum` 和 `-list` 找业务调用者。`runtime.mallocgc`、`runtime.gcBgMarkWorker` 高时转看 `allocs` 与 GC；编码/哈希高时查看调用次数及单次输入大小。
3. 如果 CPU profile 的 `Total` 很小而请求仍慢，不要继续只盯 CPU；转查等待、trace 和下游服务。
4. 修复后用同类负载重新采集，比较吞吐、延迟、CPU 和热点绝对值；仅比较百分比会被分母变化误导。

### 堆、RSS 或 GC 异常

1. 在相近流量下保存 `heap-before.pprof`，等待问题增长后再保存 `heap-after.pprof`；尽量保持 `gc=1` 条件一致。
2. 分别查看 `inuse_space` 和 `inuse_objects`，追分配点及持有对象的业务生命周期。可运行 `go tool pprof -top -sample_index=inuse_space -diff_base=heap-before.pprof heap-after.pprof` 看增减；差分中的百分比不宜直接当占用率。
3. 如果存活堆稳定但 GC/CPU 高，改采带 `seconds` 的 `allocs`，比较单位请求的分配量与分配次数，检查反复序列化、拷贝、临时对象。
4. 如果 RSS 增而堆不增，继续查 OS 内存、栈、cgo/映射等；单靠 heap profile 不能解释全部 RSS。

### goroutine 不断增加或请求卡住

1. 隔几分钟分别保存 `goroutine?debug=2`，在相近负载下比较总数和重复栈。注意 HTTP 连接池、定时器和后台维护任务本来就会等待。
2. 对持续增长的栈追问“谁启动、退出条件是什么、取消是否传播、通道谁关闭”。`chan send`、`select`、`semacquire`、`IO wait` 只是状态线索，不自动等于泄漏。
3. 若卡顿是短暂的，采 `trace?seconds=5`，在 `go tool trace` 查看调度、GC、网络/系统调用和 goroutine 生命周期；必要时再临时启用 `block`/`mutex` 定位同步等待。

### 锁竞争或高延迟、低 CPU

1. 先排除数据库、网络和队列积压，确认慢请求与采样窗口重叠。
2. 需要代码级采样时，在目标进程明确设置 `SetBlockProfileRate` / `SetMutexProfileFraction` 后重启，分别采集 `block?seconds=30`、`mutex?seconds=30`。空 profile 先检查采样是否开启，不能据此断言没有竞争。
3. `block` 找等待者，`mutex` 找导致等待的持锁者。结合源码确认是否把 I/O、数据库事务或大量计算放进临界区；用 trace 验证延迟来源和时序。

## 7. 常见误区与收尾

- `404`：先确认 `GAME_PPROF=true` 后进程已**重启**、访问的是正确实例与管理端口；scene-server 的 pprof 不是主服务 9001 端口。
- `block`/`mutex` 全空：检查采样开关和采样时是否真的发生同步等待，不要只看端点是否存在。
- heap 很高：它展示分配点和存活对象的估算，不显示引用链；应结合代码、对象生命周期和多次快照，不要把单次高值等同泄漏。
- CPU 很低但延迟很高：CPU profile 不显示等待外部 I/O 的墙钟时间；改看 goroutine、trace、数据库/网络指标。
- goroutine 数大：仅说明某时刻存活数量；要比较变化趋势及重复栈，区别正常常驻任务与无法退出的任务。
- 分析完毕保存采集时间、目标实例、版本、负载和原始文件；关闭临时采样开关，把 `GAME_PPROF` 恢复为 `false` 并重启，再验证 `/debug/pprof/` 不可访问。

## 参考资料

- [Go `net/http/pprof`：端点与查询参数](https://pkg.go.dev/net/http/pprof)
- [Go `runtime/pprof`：各 profile 的采样语义](https://pkg.go.dev/runtime/pprof)
- [Go Diagnostics：按症状选择 profiling 与 tracing](https://go.dev/doc/diagnostics)
- [Profiling Go Programs：`top`、`cum`、`list` 的解释](https://go.dev/blog/pprof)
- [pprof 上游使用文档：命令行筛选与显示选项](https://github.com/google/pprof/blob/main/doc/README.md)
- [本仓库多项目接入指南](多项目接入指南.md#启用-pprof)与 [Demo README](../../QuickGameBusiness/README.md#临时采集-pprof)
