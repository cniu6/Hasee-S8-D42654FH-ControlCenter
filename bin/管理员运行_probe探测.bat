@echo off
setlocal
net session >nul 2>&1
if %errorlevel% neq 0 (
    powershell -NoProfile -Command "Start-Process -FilePath '%~f0' -Verb RunAs"
    exit /b
)
chcp 65001 >nul
cd /d "%~dp0"
echo === SQ111 Read-Only Probe (Admin / PawnIO EC) ===
echo.
"%~dp0probe.exe"
echo.
pause
