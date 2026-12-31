param(
    [switch]$RestoreOEM,
    [switch]$NoPause
)

$ErrorActionPreference = 'Continue'

# Auto-elevate if not Administrator so OEM task and HIGHEST / SYSTEM tasks can be updated.
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($id)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Host "正在请求管理员权限以切换自启动计划任务..." -ForegroundColor Yellow
    $argList = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', "`"$PSCommandPath`"")
    if ($RestoreOEM) { $argList += '-RestoreOEM' }
    if ($NoPause) { $argList += '-NoPause' }
    Start-Process -FilePath 'powershell.exe' -Verb RunAs -ArgumentList ($argList -join ' ') -Wait
    exit
}

$root = Split-Path $PSScriptRoot -Parent
$exe = Join-Path $root 'bin\shenzhou-fan.exe'
$oemTask = '\ControlCenter\ControlCenter'
$bootTask = 'ShenzhouFanControl_Boot'
$legacyLogonTask = 'ShenzhouFanControl'

if ($RestoreOEM) {
    Write-Host "=== 恢复原厂 ControlCenter 自启动 ===" -ForegroundColor Cyan
    schtasks.exe /Change /TN $oemTask /ENABLE
    Write-Host "原厂计划任务状态：" -ForegroundColor Green
    schtasks.exe /Query /TN $oemTask /FO LIST
    if (-not $NoPause) { Read-Host "按回车键退出" }
    exit
}

if (-not (Test-Path -LiteralPath $exe)) {
    Write-Host "错误: 未找到目标程序 $exe" -ForegroundColor Red
    if (-not $NoPause) { Read-Host "按回车键退出" }
    exit 1
}

Write-Host "=== 停用原厂控制台并配置最高级 SYSTEM 单任务自启动（大带小） ===" -ForegroundColor Cyan
Write-Host "目标程序: $exe" -ForegroundColor Gray
Write-Host ""

# 1. Disable OEM ControlCenter scheduled task and stop running OEM daemon/UI.
Write-Host "[1/3] 停用原厂计划任务 $oemTask ..." -ForegroundColor Yellow
schtasks.exe /Query /TN $oemTask *> $null
if ($LASTEXITCODE -eq 0) {
    schtasks.exe /Change /TN $oemTask /DISABLE
} else {
    Write-Host "  未检测到 $oemTask (跳过)" -ForegroundColor Gray
}
foreach ($img in @('ControlCenterDaemon.exe', 'ControlCenter.exe')) {
    taskkill.exe /F /IM $img *> $null
}
Write-Host "  说明: 已故意保留 HotKeyOSD / hkosdservice，确保 Fn 音量/亮度屏幕提示正常。" -ForegroundColor DarkGray

# 2. Delete redundant legacy logon task so only ONE entry exists in Task Scheduler.
Write-Host "[2/3] 清理冗余旧登录任务 $legacyLogonTask ..." -ForegroundColor Yellow
schtasks.exe /Query /TN $legacyLogonTask *> $null
if ($LASTEXITCODE -eq 0) {
    schtasks.exe /Delete /TN $legacyLogonTask /F
    Write-Host "  已删除冗余登录任务: $legacyLogonTask" -ForegroundColor Green
} else {
    Write-Host "  未检测到旧任务 $legacyLogonTask (已干净)" -ForegroundColor Gray
}

# Shared hardened task settings: allow on battery, never kill on unplug, no 72h limit, auto-retry on failure.
$settings = New-ScheduledTaskSettingsSet `
    -AllowStartIfOnBatteries `
    -DontStopIfGoingOnBatteries `
    -ExecutionTimeLimit ([TimeSpan]::Zero) `
    -StartWhenAvailable `
    -MultipleInstances IgnoreNew `
    -RestartCount 3 `
    -RestartInterval (New-TimeSpan -Minutes 1)

# 3. Register ONLY the single SYSTEM ONSTART boot task (controls fans before logon & spawns elevated tray after logon).
Write-Host "[3/3] 注册唯一最高级 SYSTEM 开机服务任务 $bootTask ..." -ForegroundColor Yellow
$bootAction = New-ScheduledTaskAction -Execute $exe -Argument '--service' -WorkingDirectory (Split-Path $exe -Parent)
$bootTrigger = New-ScheduledTaskTrigger -AtStartup
$bootPrincipal = New-ScheduledTaskPrincipal -UserId 'S-1-5-18' -LogonType ServiceAccount -RunLevel Highest
Register-ScheduledTask -TaskName $bootTask -Action $bootAction -Trigger $bootTrigger -Principal $bootPrincipal -Settings $settings -Force | Out-Null

Write-Host ""
Write-Host "=== 最终计划任务状态与安全策略核查 ===" -ForegroundColor Cyan
foreach ($t in @($oemTask, $bootTask, $legacyLogonTask)) {
    $info = Get-ScheduledTask | Where-Object {
        ($_.TaskPath + $_.TaskName) -eq $t -or $_.TaskName -eq $t
    } | Select-Object -First 1
    if ($info) {
        $s = $info.Settings
        $act = ($info.Actions | ForEach-Object { "$($_.Execute) $($_.Arguments)" }) -join ' ; '
        $trig = ($info.Triggers | ForEach-Object { $_.CimClass.CimClassName }) -join ','
        Write-Host ("  {0}{1} | State={2} | RunLevel={3} | Triggers={4}" -f $info.TaskPath, $info.TaskName, $info.State, $info.Principal.RunLevel, $trig)
        Write-Host ("    Action={0}" -f $act) -ForegroundColor Gray
        Write-Host ("    DisallowOnBattery={0} | StopOnBattery={1} | TimeLimit={2} | Restart={3}x/{4}" -f $s.DisallowStartIfOnBatteries, $s.StopIfGoingOnBatteries, $s.ExecutionTimeLimit, $s.RestartCount, $s.RestartInterval) -ForegroundColor DarkCyan
    } else {
        Write-Host "  $t | 已移除/不存在" -ForegroundColor DarkGray
    }
}

Write-Host ""
Write-Host "完成！已仅保留 1 条最高级 SYSTEM 开机任务（开机控风 + 登录后自动免 UAC 拉起静默托盘）。" -ForegroundColor Green
if (-not $NoPause) { Read-Host "按回车键退出" }
