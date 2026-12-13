# observe · 手机上的界面观测

在手机上调用一次 `CurrentForeground`，得到一次焦点窗口观测。比如用户刚从计算器切到设置，下一次采样就可以读到设置的包名。两次采样之间发生过哪些切换，需要调用方结合时间线判断。[实现](src/observe/foreground.go)

从 [命令入口](src/main.go) 进入 [watch 循环](src/watch.go)。[前台读取](src/observe/foreground.go) 和 [控件树比较](src/observe/layout.go) 为 [Observer.Sample](src/observe/observer.go) 提供观测依据。[轨迹汇总](src/trajectory/summary.go) 接收这些事件，生成供 [预测模块](src/predict/request.go) 使用的快照。

## 前台应用的输入和输出

```go
func CurrentForeground(ctx context.Context) (Foreground, error)
```

调用方只传入 `ctx`，用它控制 `hidumper` 命令的取消和超时。当前命令行入口设置了 5 秒超时。窗口 ID、PID 和包名都由函数在手机上读取，调用前无需知道用户打开了哪个应用。

成功时返回 `Foreground` 和 `nil`。下面是一次计算器处于前台时的真机读数。

| 字段 | 类型 | 示例 | 含义 |
| --- | --- | --- | --- |
| `WindowID` | `string` | `"147"` | 本次采样中拥有焦点的窗口 ID。保留为字符串，便于与窗口表中的 `WinId` 原文匹配。 |
| `PID` | `int` | `21870` | 该窗口所属的进程 ID，用来定位 `/proc/21870/cmdline`。 |
| `Bundle` | `string` | `"com.huawei.hmos.calculator"` | 从进程名推得的应用包名，可用于比较相邻两次成功采样的前台应用。 |

## 一次采样是怎么得到这三个值的

1. **读焦点窗口。** 在手机上执行 `hidumper -s WindowManagerService -a -a`。同一份输出里有窗口表，也有一行 `Focus window: 147`。后者直接给出当前焦点窗口的 ID。
2. **由窗口找到进程。** 回到刚才那份窗口表，找到 `WinId` 等于 `147` 的行，读取该行的 `Pid` 列，得到 `21870`。只调用一次 `hidumper`，可以避免先后两次查询恰好跨过一次应用切换。
3. **由进程读出包名。** 读取 `/proc/21870/cmdline`。命令行参数之间用 NUL 字节（`0x00`）分隔，取第一个参数，得到进程名 `com.huawei.hmos.calculator`。当前实现检查它是否符合包名格式，然后填入 `Bundle`。

这个方法依赖一个前提：焦点窗口的进程以包名命名。计算器和设置的主进程已经过真机验证。遇到自定义进程名或系统浮层时，要把结果理解为**焦点窗口的进程归属线索**；包名格式检查本身无法证明归属。同一应用也可能创建多个窗口，因此只看到 `WindowID` 改变，还不足以断定发生了跨应用切换。

## 失败时怎么处理

失败时函数返回 `Foreground{}` 和非空 `error`。例如，窗口表没有焦点行、查不到对应 PID、读取 `cmdline` 前进程已经退出，或进程名不符合包名格式。命令行入口把错误写到标准错误并以状态码 `1` 退出。

在 `watch` 模式下，首次读取焦点失败会输出 `sample_error` 并保留已有状态。若已读到新包名，随后导出控件树失败，切 App 事件仍然有效，新应用的页面基准留待后续成功采样建立。

## 指定窗口的控件树

`ReadControlTree(ctx, windowID)` 接收刚读到的数字窗口 ID，运行 `uitest dumpLayout -w <windowID> -p <path>`。系统工具把原始布局写到手机上的独立私有临时目录。Go 读取并解析 JSON，递归删除每个节点上的 `text`、`hint`、`originalText`、`accessibilityText` 和 `description`，函数返回时清理临时目录。

返回的 `*ControlNode` 是根节点。`Attributes` 保存其余属性，例如系统提供的 `type`、`pagePath`、`visible`、`bounds` 和 `accessibilityId`。`Children` 保留直接子节点及其顺序。连续观测在手机内存中比较过滤后的树，向标准输出写事件。整个过程无需截图。

## 两棵树怎样判断换页

`PageChanged(previous, current)` 比较同一应用的两棵树。它跳过不可见子树，从可见节点取第一个非空 `pagePath`，并记录 `NavBar`、`NavDestination`、`Tabs`、`Web` 的嵌套关系。`ListItem` 和 `GridItem` 内的内容不参与比较，因此滚动加载的新卡片不会单凭卡片结构触发换页。

两侧都有路径且路径不同，或两侧都有导航容器且嵌套关系不同，函数返回 `true`。返回 `false` 表示当前证据不足。两个页面若共用路径和导航结构，仍可能漏判。可以用两份已保存的布局离线复查这一判断：

```sh
./observe compare before.json after.json
```

## 交互事件与页面关联

运行方式见 [本地观察真实交互](README.md#本地观察真实交互)。`interactions` 与启用了 `PHONE2_INTERACTION_APPS` 的 `watch` 共用同一条采集路径。前者只输出本地诊断。后者将操作附在已结束停留的 `trajectory[].activity.interaction_sequence` 中。未启用时维持原有的页面采样。

1. [interaction.go](src/observe/interaction.go) 从窗口表查找焦点、主屏大小、锁屏和输入法窗口。只为指定前台应用打开指触设备。采样前后核对焦点和显示状态，发生变化时丢弃这轮结果、关闭触摸流并清空缓存。发现隐私窗口时跳过采集。窗口状态依赖轮询，极短的浮层可能无法被发现。
2. [inspector.go](src/observe/inspector.go) 从 `hidumper -s WindowManagerService -a "-w <窗口号> -inspector"` 的输出逐行读取结构字段，用 `childSize` 还原父子关系。窗口号、包名和树完整性必须匹配。不可见祖先的整棵子树都被剔除，坐标和祖先范围及屏幕求交。若两张整屏导航页同时可见，只保留横向对齐的页面。解析忽略文字、提示、辅助文字等内容。此来源不提供 `pagePath`，主要靠导航容器判断换页。
3. [touch.go](src/observe/touch.go) 从 sysfs 找到 `input_mt_wrapper`，按系统报告的坐标轴范围映射到屏幕。当前按实测的 Linux ARM64 小端 24 字节记录和单指协议处理。多指、丢包或坐标不完整时放弃手势。只在内存中保留关联所需的短期坐标。
4. [gesture.go](src/observe/gesture.go) 缓存最近 8 帧，在手指按下时查找已经完成读取的最新帧。超过 1.5 秒或目标不明确时标为 `unknown`。轻触匹配可点击控件，滑动匹配起点处的可滚动容器。用短边约 4% 区分点击抖动与滑动，按住至少 500 毫秒记为长按。`side_swipe` 和 `bottom_swipe_up` 只描述手势形状，系统是否返回或进入桌面要结合随后页面和焦点判断。
5. [Observer.Wait](src/observe/observer.go) 空闲时以 1 秒为目标间隔。手势结束会唤醒采样，接下来 2 秒以 200 毫秒为目标间隔。单轮超时仍为 5 秒。首帧既无可交互控件也无导航容器时，额外等一轮，减少临时启动窗口对上下文的影响。若手势后采到不同的页面结构，可立即确认换页。没有手势证据时沿用连续两帧确认。点击本身不触发预测。

例如在历史列表滑动再点返回，上一页活动摘要中的交互部分为

```json
{
  "interaction_sequence": [
    {"action": "swipe_up", "target": "list", "count": 1},
    {"action": "tap", "target": "back", "count": 1}
  ]
}
```

连续同类操作合并，保留最近 24 组。字段缺失意味着没有可用手势记录，不能断言用户没有操作。列表移动帧数是界面变化次数，与用户发起的滑动次数独立。为兼容 cloud2，较早页面索引 `earlier_visits` 省略交互序列。具体键值、点击坐标和完整树均不加入操作摘要。常规页面摘要仍含结构标识，常规预测日志仍需妥善保管。

当前验证范围为这台设备的竖屏单指操作。计算器有专门的数字、运算符、等号、历史和返回类别。其他界面主要使用控件类型。布局在两次采样间变化时仍可能误配，手指离开应用后才完成的事件也可能丢失。尚未验证全天功耗、横屏旋转和多窗口坐标映射。

## watch 怎样把连续样本变成事件

1. **先读焦点。** 首次识别包名输出 `foreground`。包名改变立即输出 `app_changed`，清空上一个应用的页面和列表基准。
2. **读树后复核焦点。** 按第一次读到的窗口 ID 导出布局，再读一次焦点。如果窗口 ID、PID、包名中任一项变化，就丢弃这一帧，防止把旧窗口的树算到新窗口。
3. **确认页面变化。** 首份有页面证据的树建立 `baseline`。出现换页证据时先暂存候选树。下一份有效树若仍区别于基准，且与候选树没有新的换页证据，才输出 `page_changed`。这一步可以滤掉短暂的切页动画，也可能漏掉很快返回的页面。
4. **比较同页列表。** 在同一可定位滚动容器内，用 `accessibilityId` 对齐可见列表项，比较其左上角坐标。同一项移动时输出 `same_page_list_moved`；仅有条目增减时输出 `same_page_items_changed`。滚动和内容刷新都可能产生这些变化。稳定页面可以连续多轮没有新日志。

默认循环以 1 秒为目标间隔，串行采样。单帧处理超过 1 秒时，后续帧要等本帧结束。每轮只创建一个 **5 秒** 的 context，前后两次 `hidumper` 和中间的 `dumpLayout` 共用它。本地文件读取、JSON 解析和比较是同步操作，因此实际整轮耗时可能略超过 5 秒。单次失败输出 `sample_error`，循环继续。

## 旧版预测 JSON 与真机记录

首次识别前台并建立基准后，只记录当前停留。同一页内每次 `same_page_list_moved` 给 `list_moved_frames` 加一，每次 `same_page_items_changed` 给 `items_changed_frames` 加一。计数单位是观察到变化的帧，不能直接换算成手势次数。

确认换页时输出一行 JSON。`page.trigger` 为 `page_changed`，`previous` 包含上一页的包名、结构、观测时长和累计帧数，`current` 包含新页的路径、导航容器和可见控件 ID。时长以观测到的边界计时。每段停留独立计数，包括返回同一路径的情况。

切 App 时先结束上一段停留，等到新焦点的页面可用后，输出一份 `app_changed` JSON。若页面缺少可用结构，或连续两轮读到同一焦点却未取得有效树，则省略 `current`。随后建立基准不会补发同一次切换。中途焦点再次切换时，只汇总最新目标。

请求还包含前台包名、按最近出现顺序去重的应用列表（最新在末尾）、`bm dump -a` 得到的已安装包，以及从 `/proc/meminfo` 得到的可用内存（MiB）。确认切换后，手机保存该事件的页面摘要和近期应用快照，在独立协程中读取资源、打印 JSON 并向 `PHONE2_PREDICT_URL` 发出相同的请求体。该变量留空时只打印请求。资源读取失败或请求超过 cloud2 的 128 KiB 限制时输出 `predict_preview_error`。

等待回复期间，`watch` 继续按原有的 5 秒采样期限工作。HTTP 超时单独设为 75 秒，以容纳云端串行调用两个 Agent。成功时 `predict_result` 打印请求编号、耗时和结果，网络或服务端错误记为 `predict_error`。手机仅记录候选动作。退出 `watch` 时会取消在途请求。[发送实现](src/predict/sender.go)

### 知乎首页进入正文

下面这份 JSON 来自一次知乎首页进入正文的真机记录，已用当前的控件 ID 过滤规则重新生成页面摘要。为便于阅读，示例省略了顶层的已安装包列表 `installed`。

```json
{
  "available_memory_mib": 2663,
  "foreground": "com.zhihu.hmos",
  "page": {
    "trigger": "page_changed",
    "previous": {
      "path": "pages/Index",
      "containers": ["/NavBar", "/NavBar/Tabs", "/NavBar/Tabs/Tabs", "/NavBar/Tabs/Tabs/Tabs"],
      "visible_control_ids": ["mask", "navigation_main", "tab_bar"],
      "bundle": "com.zhihu.hmos",
      "observed_duration_ms": 9817,
      "list_moved_frames": 3,
      "items_changed_frames": 2
    },
    "current": {
      "path": "pages/Index",
      "containers": ["/NavDestination"],
      "visible_control_ids": ["PageFrame", "PageFrame#UntitledPage", "list", "listContainer", "navigation_main", "toolbar"]
    }
  },
  "recently_visible": ["com.ohos.sceneboard", "com.zhihu.hmos"]
}
```

首页停留的 9.817 秒里，3 帧看到已有列表项移动，另有 2 帧只看到条目增减。这些帧共同计入 `previous`，在确认进入正文时随同一份 JSON 输出。两页的路径都是 `pages/Index`。此次换页的证据来自导航容器，首页的 `/NavBar` 和嵌套标签页变成了正文的 `/NavDestination`。

原记录中有两个控件用图片 URL 作为 ID。读取控件树时，`ReadControlTree` 递归移除 `text`、`hint` 和 `originalText`。随后，`DescribePage` 为前后页生成 `visible_control_ids` 时，会去掉 ID 首尾空白，跳过空值以及以 `协议名://`、`//`、`data:`、`blob:`、`mailto:` 或 `tel:` 开头的值（忽略大小写），将其余可见 ID 去重并排序。因此正文摘要保留了 `toolbar` 和 `PageFrame#UntitledPage` 等 6 个控件 ID。[页面摘要实现](src/observe/page.go)

## v2 请求设计

当前手机端使用 `schema_version: 2`。上文的旧格式用于解读历史日志。轨迹在本次观测进程内最多保留最近 12 段已结束的停留。超过 128 KiB 时请求从最早一段开始裁剪，保留触发本次切换的最后一段。若仍超限则记录错误。

切 App 或确认换页时，手机结束上一段停留，把它追加到按时间排序的 `trajectory`，为刚进入的页面分配新的 `visit_id`。同一页的列表变化累计在该段的 `activity` 里。返回相同页面也开启新的一段，因此可以从轨迹还原一次应用往返。`event` 通过编号指出本次预测对应的那一步，`current` 只描述当下已经看到的页面。

下面用一次真机操作说明请求格式。手机先看到知乎正文，再切到计算器，随后回到知乎正文并返回首页。本次触发点是最后一次换页。停留时长和列表计数取自这段轨迹，控件 ID 仅列代表值。顶层 `installed` 在实际请求中携带，此处省略。示例的 `memory` 来自后来单独读取的一份真机快照。原换页请求仅记录了当时的可用内存 2531 MiB。

```json
{
  "schema_version": 2,
  "event": {"type": "page_changed", "from_visit_id": 3, "to_visit_id": 4},
  "trajectory": [
    {
      "visit_id": 1,
      "bundle": "com.zhihu.hmos",
      "page": {"path": "pages/Index", "containers": ["/NavDestination"], "visible_control_ids": ["PageFrame", "listContainer", "toolbar"]},
      "entered_by": "observation_started",
      "observed_duration_ms": 3948,
      "activity": {"list_moved_frames": 0, "items_changed_frames": 0},
      "left_by": "app_changed"
    },
    {
      "visit_id": 2,
      "bundle": "com.huawei.hmos.calculator",
      "page": {"path": "pages/main", "containers": ["/NavBar"], "visible_control_ids": ["id_digit_panel", "id_global_exp", "id_operation_view"]},
      "entered_by": "app_changed",
      "observed_duration_ms": 12654,
      "activity": {"list_moved_frames": 0, "items_changed_frames": 0},
      "left_by": "app_changed"
    },
    {
      "visit_id": 3,
      "bundle": "com.zhihu.hmos",
      "page": {"path": "pages/Index", "containers": ["/NavDestination"], "visible_control_ids": ["PageFrame", "listContainer", "toolbar"]},
      "entered_by": "app_changed",
      "observed_duration_ms": 15621,
      "activity": {"list_moved_frames": 0, "items_changed_frames": 0},
      "left_by": "page_changed"
    }
  ],
  "current": {
    "visit_id": 4,
    "bundle": "com.zhihu.hmos",
    "page": {
      "path": "pages/Index",
      "containers": ["/NavBar", "/NavBar/Tabs", "/NavBar/Tabs/Tabs", "/NavBar/Tabs/Tabs/Tabs"],
      "visible_control_ids": ["mask", "navigation_main", "tab_bar"]
    }
  },
  "recently_visible": ["com.huawei.hmos.calculator", "com.zhihu.hmos"],
  "memory": {"total_mib": 11438, "available_mib": 1763, "available_pct": 15.4},
  "last_decision": {
    "for_visit_id": 3, "action": "retain", "target": "com.huawei.hmos.calculator",
    "execution_status": "not_executed"
  }
}
```

第 1 段的 `observation_started` 表示观测启动时页面已在前台，3948 毫秒只覆盖手机观察到的时间。第 2 段列表计数为零，只能说明没有观测到列表变化，计算器按键的使用情况仍然未知。第 4 段刚开始，最终停留时长要到下次切换时才知道。

`last_decision` 可选。手机将已收到的建议关联到发起请求时的停留编号，较早停留的迟到回复仍会打印，后续请求使用已收到有效建议中停留编号最大的一条。这里的 `not_executed` 表示手机只记录了建议。尚无上一条建议时省略整个字段。

为兼容旧服务，上例保留 `total_mib`、`available_mib` 和 `available_pct`。其中后两项来自同一个 MemAvailable 估计。新版 cloud2 不将这三个容量数交给模型。

watch 每轮采样后读取一次 `/proc/vmstat`。当最近 10 秒内至少有两个可用样本时，在请求的 `memory` 内附加例如 `"reclaim":{"window_ms":9021,"direct_scan_pages":0,"file_refault_pages":29}`（示意）。手机取窗口两端的计数差。时间倒退、计数回退、字段缺失或读失败时不沿用旧差值。首次采样和长间隔后的首个样本省略该对象。两个零仅表示窗口内未观测到这两类事件。直接回收扫描不会告诉我们用户等待了多久，文件页重新访问也不能直接换算成 I/O 时延。

### 停止应用建议

手机从近期可见且已安装的包中排除本次前台、`com.ohos.*`、名称含 `inputmethod` 的包及 `com.huawei.hmos.settings`、`com.huawei.hmos.systemui`。启用真实调度时再与 `PHONE2_KILL_APPS` 取交集。剩余包名作为顶层 `kill_candidates`，空列表省略。`memory.reclaim.direct_scan_pages` 作为资源证据，零值不清空名单。手机按发起请求时的名单核对返回值，执行停止前再确认后台状态。

`last_decision.action` 和 `prediction_feedback.resource.action` 都可以为 `kill`。回包前已返回表示建议过晚，窗口内返回提示可能误停，未观察到返回也不能证明实际收益。[启用真实调度](README.md#启用真实调度)后，结合 `execution_status` 和对应的 `action_result` 判断是否执行。

## 真机验证与当前范围

知乎真机测试中，首页滚动表现为同页列表项移动或增减。进入正文和返回首页时，窗口和 `pagePath` 都保持不变（`148`、`pages/Index`），两次都记录到了 `page_changed`。切到计算器则记录为 `app_changed`。

下表是相同 5 秒超时设置下的两轮对照，单元格为超时数 / 采样数。

| 场景 | 与旧 intent-agent 同时采样 | 仅 phone2 采样 |
| --- | ---: | ---: |
| 计算器静止 | 1 / 28 | 0 / 28 |
| 从计算器经桌面进入知乎、打开正文、返回首页 | 4 / 95 | 0 / 95 |

两轮手工操作的停留时间不同。结果支持在手机上只保留一个控件树采集器。当前验证覆盖了前台应用、明显换页和同页列表变化。全天耗电和稳定性仍待实测。

## 在手机上验证

将可执行文件部署到手机的 `/data/local/tmp/phone2/observe` 后，手动打开计算器，从电脑执行一次：

```powershell
hdc shell /data/local/tmp/phone2/observe
```

切到设置，再执行同一条命令。下面两行分别来自这两次采样：

```text
window=147 pid=21870 bundle=com.huawei.hmos.calculator
window=161 pid=41396 bundle=com.huawei.hmos.settings
```

复测时比较 `bundle=` 和屏幕上实际打开的应用即可。窗口 ID 和 PID 由系统分配，每次可能不同。

## 补充较早的页面经历

每份预测请求仍保留最近 12 段已结束的页面和当前页。新请求的 `page.structure` 汇总这次树采样中可见的节点数、可点击数、可滚动数及常见控件类型的数量。隐藏子树不计入，未识别类型并入 `other`。这些是页面能力，不能推出点过哪个按钮。已结束区间的 `activity.sample_errors` 记录归在该区间的失败采样次数；旧请求没有这个字段，不能解释为零。

手机另在当前 watch 进程的内存中缓存最近 108 段已结束的页面摘要。对当前应用和刚离开的应用，各取最近详细轨迹之前最多 3 段，按时间排列后放入可选的 `earlier_visits`。同一应用换页时只取一组。摘要带页面路径、容器、最多 24 个较短的标识符形式控件 ID、活动计数、停留时长、前一观测应用和距该段结束的毫秒数。这里不发送界面文字、输入值、截图或完整控件树。当前缓存在进程重启时清空，长期习惯归纳仍由原有机制处理。

较早页面是有选择的历史，不能视为相邻页面，也不能用其数量计算回切频率。请求达到 128 KiB 时优先裁去较早摘要，再按原逻辑裁剪最近轨迹。两类历史都不会引用当前或未来页面。
