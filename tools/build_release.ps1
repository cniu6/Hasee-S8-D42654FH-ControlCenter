param(
    [string]$Version = "v2.3.1",
    [switch]$SkipTests,
    [switch]$PublishGitHub,
    [switch]$RestartApp
)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
Set-Location -LiteralPath $root

$pkgBase = "Hasee-S8-D42654FH-ControlCenter-$Version-windows-amd64"
$distDir = Join-Path $root 'dist'
$stageDir = Join-Path $distDir $pkgBase
$zipPath = Join-Path $distDir "$pkgBase.zip"
$sumsPath = Join-Path $distDir 'SHA256SUMS.txt'
$binDir = Join-Path $root 'bin'
$assetsSrc = Join-Path $root 'assets'
$binAssets = Join-Path $binDir 'assets'

Write-Host "=== Shenzhou S8 D42654FH ControlCenter 自动构建打包 ($Version) ===" -ForegroundColor Cyan

# 1. Refresh transparent OEM icon & Windows manifest/resource object
Write-Host "[1/6] 生成透明图标与资源对象 (genicon)..." -ForegroundColor Yellow
go run ./tools/genicon
if ($LASTEXITCODE -ne 0) { throw "genicon 失败 (exit=$LASTEXITCODE)" }

# 2. Run Go unit tests
if (-not $SkipTests) {
    Write-Host "[2/6] 运行全量单元测试 (CGO_ENABLED=0 go test ./...)..." -ForegroundColor Yellow
    $env:CGO_ENABLED = '0'
    go test ./...
    if ($LASTEXITCODE -ne 0) { throw "go test 失败 (exit=$LASTEXITCODE)" }
} else {
    Write-Host "[2/6] 已跳过单元测试 (-SkipTests)" -ForegroundColor DarkGray
}

# 3. Clean stale locked backups & safely move running exe outside bin/
Write-Host "[3/6] 编译 shenzhou-fan.exe 与 probe.exe..." -ForegroundColor Yellow
Get-ChildItem -LiteralPath $root -Filter '.running_old*.tmp' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
$mainExe = Join-Path $binDir 'shenzhou-fan.exe'
if (Test-Path -LiteralPath $mainExe) {
    try {
        Remove-Item -LiteralPath $mainExe -Force -ErrorAction Stop
    } catch {
        $bak = Join-Path $root (".running_old_{0}.tmp" -f (Get-Date -Format 'yyyyMMdd_HHmmss'))
        Move-Item -LiteralPath $mainExe -Destination $bak -Force
        Write-Host "  运行中旧程序已移出 bin/: $bak" -ForegroundColor DarkGray
    }
}

$env:CGO_ENABLED = '0'
go build -trimpath -ldflags "-s -w -H windowsgui" -o $mainExe .\cmd\shenzhou-fan
if ($LASTEXITCODE -ne 0) { throw "编译 shenzhou-fan.exe 失败 (exit=$LASTEXITCODE)" }

$probeExe = Join-Path $binDir 'probe.exe'
go build -trimpath -ldflags "-s -w" -o $probeExe .\cmd\probe
if ($LASTEXITCODE -ne 0) { throw "编译 probe.exe 失败 (exit=$LASTEXITCODE)" }

# 4. Sync runtime assets into bin/assets/ safely (without removing a locked cwd directory)
Write-Host "[4/6] 同步运行时资源 assets -> bin/assets..." -ForegroundColor Yellow
New-Item -ItemType Directory -Path $binAssets -Force | Out-Null
Get-ChildItem -LiteralPath $assetsSrc -Recurse -File | ForEach-Object {
    $file = $_
    $rel = $file.FullName.Substring($assetsSrc.Length).TrimStart('\', '/')
    $dst = Join-Path $binAssets $rel
    $dstDir = Split-Path $dst -Parent
    if (-not (Test-Path -LiteralPath $dstDir)) {
        New-Item -ItemType Directory -Path $dstDir -Force | Out-Null
    }
    try {
        Copy-Item -LiteralPath $file.FullName -Destination $dst -Force -ErrorAction Stop
    } catch {
        $bak = Join-Path $root (".running_old_asset_{0}_{1}.tmp" -f (Get-Date -Format 'yyyyMMdd_HHmmss_fff'), $file.Name)
        Move-Item -LiteralPath $dst -Destination $bak -Force
        Copy-Item -LiteralPath $file.FullName -Destination $dst -Force
        Write-Host "  运行中旧资源已移出 bin/assets/: $bak" -ForegroundColor DarkGray
    }
}

# 5. Clean old dist artifacts, stage portable package, zip, remove temp stage dir, and write SHA-256
Write-Host "[5/6] 清理旧打包产物并生成便携发布包与 SHA256SUMS.txt..." -ForegroundColor Yellow
New-Item -ItemType Directory -Path $distDir -Force | Out-Null
Get-ChildItem -LiteralPath $distDir -Filter 'Hasee-S8-D42654FH-ControlCenter-*' -Force -ErrorAction SilentlyContinue | Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
New-Item -ItemType Directory -Path (Join-Path $stageDir 'bin') -Force | Out-Null
New-Item -ItemType Directory -Path (Join-Path $stageDir 'tools') -Force | Out-Null

Copy-Item -LiteralPath $mainExe -Destination (Join-Path $stageDir 'bin\shenzhou-fan.exe') -Force
Copy-Item -LiteralPath $probeExe -Destination (Join-Path $stageDir 'bin\probe.exe') -Force
Copy-Item -LiteralPath $assetsSrc -Destination (Join-Path $stageDir 'bin\assets') -Recurse -Force
Get-ChildItem -LiteralPath $binDir -Filter '*.bat' -File | Copy-Item -Destination (Join-Path $stageDir 'bin') -Force
Copy-Item -LiteralPath (Join-Path $root 'tools\switch_autostart.ps1') -Destination (Join-Path $stageDir 'tools\switch_autostart.ps1') -Force
Copy-Item -LiteralPath (Join-Path $root 'uninstall.ps1') -Destination (Join-Path $stageDir 'uninstall.ps1') -Force
Copy-Item -LiteralPath (Join-Path $root 'README.md') -Destination (Join-Path $stageDir 'README.md') -Force
Copy-Item -LiteralPath (Join-Path $root 'LICENSE') -Destination (Join-Path $stageDir 'LICENSE') -Force

Compress-Archive -Path $stageDir -DestinationPath $zipPath -CompressionLevel Optimal -Force
Remove-Item -LiteralPath $stageDir -Recurse -Force -ErrorAction SilentlyContinue
$hash = (Get-FileHash -LiteralPath $zipPath -Algorithm SHA256).Hash.ToLowerInvariant()
$zipName = Split-Path $zipPath -Leaf
"$hash  $zipName" | Set-Content -LiteralPath $sumsPath -Encoding ascii
Write-Host "  已生成: $zipPath" -ForegroundColor Green
Write-Host "  SHA256: $hash" -ForegroundColor Gray

# 6. Optional local app restart (detached via explorer.exe to escape terminal/runner Job Objects) and GitHub Release publish
if ($RestartApp) {
    Write-Host "[重启] 优雅退出旧实例并通过 Explorer 独立拉起本地控制台..." -ForegroundColor Yellow
    if (Test-Path -LiteralPath $mainExe) {
        & $mainExe --shutdown *> $null
        Start-Sleep -Milliseconds 1500
    }
    Get-ChildItem -LiteralPath $root -Filter '.running_old*.tmp' -ErrorAction SilentlyContinue | Remove-Item -Force -ErrorAction SilentlyContinue
    Start-Process -FilePath 'explorer.exe' -ArgumentList ('"' + $mainExe + '"')
    Start-Sleep -Seconds 2
}

if ($PublishGitHub) {
    Write-Host "[6/6] 推送标签并发布 GitHub Release $Version ..." -ForegroundColor Yellow
    gh auth status *> $null
    if ($LASTEXITCODE -ne 0) { throw "gh 未登录，请先运行 gh auth login" }

    git tag -f $Version
    if ($LASTEXITCODE -ne 0) { throw "git tag 失败" }
    git push origin $Version --force
    if ($LASTEXITCODE -ne 0) { throw "git push tag 失败" }

    $notes = @"
## 神舟战神 S8 D42654FH 原生控制台 $Version

适配机型：**Hasee QNLXS / 广达 NLXB (`DANLXBMB8C0`) / BIOS `SQ111` / EC `IT5570E (P006B0)`**

### 主要特性
- 纯 Go (`CGO_ENABLED=0`) + MyGo GPU 原生桌面端，零 Rust / 零 Electron / 零未签名驱动
- EC 闭环风扇曲线（3–12 节点可拖拽，默认 8 节点）+ 目标温度 PI + 手动定速 + **可调强冷保底（60%–100%，低温静音闭环、高温曲线更高时自动取最高直至 `EC[0xC3].b0 FANM` 满转）**
- **超低后台 I/O**：纯 Win32 内核事件看门狗（零心跳文件）、`GmwmiCli.exe serve` 常驻管道（消除每秒拉起子进程）、内存优先日志（`512 KB × 1` 强上限 + 纯内存 0 写盘开关）、PawnIO 总线等待退避
- **v2.3.1 修正**：强冷 `<100%` 改为与温度曲线取最高（`max(curve, boostCap)`），高温下绝不压低散热，曲线到达 100% 且启用高挡位联动强冷时自动切入硬件 `FANM=1` 满转；打包脚本自动清理旧 `dist/` 产物并通过 Explorer 独立拉起重启
- 独显直连 / 混合 / 纯核显 MUX 一键切换、CPU Intel RAPL ``PL1/PL2/Tau`` 读写、RTX 4060 功耗墙与锁频
- **CPU 实时限频原因检测**（IntelMSR `0x19C/0x1B1/0x1A2/0x198` 只读）+ 适配器/电池充放电功率 + **免拔电重刷 EC 功耗表**
- **单任务最高级 `SYSTEM` 开机自启**（大带小：锁屏前控风，登录后自动免 UAC 拉起静默托盘并移交）
- 8 项只读全面硬件体检、256 字节 EC 快照解码、看门狗防崩溃释放与自动重启、全周期内存回收

### 校验与使用
下载 ``$zipName`` 解压后运行 ``bin\shenzhou-fan.exe``（需管理员权限启用 PawnIO EC / IntelMSR）；SHA-256 见 ``SHA256SUMS.txt``。
"@

    $prevEAP = $ErrorActionPreference
    $ErrorActionPreference = 'Continue'
    $null = & gh release view $Version 2>&1
    $exists = ($LASTEXITCODE -eq 0)
    $ErrorActionPreference = $prevEAP
    if ($exists) {
        gh release upload $Version $zipPath $sumsPath --clobber
        if ($LASTEXITCODE -ne 0) { throw "gh release upload 失败" }
    } else {
        gh release create $Version $zipPath $sumsPath --title "神舟战神 S8 D42654FH 控制台 $Version" --notes $notes
        if ($LASTEXITCODE -ne 0) { throw "gh release create 失败" }
    }
    Write-Host "GitHub Release $Version 发布完成！" -ForegroundColor Green
} else {
    Write-Host "[6/6] 本地打包完成（如需发布 Release，请添加 -PublishGitHub）" -ForegroundColor Green
}
