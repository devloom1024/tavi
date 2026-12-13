@echo off
setlocal EnableExtensions

set "SCRIPT_URL=%TAVI_INSTALL_PS1_URL%"
if not defined SCRIPT_URL (
    set "SCRIPT_URL=https://raw.githubusercontent.com/devloom1024/tavi/main/install.ps1"
)

where pwsh >nul 2>&1
if %ERRORLEVEL%==0 (
    set "PS_EXE=pwsh"
) else (
    where powershell >nul 2>&1
    if %ERRORLEVEL%==0 (
        set "PS_EXE=powershell"
    ) else (
        echo Error: PowerShell is required to run the Tavi Windows installer.
        exit /b 1
    )
)

"%PS_EXE%" -NoProfile -ExecutionPolicy Bypass -Command "$ErrorActionPreference='Stop'; try { [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12 } catch {}; $p = @{ Uri = $env:SCRIPT_URL }; if ($PSVersionTable.PSVersion.Major -lt 6) { $p['UseBasicParsing'] = $true }; (Invoke-WebRequest @p).Content | Invoke-Expression"
exit /b %ERRORLEVEL%
