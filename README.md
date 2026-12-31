# 神舟战神 S8 D42654FH 原生控制台 (Hasee QNLXS Control Center)

![Version](https://img.shields.io/badge/version-v2.3.1-0ea5e9)
![Go](https://img.shields.io/badge/Go-1.27%20(CGO__ENABLED%3D0)-00ADD8?logo=go&logoColor=white)
![Platform](https://img.shields.io/badge/Platform-Windows%2011%20x64-0078D6?logo=windows11&logoColor=white)
![License](https://img.shields.io/badge/License-MIT-22c55e)

基于 **纯 Go (`CGO_ENABLED=0`) + [`github.com/egoist/mygo`](https://github.com/egoist/mygo)** 原生 GPU 桌面端打造的神舟战神 S8 D42654FH 控制中心。**零 Rust、零 Electron、零未签名内核驱动**，完全替代原厂过期签名的 `ControlCenter64.sys` 与臃肿控制台。

## 实测支持硬件

| 项目 | 规格 |
| --- | --- |
| 整机型号 | 神舟战神 S8 D42654FH（`Hasee QNLXS`） |
| 主板模具 | 广达 `NLXB`（`DANLXBMB8C0` / AMI Aptio V 5.27） |
| BIOS / EC | `SQ111`（04/17/2023） / `ITE IT5570E`（固件 `P006B0`） |
| CPU | Intel Core i5-12450H（4P + 4E，12 线程） |
| GPU | NVIDIA GeForce RTX 4060 Laptop GPU（5–105 W，默认 70 W） |
| 底层驱动 | 仅使用官方签名 `PawnIO`（SHA-256 校验模块）+ `RW_GMWMI` + `NVML` |

> 同模具其他 BIOS 版本请先运行 `bin\probe.exe` 进行 100% 只读核对后再启用 EC 写入。

## 界面预览

| 总览监控 | CPU 逐核波形与实时限频 |
| --- | --- |
| ![总览监控](docs/screenshots/01_overview.png) | ![CPU 逐核波形](docs/screenshots/02_cpu_cores.png) |

| 多节点风扇曲线与强冷 | 8 项体检、MSR 限频与供电诊断 |
| --- | --- |
| ![风扇曲线编辑器](docs/screenshots/03_fan_curve.png) | ![引擎诊断](docs/screenshots/04_diagnostics.png) |

## 核心功能

- **原生 Windows 11 界面**：石墨灰 + 晴空蓝暗/亮双主题、亚克力/云母/纯色材质切换、窗口不透明度（60%–100%，默认 88%）、失焦自动柔和暗化、全局矢量缩放（10%–250%，默认 110%，`Ctrl+0` 复位）、静默托盘与悬浮 HUD。
- **真实 EC 闭环控风与可调上限强冷**：`3–12` 节点可拖拽风扇曲线（默认 8 节点，含静音/均衡/激进/10 节点/12 节点预设）、目标温度 PI 调节、手动定速；`ReadECStable` 防 `0x90` 瞬态误差；强冷支持自定义 **60%–100%**（默认 `100%` 走 `EC[0xC3].b0 FANM` 硬件满转；`<100%` 作为静音保底并与当前曲线取最高 `max(curve, boostCap)`，高温曲线更高时自动拉高直至 `100% / FANM` 满转，物理 `Fn+1` 同样联动），支持定时/降温自动关闭与倒计时。
- **独显直连 MUX 与功耗控制**：总览与 GPU 页顶部直达三档显卡输出切换（混合 Hybrid / 独显直连 Discrete / 纯核显 UMA）；Intel RAPL `PL1 / PL2 / Tau` 读写并在退出时自动恢复 BIOS 默认；RTX 4060 功耗墙与锁频；Windows 电源方案原生枚举联动；独立 Win 键锁、触控板与摄像头开关。
- **CPU 实时限频监测与免拔电重刷功耗表**：只读解码白名单 `IntelMSR`（`0x19C / 0x1B1 / 0x1A2 / 0x198`）检测 `PROCHOT# / BD PROCHOT`、温度墙、功耗墙、电流墙、跨域限频与 `MCHBAR < 30W`；免驱动读取 AC 适配器与电池充放电功率（W）、容量（Wh）及系统 `MhzLimit`；一键通过 `WMI 0xFB00/0x0300` 强制 EC 重载功耗表。
- **单任务最高级 `SYSTEM` 开机自启（大带小）**：仅保留 1 条 `ShenzhouFanControl_Boot` 开机任务（自动清理旧登录项与停用原厂 `\ControlCenter\ControlCenter`，保留 `HotKeyOSD`）；锁屏前直接控风，登录后自动以用户关联管理员令牌免 UAC 拉起静默托盘并平滑移交。
- **超低后台 I/O 与崩溃自愈**：看门狗改用 Win32 内核事件（零心跳文件写盘）；`GmwmiCli.exe serve` 常驻管道消除每秒拉起 `.NET` 子进程；常规调速日志纯内存 300 条环形缓冲，磁盘日志硬上限 `512 KB × 1` 并支持切换「纯内存 0 写盘」与一键清空；PawnIO 端口等待加入退避大幅降低 IOCTL 频率；全局 `debug.SetCrashOutput` 写入 `crash.log`，独立 `--watchdog` 30 秒超时释放风扇回 BIOS 并防循环重启（10 分钟最多 3 次）。

## 快速使用

1. 前往 [Releases](https://github.com/cniu6/Hasee-S8-D42654FH-ControlCenter/releases) 下载最新便携压缩包并解压（需预先安装签名 [PawnIO](https://pawnio.eu/) 驱动以启用 EC/MSR 硬件读写）。
2. 双击 `bin\shenzhou-fan.exe` 启动（默认自动弹出 UAC 请求管理员权限）。
3. 可选工具：
   - `bin\管理员运行_probe探测.bat`：100% 只读输出平台、GMWMI、NVML、供电与 EC/MSR 状态。
   - `bin\管理员运行_接管自启动并停用原厂.bat`：停用原厂控制台并启用单条最高级 `SYSTEM` 开机自启。
   - `bin\卸载_ShenzhouFan.bat`：优雅释放风扇、删除计划任务与心跳文件（支持 `-RemoveData`、`-RestoreOEM`）。

## 自动构建、打包与发布

```powershell
# 本地一键构建 + 单测 + 生成 dist/*.zip 与 SHA256SUMS.txt
powershell -NoProfile -ExecutionPolicy Bypass -File .\tools\build_release.ps1 -Version v2.3.1

# 构建、打包、平滑重启本地运行实例并直接发布到 GitHub Release
powershell -NoProfile -ExecutionPolicy Bypass -File .\tools\build_release.ps1 -Version v2.3.1 -PublishGitHub -RestartApp
```

## 安全声明

- **不写 SPI Flash、不写 UEFI NVRAM、不写 `EC[0xD6]`、不轮询 `GMWMI GET 0x0202`**（避免 `SQ111` DSDT 写入 `CMOS 0xB0` 副作用）。
- 退出或异常崩溃时均会将 `EC[0xC3].b0` 清零并写回 `EC[0x2C/0x2D] = 0xFF`，由笔记本 BIOS 接管安全自动曲线。
- 仓库不包含任何原厂驱动/程序二进制、BIOS ROM 备份或 IDA 数据库（已在 `.gitignore` 中排除）。

## 文档与致谢

- 架构与版本演进档案：[docs/PROJECT_ARCHIVE.md](docs/PROJECT_ARCHIVE.md)
- 静态逆向分析记录：[ANALYSIS_REPORT.md](ANALYSIS_REPORT.md)
- 开源组件致谢：[namazso/PawnIO.Modules](https://github.com/namazso/PawnIO.Modules)（LGPL-2.1，见 `assets/pawnio/NOTICE.md`）、[LibreHardwareMonitor](https://github.com/LibreHardwareMonitor/LibreHardwareMonitor)（MPL-2.0）、[egoist/mygo](https://github.com/egoist/mygo)、参考项目 `buglyz/ecc`。
- 本项目源码基于 [MIT License](LICENSE) 开源。
