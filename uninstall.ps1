param(
    [switch]$RemoveData,
    [switch]$RestoreOEM
)

$ErrorActionPreference = 'Continue'

# Auto-elevate if not Administrator so HIGHEST / SYSTEM tasks can be removed.
$id = [Security.Principal.WindowsIdentity]::GetCurrent()
$principal = New-Object Security.Principal.WindowsPrincipal($id)
if (-not $principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) {
    Write-Host "正在请求管理员权限以移除计划任务..." -ForegroundColor Yellow
    $argList = @('-NoProfile', '-ExecutionPolicy', 'Bypass', '-File', "`"$PSCommandPath`"")
    if ($RemoveData) { $argList += '-RemoveData' }
    if ($RestoreOEM) { $argList += '-RestoreOEM' }
    Start-Process -FilePath 'powershell.exe' -Verb RunAs -ArgumentList ($argList -join ' ')
    exit
}

$root = $PSScriptRoot
$exe = Join-Path $root 'bin\shenzhou-fan.exe'
$stateDir = Join-Path $env:LOCALAPPDATA 'ShenzhouFan'

Write-Host "=== 卸载 ShenzhouFan 控制台 ===" -ForegroundColor Cyan

# 1. Gracefully stop running instance (ensures EC 0x2C/0x2D released back to 0xFF).
if (Test-Path $exe) {
    Write-Host "[1/4] 发送优雅退出信号 (--shutdown)..."
    & $exe --shutdown 2>$null
    Start-Sleep -Seconds 2
}

$leftover = Get-Process -Name 'shenzhou-fan' -ErrorAction SilentlyContinue | Where-Object {
    try { $_.Path -eq $exe } catch { $true }
}
if ($leftover) {
    Write-Host "[1/4] 仍有残留进程，强制结束..." -ForegroundColor Yellow
    $leftover | Stop-Process -Force -ErrorAction SilentlyContinue
    Write-Host "提示：因强制结束进程，若之前启用了 PawnIO EC 写入，请重启电脑或运行看门狗自动恢复 BIOS 默认风扇曲线。" -ForegroundColor Yellow
} else {
    Write-Host "[1/4] 主程序已退出。" -ForegroundColor Green
}

# 2. Remove SYSTEM boot task (and any legacy logon task).
Write-Host "[2/4] 移除计划任务（SYSTEM 单任务及旧登录残留）..."
foreach ($tn in @('ShenzhouFanControl_Boot', 'ShenzhouFanControl')) {
    schtasks.exe /Query /TN $tn *> $null
    if ($LASTEXITCODE -eq 0) {
        schtasks.exe /Delete /TN $tn /F
        Write-Host "  已删除任务: $tn" -ForegroundColor Green
    } else {
        Write-Host "  未找到任务: $tn (跳过)"
    }
}

# 3. Clean stale heartbeat files.
Write-Host "[3/4] 清理临时心跳文件..."
if (Test-Path $stateDir) {
    Get-ChildItem -LiteralPath $stateDir -Filter 'heartbeat-*.txt' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
}

# 4. Optional config & logs removal.
if ($RemoveData) {
    if (Test-Path $stateDir) {
        Remove-Item -LiteralPath $stateDir -Recurse -Force -ErrorAction SilentlyContinue
        Write-Host "[4/4] 已删除配置与日志目录: $stateDir" -ForegroundColor Green
    }
} else {
    Write-Host "[4/4] 已保留配置与日志: $stateDir (如需一并删除请加参数 -RemoveData)"
}

Write-Host ""
if ($RestoreOEM) {
    Write-Host "[可选] 正在恢复原厂计划任务 \ControlCenter\ControlCenter ..." -ForegroundColor Yellow
    schtasks.exe /Change /TN '\ControlCenter\ControlCenter' /ENABLE
} else {
    Write-Host "提示：如需恢复原厂控制台自启动，可加参数 -RestoreOEM 运行本脚本，或手动启用 \ControlCenter\ControlCenter。" -ForegroundColor Gray
}
Write-Host "注意：本脚本不会卸载 PawnIO 驱动（它可能被 FanControl 等其他软件共用）。" -ForegroundColor Gray
Write-Host "卸载清理完成！程序目录 $root 可自行删除。" -ForegroundColor Cyan
Read-Host "按回车键退出"
