# 神舟控制台（`shenzhou_fan`）项目立项与技术归档手册

> **归档版本**：v2.2.1（2026-12-31）  
> **项目路径**：`D:\zhaohui\神州s8驱动\shenzhou_fan`  
> **目标平台**：Hasee `QNLXS` / 战神 S8 D42654FH（Quanta `NLXB` / `DANLXBMB8C0` / BIOS `SQ111` / ITE `IT5570E` EC `P006B0`）  
> **技术栈**：纯 Go (`CGO_ENABLED=0`) + `github.com/egoist/mygo v1.0.0-beta.19`（零 Rust、零 Electron、零 CGo）

---

## 一、项目立项背景与硬件档案

### 1.1 为什么立项自研

原厂神舟控制中心（`ControlCenter.exe`）在 Windows 11 Build 26300 上存在三重根本问题：

1. **驱动无法加载**：原包 `ControlCenter64.sys`（`\\.\CCDRV1`）缺乏微软 WHCP/WHQL 签名（GlobalSign EV 证书 2026-07-05 到期），且本身是一个无 ACL、无请求者校验的 WinRing0 风格原始硬件透传驱动，存在严重安全风险；即使自行测试签名也无法绕过 HVCI。
2. **官方 UI 阉割风扇曲线**：实机 `RW_GMWMI` 能力探测（`0xFA00/0x0201`）返回 `0x010D < 0x0200`，官方控制中心因此隐藏了自定义风扇曲线页面。
3. **臃肿且兼容性差**：原厂方案依赖老旧 .NET 运行时，无法提供高对比现代界面、Intel RAPL 功耗调优、精细多节点温控曲线、自动内存回收与免登录系统级守护。

### 1.2 实机硬件指纹

| 项目 | 实测值 |
| --- | --- |
| 整机 / 主板 | Hasee Computer `QNLXS` / Quanta `NLXB` (`DANLXBMB8C0`, AMI Aptio V 5.27) |
| BIOS 版本与日期 | `SQ111`（`04/17/2023`），已通过官方 `AFUWINx64 /O` 只读备份 10 MB 镜像 |
| EC 芯片与固件 | ITE `IT5570E`，固件版本 `P006B0`（`EC[0xFA..0xFF]`） |
| 处理器 | Intel Core i5-12450H（4 P-core `0..7` + 4 E-core `8..11` = 12 逻辑线程，基准 2.00 GHz） |
| 独立显卡 | NVIDIA GeForce RTX 4060 Laptop GPU（5–105 W，默认 70 W，8 GB GDDR6） |
| 内存 | 24 GB DDR4 |
| 双风扇满转基准 | CPU Fan1 `5400 RPM`（`XRAM[0x04A7]=0x36=54`），GPU Fan2 `5200 RPM`（`XRAM[0x04A8]=0x34=52`） |
| 合规内核通道 | 本机已安装微软 WHCP 签名的 `PawnIO.sys 2.2.0`（HVCI 兼容） |

### 1.3 安全红线与约束

- **只用纯 Go (`CGO_ENABLED=0`) + MyGo**：不引入 Rust / Tauri / Electron。
- **严禁写入 SPI Flash 或 UEFI NVRAM**：所有 BIOS 偏移仅作只读归档展示。
- **严禁写入 `EC[0xD6]` 触发假强冷**：`P006B0` 固件中 `0xD6` 为主板温度 `TRTM (0x59)` 过热比较阈值，写入会误触 `SCI 0xF1` 过热事件；真硬件强冷必须读写 `EC[0xC3].b0 (FANM)`。
- **保留 `HotKeyOSD` / `hkosdservice`**：接管原厂自启动时仅停用 `\ControlCenter\ControlCenter`，保留 Fn 音量/亮度屏幕 OSD 服务。

---

## 二、逆向分析与硬件实测结论汇总

### 2.1 官方驱动与 DLL（IDA Pro 9.5 静态反编译）

详见 [ANALYSIS_REPORT.md](../ANALYSIS_REPORT.md)：

- `ControlCenter64.sys`（`\\.\CCDRV1`，13 个函数）：不含任何风扇/模式/灯光逻辑，仅透传 `rdmsr`/`wrmsr`/`in`/`out`/`MmMapIoSpace`/`HalGetBusDataByOffset`。
- `ControlCenterC64.dll`（5 个业务导出函数）：仅通过 `0x9C402084` 读取 `MSR 0xE7/0xE8` 计算 CPU 频率。
- `ControlCenter.exe` / `ControlCenterDaemon.exe`：真正硬件通信走 `root\wmi:RW_GMWMI`（`{644C5791-B7B0-4123-A90B-E93876E0DAAD}`）与事件类 `GMC_WMIEvent`（`{74286D6E-429C-427a-B34B-B5D15D032B05}`）。

### 2.2 `RW_GMWMI` 已知命令字（32 字节小端缓冲区）

| 命令字 (`a0 / a1`) | 用途 | 备注 |
| --- | --- | --- |
| `0xFA00 / 0x0201` | 能力探测 | 实机 `a0=0x010D, a2=48 (0x30)`，双风扇、无 RGB、`new_pwr=true` |
| `0xFA00 / 0x0200` | 读取传感器 | `a2`=CPU°C、`a3`=GPU°C、`a4`=CPU RPM、`a5`=GPU RPM |
| `0xFA00 / 0x0202` | 硬件状态 | **禁止只读轮询**：`SQ111` DSDT 读取此命令也会写 CMOS `0xB0` |
| `0xFA00 / 0x0203` | 读取显示模式 (MUX) | `a2`: `1=Hybrid`, `2=Discrete`, `3=UMA` |
| `0xFB00 / 0x0203` | 设置显示模式 (MUX) | 写入 BIOS `Setup[0xC71]`，重启生效 |
| `0xFA00 / 0x0204` | HSR 高刷状态 | 本机面板不支持 (`SupportsHSR=false`) |
| `0xFB00 / 0x0205` | 设置风扇转速 | `SQ111` DSDT 空操作，已迁移至 PawnIO EC |
| `0xFB00 / 0x0300` | 设置性能模式 | `0=狂暴 (65/115W)`、`1=游戏 (45/80W)`、`2=办公 (35/80W)` |
| `0xFB00 / 0x0200` | 独立 Win 键锁等 | `a2=0, a6=1/0` -> `EC[0x50].b0 DWNK` |

### 2.3 `SQ111` / `IT5570E (P006B0)` EC 寄存器地图

| 偏移 | 名称 / 含义 | 访问 | 说明 |
| --- | --- | --- | --- |
| `0x2C / 0x2D` | Fan1 / Fan2 目标占空比上限 | R/W | `0x00–0x64`（0–100%）；`0xFF` 交还 BIOS 原厂曲线 |
| `0x2E / 0x2F` | Fan1 / Fan2 实际占空比 | R | 回读偏差确认兜底 (`±3%`) |
| `0x34 / 0x35` | `ECL1 / ECL2` | R | EC 侧功耗档位指示（瓦） |
| `0x50.b0` | `DWNK` Win 键锁 | R/W | 与强冷完全解耦 |
| `0x58` | CPU 温度 (°C) | R | 与 GMWMI 一致 |
| `0x59` | `TRTM` 主板热敏温度 (°C) | R | 被 `0xD6` 过热比较 |
| `0x5F.b3` | `ENTP` 触控板状态 | R | 通过 WMI `0x0202` 切换 |
| `0x70..0x85` | 电池型号 ASCII | R | 实测 `SMP-HPP60600` |
| `0x95` | `APMD` 当前性能模式 | R | `0=狂暴 / 1=游戏 / 2=办公` |
| `0xB0 / 0xB1` | Fan1 RPM 小端 | R | CPU 风扇转速 |
| `0xB2 / 0xB3` | Fan2 RPM 小端 | R | GPU 风扇转速 |
| `0xB8` | `EPWM` | R | EC PWM 控制状态字节 |
| `0xC3.b0` | `FANM` 真硬件强冷开关 | R/W | 必须 Read-Modify-Write 保留其他位 |
| `0xD0` | 电池电量 (%) | R | 实测 100% |
| `0xD6` | `TRTM` 过热阈值 | **禁写** | 写会触发 `SCI 0xF1` 假强冷/过热告警 |
| `0xDD` | `TRTM` 回差下限 | R | 配合 `0xD6` |
| `0xFA..0xFF` | EC 固件版本 ASCII | R | 实测 `P006B0` |

### 2.4 BIOS `SQ111` 隐藏关键偏移（仅只读归档）

- `CpuSetup[0x10E]`：OC Lock（出厂 `0 Disabled`）
- `PchSetup[0x1C]`：BIOS Lock（出厂 `0 Disabled`）
- `CpuSetup[0x7F]`：TCC Offset（`3` -> 97°C 降频点）
- `Setup[0xC71]`：Display Mode MUX（出厂 `1`，实机当前 `3`）
- `Setup[0xCC1]`：Wake on LAN（`1 Enabled`）
- Active Trip Point 1 / 0：`55°C (75%) / 71°C (100%)`

---

## 三、整体架构与模块清单

```mermaid
flowchart LR
    UI["internal/ui (MyGo GPU UI)"] --> SVC["internal/app (Service Orchestrator)"]
    TRAY["Tray / QuickPanel / HUD"] --> UI
    SVC --> CTRL["internal/controller (3-12pt Curve / PI / Panic)"]
    SVC --> CFG["internal/config (Atomic JSON)"]
    SVC --> START["internal/startup (ONSTART + ONLOGON + OEM)"]
    SVC --> MEM["internal/memclean (Go Limit + Working Set)"]
    SVC --> DIAG["internal/app/diagnostics (6-pt Check + EC Decode)"]
    CTRL --> PAWN["engine/pawnio (LpcACPIEC / IntelMSR / IntelMCHBAR)"]
    CTRL --> DRY["dryRunBackend"]
    SVC --> GMWMI["engine/gmwmi (RW_GMWMI + Events)"]
    SVC --> NVML["engine/nvml + engine/gpuclk"]
    SVC --> SYS["engine/sysinfo (PDH P/E Cores + Priority)"]
    SVC --> PWR["engine/powerctl + engine/powerplan"]
    SVC --> HW["engine/hwswitch + internal/nl5"]
    WD["internal/watchdog (--watchdog)"] --> PAWN
```

### 3.1 入口与辅助工具

- `cmd/shenzhou-fan/main.go`：主入口，支持 `--dry-run`、`--simulate`、`--no-elevate`、`--wait-mutex`、`--replace`、`--service`、`--tray-only`、`--shutdown`、`--watchdog`。
- `cmd/probe/main.go`：纯只读诊断命令行工具。
- `tools/genicon/main.go`：使用 MyGo 矢量渲染统一生成 `app_icon.png`、`tray_icon.png` 和内嵌 `RT_ICON` / `RT_GROUP_ICON` / `RT_MANIFEST` 的 `cmd/shenzhou-fan/icon_windows_amd64.syso`。
- `tools/gmwmi-cli/GmwmiCli.cs`：无依赖 `RW_GMWMI` 调用桥。
- `tools/switch_autostart.ps1`：UAC 自提权停用原厂 `\ControlCenter\ControlCenter`、删除冗余旧登录项 `ShenzhouFanControl`，并仅注册最高级 `SYSTEM` 单自启动任务 `ShenzhouFanControl_Boot`（支持 `-RestoreOEM`、`-NoPause`）。
- `uninstall.ps1`：优雅退出、清理双任务与心跳文件（支持 `-RemoveData`、`-RestoreOEM`）。

### 3.2 `internal/` 包职责

- `admin/`：Windows 令牌提权检测与 `ShellExecuteW runas` 重启。
- `app/`：`Service` 生命周期、后台遥测循环、OEM 冲突监听、自动内存回收、强冷自动关闭 (`checkBoostAutoOff`)、6 项只读体检与 EC 解码 (`diagnostics.go`)。
- `config/`：原子写入 JSON 配置、坏档自动备份、曲线规范化、24 组方案管理、`UIScalePct`/`WindowOpacityPct` 归一化。
- `controller/`：3–12 节点插值、目标温度 PI、手动定速、高温释放、传感失效保护、8 小时历史环形缓冲。
- `engine/pawnio/`：`Global\Access_EC` 互斥体仲裁、SHA-256 校验模块加载、`ReadECStable` 双读校验、`WriteBit` 位保护读写、`IntelMSR`/`IntelMCHBAR` RAPL 实时功耗与 `PL1/PL2/Tau`。
- `engine/gmwmi/`：`RW_GMWMI` 32 字节协议编解码与 `GMC_WMIEvent` 订阅。
- `engine/nvml/` & `engine/gpuclk/`：RTX 4060 实时遥测、`nvidia-smi` 功耗墙与锁频。
- `engine/sysinfo/`：PDH 混合 P/E 核逐核频率与负载、物理/提交/缓存/内核缓冲池内存、进程优先级控制。
- `engine/powerctl/` & `engine/powerplan/`：Windows 处理器电源属性与原生 Unicode 电源方案枚举切换。
- `engine/hwswitch/` & `internal/nl5/`：摄像头 PnP 启停与原厂控制中心注册表仲裁状态。
- `instance/`：跨会话 `Global\ShenzhouFan_SingleInstance` 互斥锁与 `Global\ShenzhouFan_Shutdown` 优雅退出事件。
- `logging/`：磁盘日志 + 内存环形尾行。
- `memclean/`：`debug.SetMemoryLimit` + 自身/系统工作集回收。
- `paths/`、`platform/`、`process/`、`startup/`、`watchdog/`：路径发现、机型档案校验、隐藏子进程与 GBK/UTF-8 解码、计划任务管理、独立心跳释放看门狗。
- `ui/`：`theme.go`（石墨蓝/石板白主题）、`app.go`（主窗口、顶栏、左导航、底栏、托盘、HUD、`postUI` 调度）、`pages.go`（6 大页面与 MUX Hero）、`curve_canvas.go`、`core_grid.go`、`history_chart.go`、`sparkline.go`、`postui_test.go`、`render_preview_test.go`。

---

## 四、核心代码实现与关键设计详解

### 4.1 PawnIO `ReadECStable` 防 `0x90` 瞬态误差

- **文件**：[writer.go](../internal/engine/pawnio/writer.go)
- **问题**：ACPI EC 共享总线并发读取时偶发串入 `0x90`（`EC[0x50]` 字节），导致写完 `0x2C/0x2D` 后单次回读误报失败。
- **方案**：`WriteByte` 使用 3 档退避（`35ms / 55ms / 80ms`）+ `ReadECStable`（连续 2 次读值一致），对 `0x2C/0x2D` 额外配合 `ReadDuty`（`0x2E/0x2F`）`±3%` 占空比容差确认；对 `ErrECBusy` 在未触碰 `0x66` 前安全重试。

### 4.2 强冷满速 (`EC[0xC3].b0`) 与智能自动关闭

- **文件**：[logic.go](../internal/controller/logic.go)、[app.go](../internal/app/app.go)
- 开启强冷通过 `WriteBit(ctx, 0xC3, 0x01, on)` 保护同字节其他标志位。
- `BoostAutoOff` 支持 `off / 3m / 5m (默认) / 10m / temp50 / temp55`；温度规则设 `30s` 最小运行防抖；切换到 `办公/游戏` 模式、切换曲线方案或切换控风模式时自动退出强冷。

### 4.3 Intel RAPL 实时功耗与 `PL1/PL2/Tau` 读写恢复

- **文件**：[cpupower_windows.go](../internal/engine/pawnio/cpupower_windows.go)
- 加载 `namazso/PawnIO.Modules 0.2.11` SHA-256 校验后的 `IntelMSR.bin` 与 `IntelMCHBAR.bin`。
- 通过 `MSR 0x606` 解码功率/能量/时间单位；通过 `MSR 0x611` 差分计算实时封装功耗（安全处理 32 位回绕）；支持 `MSR 0x610` `PL1 (15–65W)`、`PL2 (30–115W)` 与 `Tau (1–56s)` 覆写并在退出时恢复。

### 4.4 MyGo 主线程 `postUI` 安全调度（修复切模式闪退）

- **文件**：[app.go](../internal/ui/app.go)、[postui_test.go](../internal/ui/postui_test.go)
- **根因**：后台 `go func()` 直接调用 `refreshSnapshot()`、`toastMsg()` 或 `Signal.Set()` 触发 MyGo `ui/engine.go:1586 (ui.pop)` 的 `[2:0]` 切片越界 panic。
- **方案**：所有异步回调统一通过 `postUI` / `postRefreshAndToast` / `toastMsg` 经 `a.win.Update(fn)` 投递回 MyGo 主 UI 线程。

### 4.5 零分配波形存储与峰值保留降采样

- **文件**：[sparkline.go](../internal/ui/sparkline.go)、[core_grid.go](../internal/ui/core_grid.go)、[history_chart.go](../internal/ui/history_chart.go)
- `sparkStore`、`coreStore`、`historyStore` 使用 `sync.RWMutex` + 原地 `copy` 滑动 + `rev *ui.Signal[uint64]`；历史趋势按 `180` 点峰值保留分桶降采样，避免长时运行卡顿和内存暴涨。

### 4.6 全局缩放 (`c.SetZoom`)、聚焦变暗 (`c.WindowActive()`) 与动态不透明度

- **文件**：[app.go](../internal/ui/app.go)、[theme.go](../internal/ui/theme.go)
- `c.SetZoom(float32(max(25, min(250, pct))) / 100.0)` 驱动 MyGo 整个 GPU 场景矢量缩放，配置允许 `10–250%`，默认 `110%`，`Ctrl+0` 一键复位，`350ms` 防抖避免拖动滑块时抖动。
- `c.WindowActive()` 实时感知窗口聚焦状态：聚焦时顶部呈现 `2px` 晴空蓝指示线与 100% 对比度；失焦时指示线褪色、Chrome 切至暗底 `ChromeInactive`、内容区平滑过渡至 `0.84` 不透明度并显示「后台非聚焦」提示。
- `WindowOpacityPct`（`60–100%`，默认 `88%`）动态调制 Acrylic/Mica 背景透明度，彻底解决过透文字难读问题。

### 4.7 四端统一图标管线（原厂透明战机图标）

- **文件**：[main.go](../tools/genicon/main.go)
- 原先基于 `ui.Render` 生成图标时因画布默认白底导致深色任务栏/托盘出现白色方块；现已持久化保存原厂 `oem_controlcenter.ico`，改用纯 Go ICO 解析提取内嵌 `256×256` 32 位全透明 RGBA 青色战机 PNG 帧（校验四角 `alpha==0`），同步生成 `app_icon.png` (256px)、`tray_icon.png` (64px) 及含 `16–256px` 多尺寸透明 PNG `RT_ICON`、`RT_GROUP_ICON` 与 `PerMonitorV2 + UTF-8` 清单（v2.2.1.0）的 `icon_windows_amd64.syso`；标题栏左侧同步改为 `ui.Image(a.titleIcon)`。

### 4.8 最高级 `SYSTEM` 单任务自启动（大带小）

- **文件**：[startup.go](../internal/startup/startup.go)、[session_windows.go](../internal/session/session_windows.go)、[instance_windows.go](../internal/instance/instance_windows.go)、[switch_autostart.ps1](../tools/switch_autostart.ps1)
- 启动项中仅保留 1 条 `ShenzhouFanControl_Boot`（`SYSTEM ONSTART --service`），自动清理旧登录任务 `ShenzhouFanControl`。
- `--service` 在 Session 0 先于用户登录控风；后台监听 `WTSGetActiveConsoleSessionId` + `WTSConnectState==WTSActive` + `explorer.exe` 就绪后，调用 `WTSQueryUserToken` -> `TokenLinkedToken` -> `DuplicateTokenEx` -> `SetTokenInformation(TokenSessionId)` -> `CreateProcessAsUserW` 免 UAC 拉起 `--tray-only --replace`。
- `Global\ShenzhouFan_SingleInstance` 与 `Global\ShenzhouFan_Shutdown` 配备跨会话 SDDL（`SYSTEM` + `Administrators` 完全控制，`Authenticated Users` `SYNCHRONIZE | EVENT_MODIFY_STATE`），确保 Session 0 与 Session 1 平滑移交退出。

---

## 五、完整版本演进与 v2.2 改动明细

- **v1.0（初始搭建）**：完成 IDA 9.5 逆向分析与 `SQ111` 探测，搭起纯 Go + MyGo 控制台骨架（`probe.exe`、`shenzhou-fan.exe`、`dryrun` / `pawnio` 引擎）。
- **v2.0（Argus 化重构与真实风扇修复）**：逆向 `sq111_backup.rom` 锁定 `EC[0xC3].b0 FANM` 真强冷、独立 `EC[0x50].b0` Win 键锁与 `P006B0` 12 张原厂表；改版为顶栏标签 + 左侧监控栏 + P/E 逐核波形；支持 3–12 节点曲线与刷新间隔调节。
- **v2.1（稳定性与细节大修）**：
  - 修复 `0x90` 瞬态回读误差（`ReadECStable` + `±3%` 占空比确认）。
  - 新增 Intel RAPL `Tau` 读写恢复。
  - 底部状态栏改为仅展示本软件运行遥测，系统指标归入总览。
  - 根治切模式闪退（全量 `postUI` 跨线程修复 + `postui_test.go`）。
  - 统一四端图标、抬高 Toast 避免遮挡底栏。
  - 增加强冷定时/降温自动关闭与倒计时、可见「还原默认」按钮与自然预设排序。
- **v2.2（当前版本 — 视觉精修、聚焦反馈、缩放、MUX 与自启动接管）**：
  - **配置扩展**：新增 `ui_scale_pct`（`10–250%`，默认 `110%`）与 `window_opacity_pct`（`60–100%`，默认 `88%`）及单测 `config_test.go`。
  - **去 AI 紫与高可读配色**：全面重构为原生 Windows 11 石墨灰 + 晴空蓝（亮色石板白），提亮文字对比度，默认不透明度由 `54%` 升至 `88%`，同步更新四端图标。
  - **聚焦变暗与小字升级**：接入 `c.WindowActive()` 与 `2px` 顶部聚焦条、失焦柔和暗化；左栏加宽至 `258px`，小字从 `9.5–10px` 提升至 `11px+`，迷你波形改为克制灰框。
  - **全局缩放**：基于 MyGo 原生 `c.SetZoom`（渲染安全下限 `25%`）提供 `10–250%` 滑块、防抖应用、`±5%`、预设芯片及 `Ctrl+0/±` 快捷键。
  - **独显直连增强**：`总览` 与 `GPU 0` 顶部常驻可点击 MUX 状态胶囊；`硬件开关` 页置顶全宽 MUX Hero 卡片（3 张模式卡片 + HDMI 状态 + 重新探测）。
  - **自启动接管**：`startup.go` 新增原厂任务检测/停用、`--replace` 无缝交接与一键 `TakeoverAutostart`（含中英文单测 `startup_test.go`）；新增 `设置` 页接管卡片、`tools/switch_autostart.ps1`、`bin/管理员运行_接管自启动并停用原厂.bat` 及 `uninstall.ps1 -RestoreOEM`。
- **v2.2.1（静默精简托盘、懒加载 GUI、休眠回收与实机两处修复）**：
  - **GBK 解码与原厂状态识别修复**：`activeCodePage=UTF-8` 清单会导致 `GetOEMCP()` 返回 `65001`，而中文 Windows 11 的 `schtasks.exe` 仍输出 GBK 字节且状态字段名为「模式: 已禁用」；修复 `process.DecodeOutput` 回退系统真实传统代码页（`GetACP`/`GetLocaleInfoW`/`936`）并在 `ParseTaskEnabled` 识别「模式」，新增 `decode_windows_test.go` 与实测 GBK 用例。
  - **静默无黑窗托盘与懒加载主窗口**：登录自启 `--tray-only` 时不再预创建主窗口 GPU 表面，注册 `OnWindowAllClosed(func(){})` 保持托盘常驻，`postUI` 在 `a.win == nil` 时回退 `a.panelWin.Update` 确保主线程安全；主控制台在用户点击时按需懒加载。
  - **后台遥测休眠与自动内存回收**：新增 `Service.SetUIActive(bool)` 与唤醒通道，无可见窗口（`--service` / `--tray-only` / 最小化至托盘）时跳过 12 核 PDH/NVML/RAPL 重轮询并放缓至 15s 轻量 EC 检查；打开界面毫秒级唤醒；静默启动 5s 后及隐藏关窗 2s 后自动防抖执行 `TrimMemory(false)`。
  - **精简托盘面板与菜单**：快捷面板缩至 `332×286` 石墨灰风格，直出 CPU/GPU 温度功耗转速、三档模式、强冷与「清理内存 / 打开主控制台」；右键菜单精简实用。
  - **设置页长路径溢出修复**：修正 `kvRow` 为左侧 `Shrink(0)` + 右侧 `Grow(1)/MinWidth(0)/TextAlign(Right)` 并为长说明加上 `Width(Fill)`，彻底消除 110%+ 缩放下右侧开关被裁切问题。
  - **顶部蓝条移除、`GMC_WMIEvent EventDetail` 热键修复与幂等退出释放**：移除主窗口顶部 `2px` 蓝色细条；修复 `GmwmiCli.cs` 因直接索引不存在的 `evBytes` 属性抛异常吞掉所有热键事件的问题（改为安全遍历优先读取 `EventDetail` 并跳过 `SECURITY_DESCRIPTOR`），重编 `GmwmiCli.exe` 并在 `watchEvents` 增加事件日志；`Service.Stop()` 加 `stopOnce` 确保每次退出严格幂等释放强冷 `EC[0xC3].b0=0` 并写回 `0xFF/0xFF`。
- **v2.2.3（2026-12-31 — CPU 实时限频原因检测、适配器供电状态与免拔电重刷 EC 功耗表）**：
  - **现象 / 需求**：长时使用后偶发锁频至 2.0–2.2 GHz 需插拔电源才恢复睿频；需要只读监测 CPU 实时限频原因、核心电压、TjMax/TCC 温度墙与适配器/电池供电状态，并提供免拔电重刷 EC 功耗表入口。
  - **根因**：`SQ111 / IT5570E (P006B0)` 可在异常工况下拉低 `BD PROCHOT` 或将 `MCHBAR 0x59A0` / `ECL1 (EC[0x34])` 钳位至 30W 以下；无驱动层仅靠 `GetSystemPowerStatus` 也无法看清 Wh/实时充放电功率与 Windows `MhzLimit`。
  - **改动文件**：[cpupower_windows.go](../internal/engine/pawnio/cpupower_windows.go)、[pawnio_test.go](../internal/engine/pawnio/pawnio_test.go)、[sysinfo_windows.go](../internal/engine/sysinfo/sysinfo_windows.go)、[sysinfo_windows_test.go](../internal/engine/sysinfo/sysinfo_windows_test.go)、[main.go](../cmd/probe/main.go)、[app.go](../internal/app/app.go)、[diagnostics.go](../internal/app/diagnostics.go)、[app.go](../internal/ui/app.go)、[pages.go](../internal/ui/pages.go)、[render_preview_test.go](../internal/ui/render_preview_test.go)。
  - **实现要点**：严格限定只读 `IntelMSR.bin` 白名单寄存器（`0x19C`、`0x1B1`、`0x1A2`、`0x198`）解码 `PROCHOT# / Thermal / Power Limit / Current EDP / Cross-Domain` 与 `Vcore / 倍频 / TjMax / TCC`；免驱动调用 `CallNtPowerInformation(SystemBatteryState=5)` 与 `ProcessorInformation(11)` 读取 `Wh`、充放电功率及 `MhzLimit`；新增 `RefreshECPowerTable()` 通过 `WMI 0xFB00/0x0300` 快速切换模式强制 EC 重载功耗表而不改动电源方案或强冷状态；体检升级为 7 项并在 `CPU`、`总览`、`引擎诊断` 集成 3×2 指示卡与 KV 表。
  - **待办或注意事项**：`IntelMSR.bin` 未包含 `0x1FC / 0x64F / 0x690 / 0x6B0 / 0x6B1`，禁止越界调用；管理员权限运行 `bin/管理员运行_probe探测.bat` 或重启提权主程序即可查看真实 MSR 数值。
- **v2.2.4（2026-12-31 — 收敛为最高级 `SYSTEM` 单任务自启动「大带小」）**：
  - **现象 / 需求**：启动项管理中同时存在 `ShenzhouFanControl` 和 `ShenzhouFanControl_Boot` 两条显得冗余，要求仅保留最高级 `SYSTEM` 1 条并彻底清理软件内与系统中的第二条登录项。
  - **改动文件**：[instance_windows.go](../internal/instance/instance_windows.go)、[instance_windows_test.go](../internal/instance/instance_windows_test.go)、[session_windows.go](../internal/session/session_windows.go)、[session_windows_test.go](../internal/session/session_windows_test.go)、[main.go](../cmd/shenzhou-fan/main.go)、[startup.go](../internal/startup/startup.go)、[startup_test.go](../internal/startup/startup_test.go)、[app.go](../internal/app/app.go)、[app.go](../internal/ui/app.go)、[pages.go](../internal/ui/pages.go)、[render_preview_test.go](../internal/ui/render_preview_test.go)、[switch_autostart.ps1](../tools/switch_autostart.ps1)、[README.md](../README.md)。
  - **实现要点**：`Global\` 互斥体与退出事件改用跨会话 SDDL；新增纯 Go `internal/session` 在 Session 0 `--service` 中等待 `explorer.exe` 就绪后免 UAC 拉起关联管理员令牌的静默托盘并优雅移交退出；移除 UI/App/Startup 中的独立登录任务开关、状态胶囊与创建逻辑，脚本与 `SetBootEnabled(true)` 自动删除旧 `ShenzhouFanControl`。
- **v2.3.0（2027-01-01 — 零心跳文件看门狗、常驻 WMI 管道、内存优先日志与强冷上限）**：
  - **现象 / 需求**：任务管理器观察到明显后台 I/O（实测 5.8k 次写操作、8.4M 次 OtherIOCTL、196 KB 持续增长的日志及每秒拉起 `GmwmiCli.exe`）；同时强冷 `FANM=1` 固定满转偏吵，希望支持可调风扇上限。
  - **改动文件**：[GmwmiCli.cs](../tools/gmwmi-cli/GmwmiCli.cs)、[client.go](../internal/engine/gmwmi/client.go)、[watchdog.go](../internal/watchdog/watchdog.go)、[watchdog_test.go](../internal/watchdog/watchdog_test.go)、[main.go](../cmd/shenzhou-fan/main.go)、[device_windows.go](../internal/engine/pawnio/device_windows.go)、[logging.go](../internal/logging/logging.go)、[logging_test.go](../internal/logging/logging_test.go)、[config.go](../internal/config/config.go)、[config_test.go](../internal/config/config_test.go)、[controller.go](../internal/controller/controller.go)、[logic_test.go](../internal/controller/logic_test.go)、[app.go](../internal/app/app.go)、[app.go](../internal/ui/app.go)、[pages.go](../internal/ui/pages.go)、[build_release.ps1](../tools/build_release.ps1)、[README.md](../README.md)。
  - **实现要点**：`GmwmiCli.exe serve` 常驻管道消除每秒 `.NET` 进程启动；看门狗改用 `Local\ShenzhouFan_WD_HB/STOP_<pid>` 内核事件与 `WaitForMultipleObjects`（彻底移除每 3 秒磁盘心跳文件）；日志硬上限降至 `512 KB × 1`，新增 `DiskModeOff / Events / Verbose` 与 `PrintfMem` 并抑制未变转速的心跳刷屏；`waitBusIdle`/`waitStatus` 加入微秒退避大幅削减 PawnIO IOCTL；新增 `boost_max_speed`（60–100%，`<100%` 走闭环 `EC[0x2C/0x2D]` 不开 `FANM=1`，物理 `Fn+1` 亦遵守上限）。
- **v2.3.1（2027-01-01 — 强冷保底与高温曲线取最高 + 打包清理与独立重启）**：
  - **现象 / 需求**：静音强冷 `<100%` 此前在高温下会把曲线压低至 `boostCap` 并禁用 `FANM=1`；同时希望打包脚本自动清理旧 `dist/` 产物并通过 `explorer.exe` 独立拉起重启（避免被终端/任务 Job Object 连带关闭）。
  - **改动文件**：[controller.go](../internal/controller/controller.go)、[logic_test.go](../internal/controller/logic_test.go)、[app.go](../internal/app/app.go)、[pages.go](../internal/ui/pages.go)、[app.go](../internal/ui/app.go)、[main.go](../tools/genicon/main.go)、[build_release.ps1](../tools/build_release.ps1)、[README.md](../README.md)。
  - **实现要点**：`<100%` 强冷改为 `max(curve/target, boostCap)` 保底语义，移除将高温目标压回 `boostCap` 的分支，允许 `BoostAtMax` 在曲线 ≥95%（回差 90%）时正常触发硬件 `EC[0xC3].b0 FANM=1` 满转；单测 `TestControllerCappedBoostTakesMaxWithCurve` 覆盖 `45°C/78°C/90°C` 三段切换。

---

## 六、上下文留档与后续维护指南

### 6.1 `config.json` 位置与关键字段

默认路径：`%LOCALAPPDATA%\ShenzhouFan\config.json`

| 字段 | 类型 / 范围 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `curve` | `3..12` 点 | 8 节点均衡 | 温度-转速映射曲线 |
| `strategy` | `weighted/max/cpu/gpu` | `weighted` | 温控源策略 |
| `control_mode` | `curve/target/manual` | `curve` | 调速模式 |
| `write_engine` | `pawnio/dryrun` | `pawnio` | 风扇写入引擎 |
| `boost_at_max` | bool | `true` | 目标 ≥95% 时联动强冷 |
| `boost_auto_off` | `off/3m/5m/10m/temp50/temp55` | `5m` | 强冷自动退出规则 |
| `theme` | `dark/light` | `dark` | 主题 |
| `window_backdrop` | `acrylic/mica/tabbed/solid` | `acrylic` | Win11 窗口材质 |
| `window_opacity_pct` | `60..100` | `88` | 玻璃不透明度百分比 |
| `ui_scale_pct` | `10..250` | `110` | 全局界面缩放百分比（渲染下限 25%） |
| `refresh_interval_ms` | `500..10000` | `2000` | 界面与遥测刷新间隔 |
| `auto_elevate` | bool | `true` | 启动时自动请求管理员权限 |
| `process_priority` | `normal/above_normal/high` | `above_normal` | 进程调度优先级 |
| `mem_limit_mb` | `16..512` | `64` | Go 软内存上限 |
| `auto_trim_minutes` | `0..120` | `5` | 自动内存回收周期（0 关闭） |

### 6.2 构建、测试与预览命令

```powershell
Set-Location -LiteralPath 'D:\zhaohui\神州s8驱动\shenzhou_fan'

# 重新生成图标与清单
go run ./tools/genicon

# 全量测试
CGO_ENABLED=0 go test -v ./...

# 渲染多页面视觉预览 PNG（需设环境变量）
$env:SHENZHOU_RENDER_PREVIEW = '1'
CGO_ENABLED=0 go test -v ./internal/ui -run TestRenderVisualPreview

# 编译正式发布产物（若 exe 正被运行锁定，先 Move-Item 到 bin 外再编译）
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -H windowsgui" -o bin/shenzhou-fan.exe ./cmd/shenzhou-fan
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o bin/probe.exe ./cmd/probe
```

### 6.3 后续维护踩坑清单

1. **任何后台 goroutine 不得直接写 `ui.Signal` 或调 `c.Toast()`**，必须经 `a.postUI` / `a.postRefreshAndToast` / `a.toastMsg`。
2. **禁止在轮询中加入 `GMWMI GET 0x0202`**（`SQ111` DSDT 副作用会写 CMOS `0xB0`）。
3. **禁止直接写 `EC[0xD6]`**（`TRTM` 过热比较寄存器）。
4. **PowerShell/Go 热替换正在运行的 `shenzhou-fan.exe`**：Windows 不允许覆盖映射中的 exe，应先将其 `Move-Item` 移至 `bin\` 之外再编译写入新文件。
5. **`c.SetZoom` 会等比缩放整个内容区含自定义标题栏**：若新增固定宽高弹层/窗口，需留意窗口最小尺寸 `MinWidth/MinHeight` 是否在高缩放下舒适。
6. **任务计划操作需管理员权限**：`ControlCenter` 任务与 `ShenzhouFanControl_Boot` (`SYSTEM`) 必须在提权环境（软件内按钮或 `.bat` 脚本）下修改。

---

## 七、开发留档与日常维护记录清单

### 7.1 必须长期备份保管的 5 类核心资产

| 资产 | 路径 | 重要性 |
| --- | --- | --- |
| 原厂 `SQ111` BIOS 备份镜像（10 MB） | `资料/bios/sq111_backup.rom` | 救砖与后续逆向基准，严禁丢失 |
| IDA 9.5 / BIOS 逆向报告 | `ANALYSIS_REPORT.md`、`analysis/`、`资料/bios/out/` | 记录 `0x2C/0x2D/0xC3/0x50/0xD6` 等所有实证偏移 |
| 原厂透明战机图标与签名校验模块 | `internal/ui/assets/oem_controlcenter.ico`、`assets/pawnio/*.bin` | 离线重新构建与防篡改校验 |
| 当前个人温控与界面配置 | `%LOCALAPPDATA%\ShenzhouFan\config.json` | 含 3–12 节点曲线、110% 缩放、88% 不透明度等偏好 |
| 运行与崩溃诊断记录 | `%LOCALAPPDATA%\ShenzhouFan\shenzhou_fan.log`、`crash.log`、`diagnostics_*.txt` | 排障、复盘异常与核查自动重启次数 |

### 7.2 崩溃落盘、自动重启与计划任务防强杀机制

1. **崩溃日志 (`crash.log`)**：主程序与看门狗启动初期均调用 Go 标准库 `debug.SetCrashOutput`，自动把任意 goroutine 的未恢复 panic 与运行时致命崩溃完整堆栈写入 `%LOCALAPPDATA%\ShenzhouFan\crash.log`（超过 `2 MB` 自动轮转 `crash.log.1`）。诊断页「导出诊断报告」会自动附带 `crash.log` 尾部片段。
2. **看门狗双重兜底 (`--watchdog`)**：
   - 正常退出时 `Service.Stop()`（`stopOnce` 幂等）删除 `heartbeat-<pid>.txt`，看门狗静默退出，绝不误重启。
   - 异常崩溃/强杀超过 `30s` 无心跳：看门狗立即清除 `EC[0xC3].b0` 并写回 `EC[0x2C/0x2D]=0xFF`（风扇交还 BIOS 自动曲线），同时写入 `crash.log` 与运行日志。
   - **防死循环自动重启**：记录 `relaunch_history.json`，10 分钟内最多自动拉起 **3 次**（按运行模式恢复 `--tray-only --replace` 或 `--service --replace`）；超限则停机并保持风扇处于 BIOS 安全自动态。
   - 启动时自动调用 `CleanStaleHeartbeats` 清理死进程残留的 `heartbeat-*.txt`。
3. **硬化计划任务 XML（防电池强杀与 72 小时限制）**：
   - `startup.go` 与 `tools/switch_autostart.ps1` 均显式配置 `DisallowStartIfOnBatteries=false`（电池开机自启）、`StopIfGoingOnBatteries=false`（拔电源不强杀）、`ExecutionTimeLimit=PT0S`（取消 72 小时默认上限）、`StartWhenAvailable=true` 与 `RestartOnFailure`（1 分钟重试，最多 3 次）。

### 7.3 后续每次改动建议留档模板

每次迭代发版或修 Bug 后，在第五章追加一条记录：

```markdown
- **vX.Y.Z（YYYY-MM-DD — 一句话主题）**：
  - **现象 / 需求**：...
  - **根因**：...
  - **改动文件**：...
  - **验证结果**：`go test` / 实机日志 / 截图核查
  - **待办或注意事项**：...
```

