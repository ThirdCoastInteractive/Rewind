@echo off
setlocal
title Rewind Setup
if not exist "%~dp0scripts\start-rewind.ps1" (
    echo Extract the entire Rewind ZIP first, then open Start Rewind from the extracted folder.
    pause
    exit /b 1
)
powershell.exe -NoProfile -ExecutionPolicy Bypass -File "%~dp0scripts\start-rewind.ps1"
set "rewind_exit=%errorlevel%"
echo.
pause
exit /b %rewind_exit%
