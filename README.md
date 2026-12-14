# phone2 · 手机端观测、资源调度与启动计时

`phone2` 是运行在 ARM64 HarmonyOS 手机上的 Go 命令行程序。它根据焦点窗口、控件树和可选的触摸事件汇总页面停留，向 [cloud2](https://github.com/BlancheNef/cloud2) 请求资源建议。手机负责保存个人行为规则、复核建议和执行动作。启动计时可以单独运行。

## 选择运行方式

先按[编译并部署到手机](#编译并部署到手机)上传 `observe`。在手机 shell 中进入 `/data/local/tmp/phone2`，根据目的选择命令。

| 目的 | 命令 | 配置和输出 |
| --- | --- | --- |
| 确认当前前台 | `./observe` | 打印窗口 ID、PID 和包名后退出 |
| 检查触摸与控件关联 | `./observe interactions <包名>...` | 仅在指定应用中观察交互，不联网 |
| 预览请求 | `./observe watch` | 不设置预测地址、行为目录和执行范围，切应用或明显换页时打印 v2 JSON |
| 在线预测 | `./observe watch` | 设置 `PHONE2_PREDICT_URL`，用请求编号配对建议，默认不执行 |
| [启用真实调度](#启用真实调度) | `./observe watch` | 另配执行范围、动作目录和手机回环端点，停止应用需单独授权 |
| [独立计时](#手动资源动作与首帧计时) | `./observe trace` | 输出 JSONL，可另存原始启动标记，测默认系统时只运行此命令 |

同一台手机只运行一个控件树采集器。`watch` 与 `interactions` 二选一，`trace` 可在另一个终端同时运行。程序不采集截图，过滤控件的 `text`、`hint`、`originalText`。预测日志仍可能包含安装列表、页面结构和个人行为，分享前请检查内容。

## 上一轮预测的反馈

云端可建议 `retain`、`prewarm`、`kill` 或 `none`。手机按发出请求时的 `kill_candidates` 核对 `kill` 回复。目标不在名单中，或与 `considered_target` 不一致时，拒绝更新预测记录。若该应用在回包后 45 秒内返回，表示停止它可能影响体验。内存回收统计供模型权衡，零扫描量也可以有候选。

`watch` 向 v2 服务声明 `feedback_window_ms=45000`。收到建议后，手机在本次观测会话内保留场景假设、可核对的后续行为、实际考虑的后台目标及理由。下次预测最多带一条相关的 `prediction_feedback`。只选已收到回复、来源页仍在近期轨迹里、且与本次切换一端有关的最近记录。进程重启后从空记录开始。原有本机调试日志仍记录请求及回复。

窗口从手机收到建议时起算。观察到目标切回时记录相对回包的毫秒数；回包前已返回单列。窗口未满为 `pending`，采样不完整且没有直接观察到返回为 `unknown_gap`，完整到期仍未见目标才写 `not_observed_in_window`。没有考虑目标时写 `no_target`。未执行的保留建议不代表节省了启动时延。旧服务不返回新字段时，手机仍可工作，不生成假想的反馈。

手机还会用旧请求实际发出的近期可见、已安装列表及当时前台重建保留候选。若旧回包后 45 秒内有候选切回，用 `observed_candidate_return` 记录首个直接观测到的候选及其时间。模型当初考虑的目标和这个客观结果可以不同；不会把另一个应用的返回误算成旧目标命中。

## 项目结构与测试

| 目录 | 内容 |
| --- | --- |
| [src/](src/) | [命令入口](src/main.go)、[实时循环](src/watch.go)、[手动实验命令](src/experiment.go) 和兼容已有脚本的回放测试入口。 |
| [src/observe/](src/observe/) | 前台窗口、控件树、触摸和手势关联，输出按时间排列的观测事件。 |
| [src/trajectory/](src/trajectory/) | 合并同页操作，维护近期轨迹和早期页面索引。 |
| [src/resource/](src/resource/) | 解析内存快照，计算内存回收和文件页重新读入的增量。 |
| [src/behavior/](src/behavior/) | 在手机上保存应用切换记录，刷新和检索个人行为规则。 |
| [src/predict/](src/predict/) | 构建 v2 请求、异步通信、预测反馈和离线回放。 |
| [src/action/](src/action/) | 手动命令和在线执行器共用的保留、预热和强制停止实现。 |
| [src/trace/](src/trace/) | HiTrace 采集与启动时延解析。 |
| [src/internal/record/](src/internal/record/) | 各模块共用的事件日志与私有文件写入。 |
| [tests/](tests/) | 跨模块测试。命令行回放测试用 [合成 trace](tests/testdata/calculator.ftrace) 验证输出的应用包名、启动时延和记录时间，无需连接手机或 ECS。 |

同包单元测试以 `_test.go` 结尾，和实现放在同一目录，可以直接验证包内逻辑。在仓库根目录用电脑本机的 Go 环境运行测试，再设置下一节的手机交叉编译变量。

```sh
go test ./...        # 全部测试
go test ./src/...    # 同包单元测试
go test ./tests/...  # 跨模块测试
go test -tags roleprobe ./src/...  # 含实验用页面选择器
```

## 编译并部署到手机

下面的步骤已在有 root 权限的 ARM64 HarmonyOS 手机上验证。电脑需要安装 Go（版本要求见 [go.mod](go.mod)）和 HDC。手机端需要能够运行 `hidumper` 并读取焦点进程的 `/proc/<pid>/cmdline`。`watch` 还需要 `uitest dumpLayout` 能导出焦点窗口的控件树。

用 USB 连接一台手机，在仓库根目录打开 PowerShell。先运行 `hdc list targets` 确认设备。仓库中的 `observe` 可能早于当前源码，部署前请重新编译。下列命令会覆盖当前目录中的同名文件。

```powershell
$env:GOOS = 'linux'
$env:GOARCH = 'arm64'
$env:CGO_ENABLED = '0'
go build -trimpath -o .\observe ./src

hdc shell 'mkdir -p /data/local/tmp/phone2'
hdc file send .\observe /data/local/tmp/phone2/observe
hdc shell 'chmod 700 /data/local/tmp/phone2/observe'
```

## 验证一次应用切换

在手机上打开计算器，执行下面的命令。切换到设置后，再执行一次同样的命令。

```powershell
hdc shell /data/local/tmp/phone2/observe
```

一次真机验证得到的两行输出如下，第一行对应计算器，第二行对应设置。

```text
window=147 pid=21870 bundle=com.huawei.hmos.calculator
window=161 pid=41396 bundle=com.huawei.hmos.settings
```

复测时，重点看 `bundle` 是否随前台应用切换。窗口 ID 和 PID 由系统分配，数值可以不同。采样失败时，程序向标准错误输出原因，并以状态码 `1` 退出。

## 本地观察真实交互

打开计算器，再启动下面的命令。需要能读取触屏的 root 设备。传入的每个包名都代表一个明确启用的普通应用。请只选择测试应用，避免输入敏感内容。

```powershell
hdc shell 'timeout -k 2 90 /data/local/tmp/phone2/observe interactions com.huawei.hmos.calculator com.huawei.hmos.settings'
```

等到 `interaction_ready`，连点三个数字、运算符、两个数字和等号，打开历史记录，滑动后返回。观察每次 `interaction` 和离开页面时的 `interaction_sequence`。最后一段在正常退出或收到 SIGTERM 时汇总。此命令不发送 HTTP、不调用行为归纳，也不输出整份预测请求。坐标、具体数字、控件文字和完整树都不写入交互日志。

普通 `watch` 默认保持原来的页面采样。需要把交互摘要放入近期轨迹时，在手机上为 `watch` 设置逗号分隔的 `PHONE2_INTERACTION_APPS`。例如，用下列方式在本地打印预测 JSON。保留原有的请求日志机制，日志中会包含已安装应用和近期页面结构。

```powershell
hdc shell 'PHONE2_PREDICT_URL= PHONE2_BEHAVIOR_DIR= PHONE2_INTERACTION_APPS=com.huawei.hmos.calculator,com.huawei.hmos.settings /data/local/tmp/phone2/observe watch'
```

仅在需要联网预测时配置 `PHONE2_PREDICT_URL`。应用列表限定触摸关联范围，`watch` 仍会观察其他应用的切换与页面。实现及局限见 [交互事件与页面关联](docs.md#交互事件与页面关联)。

## 实时观察滚动、换页和切换应用

手机上只运行一个控件树采集器。后台已有本项目的 `observe watch` 时，直接查看它的日志：

```powershell
hdc shell 'tail -n 20 /data/local/tmp/phone2/watch.log'
```

首次验证且尚未启动采集器时，将下例中的服务器地址替换为手机可达的 cloud2 地址，再从终端启动。环境变量由手机上的 shell 设置。

```powershell
hdc shell 'PHONE2_PREDICT_URL=http://server.example.com:4056/predict /data/local/tmp/phone2/observe watch'
```

看到 `baseline` 后，依次滚动列表、打开详情、切换应用，每一步停稳再看输出。相邻两帧有同一列表项发生位移时输出 `same_page_list_moved`；仅观测到条目增减时输出 `same_page_items_changed`。这两种事件描述界面变化，也可能由内容刷新引起。

同一应用出现新的页面结构，且下一次采样仍支持这次变化时，输出 `page_changed`。启用交互观测后，有手势证据时可在第一帧确认。前台包名改变时直接输出 `app_changed`，随后为新应用建立基准。采样之间很快发生又恢复的变化可能漏过。[实时观测实现](src/observe/observer.go)

每次预测先打印 `predict_request` 和一行完整的请求 JSON，再以相同的 `id` 打印 `predict_result`、HTTP 往返耗时和云端返回的完整 JSON。失败时打印 `predict_error`。多次切换的回复可能乱序，按本次进程内的编号配对。省略 `PHONE2_PREDICT_URL` 可使用原有的本地预览模式。

后台输出重定向到 `watch.log` 时，可在 PowerShell 中查看最近的结果和请求：

```powershell
hdc shell 'grep " predict_result " /data/local/tmp/phone2/watch.log | tail -3'
$last = hdc shell 'grep "^{" /data/local/tmp/phone2/watch.log | tail -1'
if ($last) { ($last | ConvertFrom-Json) | Select-Object event, trajectory, current, memory, last_decision | ConvertTo-Json -Depth 8 }
```

每次请求以 `schema_version: 2` 标记。`event` 指明本次切换，`trajectory` 最多保存 12 段已结束的页面停留，`current` 描述新页。`recently_visible` 另记最近 12 个不同应用，包含当前前台。它用来生成候选，无法证明后台进程仍然存活。[v2 请求示例](docs.md#v2-请求设计)

手机上传的 `memory` 含容量快照和可选的 `reclaim`。当前 cloud2 只把其中的回收窗口、直接扫描页数和文件页重新调入次数交给资源 Agent。窗口内的计数来自整机，无法单独衡量某个应用的驻留成本。

## 从一次操作到预测请求

从 [watch.go](src/watch.go) 可以顺着一次采样读完整个流程。

1. [Observer.Sample](src/observe/observer.go) 产生 `observe.Event`。本轮导出控件树失败时，仍保留此前已经观测到的应用切换。
2. [Summary.Accept](src/trajectory/summary.go) 将同页操作合并在当前停留中，遇到切换边界并拿到新页或缺页结果后生成 `trajectory.Snapshot`。
3. [NewRequest](src/predict/request.go) 将快照放进 v2 请求。[Sender](src/predict/sender.go) 结合历史反馈异步补充设备信息、匹配规则并发送，采样循环可继续运行。
4. 收到有效回复后，手机记录预测。启用调度时，[执行器](src/predict/execute.go) 重新检查停留编号、目标和前台状态，再决定是否调用动作模块。
5. 启用行为归纳后，确认过的应用切换另交给 [行为日志](src/behavior/journal.go)。`interactions` 本地模式只展示操作摘要，跳过预测请求和行为写入。

采样流程、事件含义和两轮真机超时对照见 [观测模块说明](docs.md)。

## 理解观测结果

窗口管理服务给出当前焦点的 `WinId`。程序在同一份窗口表中找到对应 PID，再从进程的 `cmdline` 读取名称。`bundle` 的判断依赖于焦点进程按包名命名。同一应用也可能拥有多个窗口。字段含义、读取过程和失败情况见 [observe 模块说明](docs.md)，对应代码见 [foreground.go](src/observe/foreground.go)。

## 行为记录、调度与计时

### 在手机上积累重访经历

在手机 shell 中为 `watch` 配置一个私有目录即可启用离线归纳。已有的采集器先正常退出，保持一台手机只有一个 `watch` 进程。

```sh
export PHONE2_PREDICT_URL=http://server.example.com:4056/predict
export PHONE2_BEHAVIOR_DIR=/data/local/tmp/phone2/behavior
./observe watch
```

每次应用切换只记录源和目标包名、两端的结构页面路径、发生时间。手机保存有大小上限的 `sessions.json`，重启和采样缺口会断开会话。每累计 24 次新切换，后台请求同一服务的 `POST /behavior`，按保留动作的 45 秒期限归纳重访规律，并将结果替换到本机 `rules.json`。归纳失败保留旧规则，下一批切换再试。在线请求只携带匹配这次切换的规则，同应用换页不会带上跨应用规则。未设置目录时保持原有行为。应在自己的云端部署支持此接口的版本。

已配置上述环境变量时也可以手动执行 `./observe behavior refresh`。用 `./observe predict replay request.json` 可将已过滤的 v2 请求和本机命中的规则一起发往服务，打印回包。省略 `PHONE2_PREDICT_URL` 时只打印组装好的请求。回放和归纳都不会执行保留或预热。

### 启用真实调度

仅在有权限的实验手机上启用。先把受信任的预测服务转发到手机的回环端口，再在手机 shell 中运行。示例允许计算器参与保留、预热和停止。强制停止可能中断后台任务并丢失未保存内容。

```sh
cd /data/local/tmp/phone2
PHONE2_PREDICT_URL=http://127.0.0.1:24056/predict \
PHONE2_ACTION_DIR="$PWD/leases" \
PHONE2_EXECUTE_APPS=com.huawei.hmos.calculator \
PHONE2_KILL_APPS=com.huawei.hmos.calculator \
./observe watch
```

- `PHONE2_EXECUTE_APPS` 留空时只记录。填写逗号分隔的包名或 `'*'` 开启执行。此时预测端点必须为 `http://127.0.0.1[:端口]/predict`，动作目录必须是绝对路径。
- 开启执行时，`PHONE2_KILL_APPS` 单独控制停止候选，默认为空。它须为执行范围的子集。两项均为 `'*'` 时，所有符合对应动作条件的应用都可参与。
- [执行器](src/predict/execute.go) 复核停留编号、当前前台与目标资格。前台变化、目标已返回、同一目标正在执行等情况均会给出跳过原因。停止前还需确认目标在后台。
- 用本次进程内的请求编号 `id` 关联 `predict_result` 和 `action_result`。后者的 `decision` 记录 `executed`、`skipped`、`failed` 或 `not_executed`。保留期结束另记 `lease_end`，关闭租期时若系统已改分值则保留系统设置。

| 日志值 | 如何理解 |
| --- | --- |
| `stale_visit` | 回包对应的页面停留已过期 |
| `returned_too_late` | 目标已经返回，跳过动作 |
| `already_active` | 同一目标正在执行，重复建议不会续租 |
| `lease_closed` | 本次保留结束。进程能否留到下次打开，仍需核对 PID 和启动 trace |

### 手动资源动作与首帧计时

手动动作与启动计时使用同一份 ARM64 可执行文件的独立子命令。以下示例在手机 shell 中运行，目标包应按实际实验选择。

```sh
cd /data/local/tmp/phone2
./observe action retain com.huawei.hmos.calculator >> actions.jsonl
./observe action prewarm com.huawei.hmos.calculator >> actions.jsonl
```

如需单独测试强制停止，先保存目标应用中的工作并将它切到后台。此操作可能中断后台任务或丢失未保存的内容。

```sh
./observe action kill com.huawei.hmos.calculator >> actions.jsonl
```

停止应用按包名调用系统的 `aa force-stop`。系统明确回复成功时记录 `force_stop_accepted`，之后应用仍可能被重新拉起。命令失败或未收到成功提示时，手动命令记录 `action_error` 并以非零状态退出。已在前台的目标会跳过，记录 `returned_too_late`。

执行前重新读取前台应用。若目标已在前台，结果为 `returned_too_late`。保留动作针对唯一匹配的后台进程，沿用实验参数：原 `oom_score_adj` 至少为 200 时下调 100，最多持续 45 秒。到期或收到 SIGINT、SIGTERM 时，按包名、PID、进程启动时间及当前分值核验并恢复。异常强杀后，下次 `retain` 会先处理遗留的 `lease.json`。预热从 Bundle Manager 查询已安装 HAP，在单次总计 12 MiB 的预算内读取文件尾部和头部，输出实际读取的字节数。[动作实现](src/action/action.go)

```sh
PHONE2_STARTUP_TRACE_FILE="$PWD/saved.ftrace" ./observe trace >> timings.jsonl
./observe trace replay saved.ftrace > replay.jsonl
```

第一条命令启动 HiTrace，实验结束时用 Ctrl+C 停止。可选的 `PHONE2_STARTUP_TRACE_FILE` 指定一个尚不存在的文件，保留启动、生命周期和首帧相关的内核标记，省略无关渲染事件。第二条命令回放文本 trace。计时从 `StartAbility` 或桌面路径的 `StartUIAbilityBySCB` 到目标进程首帧所在的 `RenderFrame` 结束。匹配证据不足时记录 `unmatched_first_frame`。每行是独立 JSON。`time` 是输出时间，回放原始时序看 `service_start_s` 和 `render_end_s`。[计时实现](src/trace/parse.go)
