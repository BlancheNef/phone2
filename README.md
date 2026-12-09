# phone2 · 手机端界面观测

`phone2` 是端云协同资源调度实验的 Go 手机端。默认命令读取一次前台应用并退出。`watch` 持续比较焦点和控件树，合并同页列表变化。配置 cloud2 地址后，切 App 或明显换页会异步调用 `POST /predict`。当前阶段将云端候选动作作为观测结果打印。

## 编译并部署到手机

下面的步骤已在有 root 权限的 ARM64 HarmonyOS 手机上验证。电脑需要安装 Go（版本要求见 [go.mod](go.mod)）和 HDC。手机端需要能够运行 `hidumper` 并读取焦点进程的 `/proc/<pid>/cmdline`。`watch` 还需要 `uitest dumpLayout` 能导出焦点窗口的控件树。

用 USB 连接一台手机，在仓库根目录打开 PowerShell。先运行 `hdc list targets`，确认能看到设备，然后交叉编译并上传：

```powershell
$env:GOOS = 'linux'
$env:GOARCH = 'arm64'
$env:CGO_ENABLED = '0'
go build -trimpath -o .\observe .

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

同一应用出现新的页面结构，且下一次采样仍支持这次变化时，输出 `page_changed`。前台包名改变时直接输出 `app_changed`，随后为新应用建立基准。采样之间很快发生又恢复的变化可能漏过。[实时观测实现](watch.go)

每次预测先打印 `predict_request` 和一行完整的请求 JSON，再以相同的 `id` 打印 `predict_result`、HTTP 往返耗时和云端返回的完整 JSON。失败时打印 `predict_error`。多次切换的回复可能乱序，按本次进程内的编号配对。省略 `PHONE2_PREDICT_URL` 可使用原有的本地预览模式。

后台输出重定向到 `watch.log` 时，可在 PowerShell 中查看最近的结果和请求：

```powershell
hdc shell 'grep " predict_result " /data/local/tmp/phone2/watch.log | tail -3'
$last = hdc shell 'grep "^{" /data/local/tmp/phone2/watch.log | tail -1'
if ($last) { ($last | ConvertFrom-Json) | Select-Object event, trajectory, current, memory, last_decision | ConvertTo-Json -Depth 8 }
```

每次请求以 `schema_version: 2` 标记。`event` 指明本次切换，`trajectory` 保存最近已结束的停留，`current` 描述新页。资源 Agent 还会收到整机内存快照和可选的上次建议。更新时先部署支持 v2 的 cloud2，再启动新版手机端。[v2 请求示例](docs.md#v2-请求设计)

## 观测与上下文汇总的分工

| 文件 | 用途 |
| --- | --- |
| [observe.go](observe.go) | 实现前台窗口查询、控件树读取及字段过滤、两帧页面比较。包含命令行入口，可用 `observe compare <上一帧.json> <当前帧.json>` 单独检查换页判断。 |
| [watch.go](watch.go) | 实现 `observe watch`。它保存当前应用、页面基准、候选新页和可见列表项，在连续采样中确认事件。每轮共用 5 秒超时，失败后继续下一轮。 |
| [context.go](context.go) | 按一次页面停留累计列表变化，用页面摘要和设备资源状态生成请求 JSON。 |
| [predict.go](predict.go) | 异步组装、打印和发送请求，记录云端回复或错误。 |

这些文件一起编译为同一个 `observe` 程序。采样流程、事件含义和两轮真机超时对照见 [观测模块说明](docs.md)。

## 理解观测结果

窗口管理服务给出当前焦点的 `WinId`。程序在同一份窗口表中找到对应 PID，再从进程的 `cmdline` 读取名称。因此，`bundle` 的判断依赖于焦点进程按包名命名；同一应用也可能拥有多个窗口。字段含义、读取过程和失败情况见 [observe 模块说明](docs.md)，对应代码见 [observe.go](observe.go)。
