# Shenzhou S8（Hasee QNLXS / NLXB / SQ111）原生控制中心方案设计

- 项目路径：`D:\zhaohui\神州s8驱动\shenzhou_fan`
- 参考仓库：`D:\zhaohui\神州s8驱动\shenzhou_fan\资料\ecc`（`buglyz/ecc`）
- 逆向依据：`analysis/orig/ControlCenter.exe`、`ControlCenterDaemon.exe`、`ControlCenterC64.dll`、`ControlCenter64.sys`
- 技术栈：**纯 Go（`CGO_ENABLED=0`）+ `egoist/mygo` 原生 GPU 桌面端（`package ui` + `ui/chart` + `ui/Painter`）**，零 WebView、零 Node/HTML 依赖

> **工具链提醒**：当前本机 Go 为 **`1.27.1`**，而 `egoist/mygo` 最新 `main` 分支 `go.mod` 要求 **`go 1.27.3`**。落地时需先确认：锁定兼容 Go 1.27.1 的 release tag，或开启 `GOTOOLCHAIN=auto`（按需自动拉取 1.27.3）。

---

## 一、功能全量清点（`buglyz/ecc` + 官方控制中心全部公开/隐藏功能）

### 1.1 来自 `buglyz/ecc` 的全部能力（100% 纳入）

- **实时监控与采样**：CPU/GPU 温度、目标合成温度、风扇占空比上限与实测占空比、CPU/GPU/SYS RPM、1–480 分钟历史曲线回溯（最多 28,800 点）。
- **三种风扇调速模式**：
  - 曲线模式（5 点可拖拽 + 表格精确编辑，支持 4 种温度合成策略：`weighted 0.7/0.3`、`max`、`cpu`、`gpu`）
  - 目标温度模式（比例律 `Bias + KP * (temp - Target)` + 死区 + 升降速率限制 + `min/max`）
  - 手动锁定模式（0–100% 绝对上限锁定 / 一键交还 EC 原厂曲线 `0xFF`）
- **预设挡位管理**：内置 静音 / 平衡 / 性能；支持新建自定义挡位（最多 24 个）、显式保存、恢复内置默认、删除、修改状态标记。
- **稳定性与安全防护**：
  - 首次有效温度前不接管 EC；连续 3 周期无有效温度自动释放交还固件
  - 高温硬保护（CPU ≥ 92°C 或 GPU ≥ 87°C 强制写 `0xFF`，回差 5°C 解除）
  - 滞回（1.5°C）、漂移校正、10 秒心跳写回
  - 独立看门狗进程（心跳超时 30 秒自动写回 `FF/FF`）
  - 全局单实例互斥体 + 优雅退出信号事件（确保退出时执行 `0xFF` 释放）
  - 与原厂 `ControlCenter` 的 `FanControlStatus` 所有权仲裁
  - 配置文件原子写入 + 损坏自动备份恢复 + 轮转日志
- **桌面集成**：动态托盘图标（温度/转速状态 + 写失败告警）、开机自启（任务计划程序，`Program Files` 下 HIGHEST 免 UAC）、深浅主题切换、`--dry-run` / `--simulate` / `--no-browser` / `--no-tray` 等调试开关。
- **修复 `ecc` 审计报告中的已知缺陷**（见 `资料/ecc/docs/audit/2026-08-01-security-review.md`）：
  - 启动前做 SMBIOS 机型/BIOS 档案识别，未知固件默认只读/dry-run
  - 区分 Fan1/Fan2 独立应用状态与独立释放 timeout，避免部分写成功被掩盖
  - 温度采集优先按稳定传感器名匹配，且拒绝把 `{"cpu":null,"gpu":null}` 当成功清零退避
  - 原生桌面端直接走 Go 进程内调用，彻底消除本地 HTTP API 未鉴权/CSRF/DNS rebinding 风险

### 1.2 来自官方 `ControlCenter.exe` / `Daemon` 的全部能力（含隐藏功能）

全部底层通道经 IL 扫描 100% 确认，汇总为 `root\wmi:RW_GMWMI`（GUID `{644C5791-B7B0-4123-A90B-E93876E0DAAD}`，32 字节小端缓冲区）+ Windows 原生 API：

| 类别 | `RW_GMWMI` 命令字 (`a0/a1`) | 官方来源方法 | 是否隐藏 | 纳入设计 |
| --- | --- | --- | --- | --- |
| 硬件能力探测 | `0xFA00 / 0x0201` | `CheckBIOSVersion` / `HiddenLEDControlPage` / `GetSupportStatus` | 是 | 启动自动探测 BIOS 能力、机型代号与 `IsNewPowerMode`，用于动态解锁/置灰不支持的开关 |
| 基础传感器 | `0xFA00 / 0x0200` | `GetHardwareInformation` / `MonitorAlpha` | 否 | CPU/GPU 温度、CPU/GPU RPM |
| 系统风扇传感器 | `0xFA00 / 0x0207` | `GetHardwareInformation2` | 视机型 | 3 风扇机型额外显示 SYS 温度/RPM |
| 默认风扇数据 | `0xFA00 / 0x0205` | `GetDefaultFanData` | 是 | 读取 BIOS 出厂默认风扇表做对照/一键恢复 |
| 自定义风扇写入 | `0xFB00 / 0x0205` | `SetFanSpeedWMI` | 否 | CPU/GPU/SYS 百分比写入（WMI 引擎） |
| 风扇接管开关 | `0xFA00 / 0x0206`、`0xFB00 / 0x0206` | `Get/SetFanControlStatus` | 是 | 1=用户控制，0=BIOS 自动 |
| 电源/适配器状态 | `0xFA00 / 0x0202` | `GetAdpaterStatus` / `GetHardwareStatus` | 否 | AC 插入检测、硬件开关状态 |
| 性能模式切换 | `0xFB00 / 0x0300` | `SetPowerMode` | 否 | 0=狂暴、1=游戏、2=办公（联动官方 `office/Gaming/HighPerformance` 电源方案 GUID） |
| 显卡显示模式 / MUX | `0xFA00 / 0x0203`、`0xFB00 / 0x0203` | `GetDisplayStatus` / `SetDisplayControl` | 隐藏/受限 | 读取/切换 Hybrid（混合）↔ Discrete（独显直连）；含二次确认与重启提示 |
| HSR 高刷切换 | `0xFA00 / 0x0204`、`0xFB00 / 0x0204` | `GetHSRStauts` / `SetHSRStatus` | 是 | 刷新率档位切换（探测支持才解锁） |
| Win 键锁 | `0xFB00 / 0x0200` | `SetWinKey` | 隐藏/热键 | 锁定/解锁 Windows 键（同步注册表 `WinKey`） |
| 键盘背光 / LED | `0xFA00 / 0x0100`、`0xFB00 / 0x0100` | `get_led` / `SetSingleDevice` / `SetAllLEDDevice` / `SetAllKBLEDDevice` | 被 `HiddenLEDControlPage` 门槛隐藏 | 背光开关、分区/全局 RGB 选色、模式与亮度（按探测结果启用） |
| 热键事件监听/清标志 | `GMC_WMIEvent` + `0xFB00 / 0x0400` | `MonitorWMIACPIEvent` / `SetEventStatus` | 后台 | 监听 Fn 性能模式/背光/摄像头/亮度热键并弹出同步提示 |
| 硬件设备开关 | `SetupAPI`（参考 `VGA.ini` / `Camera.ini`） | `MySwitchHWFunc` / `MyGPUFunc` | 隐藏 | 摄像头（`USB\VID_0408...`）软开关；独显禁用仅作高级专家项并强确认 |
| CPU/GPU 详尽遥测 | **用户态替代方案**（不用 `CCDRV1`） | 替代 `ControlCenterC64.dll` + `NVGPU` | — | `nvml.dll` 直读 RTX 4060 频率/功耗/显存/占用/温度/风扇；Windows PDH/性能计数器/`CallNtPowerInformation` 读 CPU 主频与占用（彻底告别未 WHQL 签名的 `ControlCenter64.sys`） |
| 电源方案管理 | `powrprof.dll` | `MyPowerPlan` / `MyPowerPlanBase` | 后台 | 枚举/导入/切换 Windows 电源方案 |
| 注册表同步与语言 | `HKLM\...\NL5\ControlCenter` | `GMRegisty` | — | 读取/同步 `ModeBeforeDC`、`FanControlStatus`、`UserFan1..3`、`LED*`、`WinKey` |

---

## 二、可切换的双读写引擎架构（核心亮点）

把“读传感器 / 写风扇 / 切模式 / 管设备”全部抽象为统一接口，可在 **设置 → 引擎与诊断** 里一键切换与实时对比：

1. **读取引擎（Sensor & Telemetry Engine）**：
   - `RW_GMWMI`（默认快读，零子进程驻留、直接读取 CPU/GPU 温度与 RPM）
   - `LibreHardwareMonitor`（可选增强，读更细的 CPU Package/核心温度与功耗；修复 `ecc` 中 PowerShell JSON 空值与传感器下标脆弱问题）
   - `NVML`（`nvml.dll` 直调，RTX 4060 实时频率、功耗 W、显存、利用率、温度）
   - `Windows 原生`（PDH / `GlobalMemoryStatusEx` / `CallNtPowerInformation`，零驱动读取 CPU 主频/占用/内存/磁盘/AC 电量）
   - `PawnIO` EC 直读（`0x2C/0x2D/0x2E/0x2F/0x58/0x59/0xB0-0xB3`，用于诊断页原始寄存器对照）

2. **风扇写入引擎（Fan Write Engine）**：
   - **`PawnIO` EC 上限模式（默认，推荐）**：WHCP 签名驱动 + `LpcACPIEC.bin`（SHA-256 校验），直接控制 `0x2C/0x2D` 占空比上限，支持 `0x2E/0x2F` 实际占空比校验、`0xFF` 释放与独立看门狗。
   - **`RW_GMWMI` 原生模式（实验/按探测启用）**：调用 `0xFB00/0x0206`（切用户模式）+ `0xFB00/0x0205`（下发 CPU/GPU/SYS 百分比）。启动时先探测 `0xFA00/0x0201` 与回读验证，不支持则自动禁用切换或提示风险。
   - **`只读观察 / Dry-Run` 安全模式**：不发送任何风扇或 EC 写入，专门用于 `SQ111` 首次上机核对寄存器、WMI 响应与曲线预演。

3. **模式与硬件控制引擎（Platform Engine）**：
   - **性能模式**：`RW_GMWMI 0xFB00/0x0300`（狂暴 / 游戏 / 办公）+ 可选联动 `powrprof.dll` 电源方案切换（解决原厂只改图标不切方案的问题）。
   - **隐藏功能控制**：统一走 `RW_GMWMI` 能力探测门控（探测返回支持才解锁操作；默认折叠在「高级 / 隐藏功能」页，带风险标签与原始帧日志）。
   - **原始协议调试器（开发者/逆向专属）**：可只读查看 `RW_GMWMI` 32 字节帧（`a0..a5`）和 EC 256 字节快照（十六进制网格 + 与上次对比高亮变动寄存器），方便把 `SQ111` 与 `SQ131` 彻底比对清楚。

---

## 三、`egoist/mygo` 原生桌面端 UI 设计（“做好看”）

### 3.1 视觉方向：精密暗黑遥测仪表盘（支持深/浅双主题，默认深色）

- **配色 Token（Semantic Palette）**：
  - 背景层级：底色 `#0B0F17` / 侧栏与面板 `#111827` / 浮层卡片 `#182234` / 描边 `#263248`
  - 语义强调：主色（冰青）`#22D3EE`（CPU / 交互激活）、辅助（翡翠绿）`#10B981`（正常/运行/安全）、GPU（紫靛）`#A78BFA`、警告（琥珀）`#F59E0B`（高温预警/未验证项）、危险（绯红）`#EF4444`（高温保护/写失败）
  - 文字：主文 `#F1F5F9` / 次文 `#94A3B8` / 弱提示 `#64748B`
- **布局与交互**：
  - 左侧精简图标导航栏（64px 或可折叠 188px），右侧高密度 Bento 卡片主区，最小窗口 `1040×680`，无多余弹窗
  - **顶栏状态条**：机型徽章（`QNLXS · SQ111`）、当前读写引擎胶囊（可点开快切：`PawnIO` / `GMWMI` / `只读预演`）、AC 电源状态、一键「交还 BIOS 曲线」紧急按钮
  - **矢量图标**：全部自定义矢量路径绘制（via `ui.Painter`），不使用 Emoji 当图标

### 3.2 六大原生页面

1. **总览（Dashboard）**：CPU/GPU 温度与主频大字遥测卡（带环形进度与实时微折线）、CPU/GPU/SYS RPM 与占空比卡、当前性能模式大按钮组（狂暴 / 游戏 / 办公 / 静音自定义）、`ui/chart` 实时多序列温度/转速历史曲线（1–480 分钟一键切换）。
2. **风扇与曲线（Cooling）**：
   - 分段切换：曲线模式 / 目标温度模式 / 手动锁定 / 官方 8 点曲线预览
   - **原生 GPU 拖拽画布（`ui/Painter`）**：丝滑拖动控制点 + 实时悬浮读数 + 当前温度十字准星 + 同步精确数值表格（双轨编辑）
   - 温度合成策略选择器 + 预设挡位栏（静音/平衡/性能 + 自定义新增/保存/恢复默认/删除，带「已修改」圆点提示）
   - 目标温度模式专属参数舱（Target / Hysteresis / KP / Bias / Min-Max / Up-Down Step）
3. **灯光与背光（Lighting）**：基于 `0xFA00/0x0100` 探测结果展示；支持背光总开关、分区/全区选色板、4 套模式预设同步（办公/游戏/狂暴/自定义）、亮度与灯效预览。
4. **隐藏与硬件功能（Platform & Hidden）**：
   - 性能模式与 Windows 电源方案联动映射
   - **GPU 显示模式（Hybrid ↔ Discrete）**、**HSR 高刷开关**、**Win 键锁**、**摄像头硬件开关**（每项显示当前探测状态：`已支持` / `固件未响应` / `仅限重启生效`）
   - `GMC_WMIEvent` 实时热键事件流
5. **引擎与诊断（Engine & Diagnostics）**：
   - 读/写引擎自由切换卡片（带健康度与延迟显示）
   - **EC 256 字节只读快照网格**（高亮变化位）+ **`RW_GMWMI` 帧测试台**（预设只读命令一键查询）
   - 运行日志实时滚动查看与导出
6. **设置（Settings）**：开机自启（任务计划程序状态）、托盘常驻与悬停快捷面板、主题切换、高温保护阈值（仅允许安全范围内微调）、配置导入/导出、原厂控制中心共存仲裁状态。

### 3.3 托盘常驻与快捷悬浮面板

- 利用 `mygo` 原生 Tray + 无边框面板窗口：左键托盘弹出精致迷你仪表盘（看温度/RPM + 一键切狂暴/游戏/办公/静音 + 交还 BIOS）；右键菜单打开主窗口或优雅退出（触发 `0xFF` 释放）。

---

## 四、目录结构设计

```text
D:\zhaohui\神州s8驱动\shenzhou_fan\
├── cmd\shenzhou-fan\          # 应用入口、CLI 参数、看门狗子模式、单实例与优雅退出
├── internal\
│   ├── platform\              # SMBIOS 机型/BIOS 档案识别（SQ111 / SQ131 / SP122 / 未知）
│   ├── engine\
│   │   ├── pawnio\            # PawnIO 2.x + LpcACPIEC.bin 后端（SHA-256 校验、Mutex、OBF 回退）
│   │   ├── gmwmi\             # 原生纯 Go RW_GMWMI 协议 + WMI 传输（或轻量 GmwmiCli 封装）+ GMC_WMIEvent 监听
│   │   ├── nvml\              # nvml.dll 纯 Go purego 调用（RTX 4060 遥测）
│   │   ├── lhm\               # 可选 LibreHardwareMonitor 增强温度源（带空值保护与退避）
│   │   ├── sysinfo\           # PDH / CallNtPowerInformation / GlobalMemoryStatusEx（替代 CCDRV1）
│   │   ├── powerplan\         # powrprof.dll 电源方案枚举/切换/导入
│   │   └── hwswitch\          # SetupAPI 设备开关（摄像头等，参照 Camera.ini/VGA.ini）
│   ├── controller\            # 核心控制循环（双风扇独立状态、滞回、目标模式、高温硬保护、失温释权）
│   ├── watchdog\              # 独立心跳看门狗（30s 超时写回 FF/FF）
│   ├── config\                # JSON 配置持久化（唯一 tmp 原子替换、备份恢复、预设管理）
│   ├── startup\               # schtasks 计划任务管理 + 安全路径判断
│   ├── nl5\                   # 原厂 ControlCenter 注册表同步与所有权仲裁
│   ├── app\                   # 服务容器与状态 Signal 桥接
│   └── ui\                    # mygo 原生 GPU 界面（theme、components、curve_canvas、pages/*、tray）
├── assets\pawnio\             # LpcACPIEC.bin（附来源与 SHA-256 校验）
├── docs\                      # 协议文档与分析报告
└── 资料\ecc\                  # 参考仓库（只读保留）
```

---

## 五、分阶段落地计划（建议顺序）

1. **阶段 1 — 基础骨架与 `SQ111` 实机探测工具**：搭建 Go module、完成 `platform` / `engine/pawnio` / `engine/gmwmi` / `engine/sysinfo` / `engine/nvml`，先跑通**纯只读** CLI 探测，确认本机 `SQ111` 对 `0x2C/0x2D/0x2E/0x2F/0x58` 与全部 `RW_GMWMI` `0xFA00/0x0200..0x0207`、`0x0100` 的真实返回。
2. **阶段 2 — 双引擎控制核心与安全闭环**：实现 `controller`、`watchdog`、`config`、`powerplan`、`nl5` 仲裁，并补齐单元测试（曲线插值、目标模式、失温释放、高温回差、双风扇独立释放）。
3. **阶段 3 — `mygo` 原生桌面端与视觉打磨**：拉取兼容 Go 版本的 `egoist/mygo`，先做主题 Token、侧边栏、总览大屏、`ui/chart` 时序图与 `ui/Painter` 可拖拽风扇曲线。
4. **阶段 4 — 完整功能与隐藏页面**：补齐灯光/背光、GPU 显示模式、HSR、Win 键锁、摄像头开关、`GMC_WMIEvent` 监听、EC/GMWMI 诊断台、托盘快捷面板与开机自启。
5. **阶段 5 — 实机受控验证与构建**：`dry-run` → `simulate` → 只读模式 → 管理员实机受控写测试（含崩溃看门狗恢复测试）→ 打包单目录绿色版 + 安装说明。
