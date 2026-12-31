# 神舟战神 S8（Hasee QNLXS / 广达 NLXB / BIOS SQ111）风扇与控制中心逆向分析报告

- 工作目录：`D:\zhaohui\神州s8驱动\shenzhou_fan`
- 参考仓库：`D:\zhaohui\神州s8驱动\shenzhou_fan\资料\ecc`（`https://github.com/buglyz/ecc`）
- 静态分析工具：`C:\Program Files\IDA Professional 9.5\idat.exe`（Hex-Rays 反编译）
- 分析日期：2026-12-30
- 操作约束：全程只读，未修改任何系统文件、服务或 EC 寄存器

---

## 一、核心结论

1. **官方内核驱动 `ControlCenter64.sys`（`\\.\CCDRV1`）不含任何风扇、性能模式或灯光逻辑**——它只是一个老式无过滤的 WinRing0 风格原始硬件透传驱动（`MSR`/`PMC`/`in`/`out`/`MmMapIoSpace`/`HalGetBusDataByOffset`/`__halt`），且无任何 ACL 或请求者模式校验。
2. **官方 DLL `ControlCenterC64.dll` 调用 `\\.\CCDRV1` 的唯一用途是计算 CPU 主频**：反编译全部 5 个导出函数证实，它只调用了 `0x9C402084`（`rdmsr`）读取 `0xE7`（`IA32_MPERF`）和 `0xE8`（`IA32_APERF`），再结合 `rdtsc` 计算主频供 UI 展示。
3. **官方控制台真正的风扇、性能模式和灯光控制通道是 `root\wmi:RW_GMWMI`（GUID `{644C5791-B7B0-4123-A90B-E93876E0DAAD}`）与事件类 `GMC_WMIEvent`（GUID `{74286D6E-429C-427a-B34B-B5D15D032B05}`）**。本机当前这两个 WMI 类均已存在且活跃（`ACPI\PNP0C14\0x1_0`）。
4. **“签名过期”不是唯一阻塞点**：原包 `ControlCenter64.sys`（18,712 B，2023-07-25）的 GlobalSign EV 证书虽在 2026-07-05 到期，但带有有效至 2033-11-22 的 DigiCert 时间戳；Windows 11 Build 26300 拒绝加载它的根本原因是**缺少微软 WHCP/WHQL 签名**。
5. **本机已安装的 `ControlCenter64.sys`（8,408 B，2026-11-10）已被替换为自签版本**：IDA 反编译证实其 13 个函数与原包完全一致，只是剥掉了 Quanta 原签名表并换用自签证书 `CN=CC Test Signing`（2026–2036）；未开测试签名仍无法加载（当前服务状态 `Stopped`）。

---

## 二、签名与文件对比

| 文件 | 大小 | 修改时间 | 签名主体 | 签发者 | 有效期 | 说明 |
| --- | --- | --- | --- | --- | --- | --- |
| 原包 `ControlCenter64.sys` | 18,712 B | 2023-07-25 | `CN=QUANTA COMPUTER INC.` | GlobalSign GCC R45 EV | 2023-05-23 ~ 2026-07-05（时间戳至 2033） | 缺微软 WHCP/WHQL |
| 已装 `ControlCenter64.sys` | 8,408 B | 2026-11-10 | `CN=CC Test Signing` | `CN=CC Test Signing` | 2026-11-10 ~ 2036-11-10 | 代码与原包完全相同 |
| 本机 `PawnIO.sys` (2.2.0) | 136,504 B | 2026-10-08 | `Microsoft Windows Hardware Compatibility Publisher` | Microsoft Windows Third Party Component CA 2014 | 有效（Running） | 微软 WHCP 签名，兼容 HVCI |

SHA-256：
- 原包 `ControlCenter64.sys`：`29EFF643548103A94873608D88BE2EA0659556AA3288C591538D5F9A198DE6F9`
- 已装 `ControlCenter64.sys`：`7DA1B77908A299708B9C62524B455CB2892A3B1561CA112D6A60970101DA8120`

---

## 三、IDA Pro 9.5 静态分析结果

### 3.1 `ControlCenter64.sys`（完整反编译报告：`analysis/orig/ControlCenter64_ida_report.txt`）

- PDB：`f:\_prog_prj\1610_nl5_led\js970_driver\jspostestercmd\sys\output\amd64\ControlCenter.pdb`
- 设备名：`\Device\CCDRV1` → `\DosDevices\CCDRV1`（`FILE_DEVICE_TYPE = 0x9C40`）
- 全部 13 个函数（核心分发 `sub_110E4`）：
  - `0x9C402000`：返回 `8`
  - `0x9C402004`：返回打开句柄计数 `dword_13110`
  - `0x9C402084` / `0x9C402088` / `0x9C40208C`：`__readmsr` / `__writemsr` / `__readpmc`
  - `0x9C402090`：`__halt()`
  - `0x9C4060CC` / `0x9C4060D0` / `0x9C4060D4`：`__inbyte` / `__inword` / `__indword`
  - `0x9C40A0D8` / `0x9C40A0DC` / `0x9C40A0E0`：`__outbyte` / `__outword` / `__outdword`
  - `0x9C406104` / `0x9C40A108`：`MmMapIoSpace` 物理内存 1/2/4 字节读写
  - `0x9C406144` / `0x9C40A148`：`HalGetBusDataByOffset` / `HalSetBusDataByOffset` PCI 配置读写
  - `0xA2AB208C`：存活探测（写入 `WORD 1, WORD 0`）
- 安全风险：无 ACL、无 `RequestorMode` 检查、无白名单限制，**绝对不应通过关闭 HVCI、开测试签名或自签方式强行加载**。

### 3.2 `ControlCenterC64.dll`（导出与反编译：`analysis/orig/ControlCenterC64_exports_decompiled.txt`、`analysis/orig/getfreq.txt`）

- 共 5 个业务导出函数（其余体积均为静态链接 MFC）：
  - `init3()`：`CreateFileW(L"\\\\.\\CCDRV1", GENERIC_READ|GENERIC_WRITE, 0, NULL, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, NULL)`
  - `close3()`：`CloseHandle(hObject)`
  - `func1()`：`MessageBoxW("Test okay", "Test")`
  - `ProcSpeedCalc()`：纯用户态 `__rdtsc()` + `QueryPerformanceCounter()`
  - `GetCoreFrequency1000()`：调用 `sub_180002640()` → `sub_1800025A0()` → **`DeviceIoControl(hObject, 0x9C402084, ...)`**，先后读取 MSR `231`（`0xE7` `IA32_MPERF`）和 `232`（`0xE8` `IA32_APERF`），按 `(APERF/MPERF) * TSC增量` 计算 CPU 频率。
- **整个 DLL 内仅出现 1 处 IOCTL 常量（`0x9C402084`）**，未调用任何端口 I/O、EC、物理内存或 PCI 接口。

### 3.3 `ControlCenter.exe` 与 `ControlCenterDaemon.exe`（.NET 反射与字符串扫描）

- `ControlCenterDaemon.exe` **不引用** `ControlCenterC64.dll` / `CCDRV1`。
- `ControlCenter.exe` 仅通过 `MyQQ_IO` / `MyQQ_IO32` 引用上述 5 个导出函数。
- 两者真正的硬件通信均封装在 `MyWmiBase`（`ReadGMWMI` / `WriteGMWMI` / `ReadGMWMI_loopback` / `WriteGMWMI_loopback`），目标为 `root\wmi:RW_GMWMI`。
- 关键字符串：`SetFanSpeedWMI`、`SetPowerMode`、`WMISetLED`、`LEDModuleControl`、`GMC_WMIEvent`、`FanControlStatus`、`ModeBeforeDC`。

---

## 四、`buglyz/ecc` 参考仓库源码架构

- **EC 写入后端（默认 `PawnIO`）**：`internal/pawnio/device_windows.go`、`device.go`
  - 打开 `\\?\GLOBALROOT\Device\PawnIO`，加载经 SHA-256 校验（`c38fd116...7906`）的 `LpcACPIEC.bin`（`PawnIO.Modules 0.2.11`）。
  - 获取全局互斥体 `Global\Access_EC`，通过 `ioctl_pio_read` / `ioctl_pio_write` 操作 ACPI EC 标准端口 `0x66`（命令/状态）和 `0x62`（数据）。
  - 含 LHM 风格回退：`waitReadReady` 先探测 OBF，若本机 EC 不置 OBF 则退化为等待 IBF 清零。
  - 目标寄存器（已验证于 `QNLXS` `SQ131` / `SP122`）：`0x2C/0x2D` 为风扇占空比上限（`0x00–0x64`，`0xFF` 交还 EC 曲线），`0x2E/0x2F` 为实际占空比，`0x58` 为 CPU 温度。
- **RPM / 模式 WMI 通道**：`internal/gmwmi/protocol.go`、`client.go`、`tools/gmwmi-cli/GmwmiCli.cs`、`test_modes.py`
  - 32 字节小端缓冲区（`a0:u16, a1:u16, a2:u32, a3:u32, a4:u32, a5:u32`）写入 `RW_GMWMI.BufferBytes` 并读回。
  - 已知命令字：
    - `0xFA00 / 0x0201`：能力探测（`a2`=model）
    - `0xFA00 / 0x0200`：传感器读取（`a2`=CPU 温度、`a3`=GPU 温度、`a4`=CPU RPM、`a5`=GPU RPM）
    - `0xFA00 / 0x0207`：系统风扇传感器
    - `0xFB00 / 0x0205`：设置风扇转速（`cpu, gpu, sys`）
    - `0xFB00 / 0x0206`：风扇模式（`1`=用户模式，`0`=交还 BIOS）
    - `0xFB00 / 0x0300`：性能模式（`0`=狂暴，`1`=游戏，`2`=办公）
- **原厂仲裁与安全机制**：
  - `internal/nl5/registry_windows.go`：监听 `HKLM\SOFTWARE\WOW6432Node\NL5\ControlCenter\FanControlStatus`，原厂接管时主动退出释放。
  - `cmd/fan-controller/watchdog.go`：独立看门狗进程，心跳超时 30 秒写回 `0xFF/0xFF`。
  - 高温硬保护：CPU ≥ 92°C 或 GPU ≥ 87°C 强制写 `0xFF` 交还 EC。
- **审核注意点**（见 `资料/ecc/docs/audit/2026-08-01-security-review.md`）：未知/未验证 BIOS（如本机 `SQ111`）必须先只读探测 EC 寄存器再写入。

---

## 五、合规修复方案对比

| 方案 | 做法 | 优点 | 局限/待确认 |
| --- | --- | --- | --- |
| **A. 用户态替身 DLL 修复官方 UI 测频依赖** | 用纯用户态 64 位 DLL 替换 `ControlCenterC64.dll`（仅实现 5 个导出函数，`GetCoreFrequency1000` 改走 Windows PDH / 性能计数器等合规 API），停用并移除 `ControlCenter64.sys` 服务 | 不关 HVCI、不开测试签名、零内核风险 | 官方 UI 模式/风扇问题本身可能还受 `RW_GMWMI` 逻辑或 `ControlCenter.exe` 判定条件影响，需单独核查 `WriteGMWMI` 调用 |
| **B. 直接使用 `buglyz/ecc` (PawnIO)** | 复用本机已运行的 WHCP 签名 `PawnIO 2.2.0` + `LpcACPIEC.bin` + `GmwmiCli.exe` | 零内核开发、带看门狗/高温保护/Web UI | `SQ111` 需先只读核对 `0x2C/0x2D/0x2E/0x2F/0x58`；仅能压低转速上限降噪 |
| **C. 自建轻量控制台（推荐长期方案）** | 在 `shenzhou_fan` 中基于 `Go` + `PawnIO` + `RW_GMWMI`，同时支持风扇上限曲线、`0xFB00/0x0300` 性能模式切换与 RPM 监控 | 彻底摆脱臃肿的官方 ControlCenter 和过期驱动 | 需管理员权限先做 `SQ111` 的 `RW_GMWMI` 与 EC 只读验证 |
