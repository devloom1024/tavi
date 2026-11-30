@echo off
setlocal DisableDelayedExpansion

set "PROJECT_DIR=%~dp0..\.."
cd /d "%PROJECT_DIR%"

if exist .env (
    for /f "usebackq eol=# tokens=1,* delims==" %%a in (".env") do (
        if /i "%%a"=="INSTALL_DIR" set "INSTALL_DIR=%%~b"
    )
)

if not defined INSTALL_DIR (
    if not defined LOCALAPPDATA (
        echo LOCALAPPDATA is unavailable. Set INSTALL_DIR to select an installation directory.
        exit /b 1
    )
    set "INSTALL_DIR=%LOCALAPPDATA%\Tavi\bin"
)
for %%i in ("%INSTALL_DIR%") do set "INSTALL_DIR=%%~fi"

call "%~dp0build.bat"
if errorlevel 1 exit /b %errorlevel%

if not exist "%INSTALL_DIR%\." mkdir "%INSTALL_DIR%"
if not exist "%INSTALL_DIR%\." (
    echo Could not create installation directory "%INSTALL_DIR%"
    exit /b 1
)

copy /y bin\tavi.exe "%INSTALL_DIR%\"
if errorlevel 1 exit /b %errorlevel%
echo Installed "%INSTALL_DIR%\tavi.exe"

for /f "delims=" %%i in ('where.exe tavi.exe 2^>nul') do (
    if /i "%%~fi"=="%INSTALL_DIR%\tavi.exe" exit /b 0
    goto :path_help
)
:path_help
echo Put "%INSTALL_DIR%" first in your user PATH to run this copy as tavi.
exit /b 0
