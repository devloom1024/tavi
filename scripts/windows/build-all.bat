@echo off
setlocal
set "PROJECT_DIR=%~dp0..\.."
cd /d "%PROJECT_DIR%"
if "%VERSION%"=="" set "VERSION=dev"
if not exist bin mkdir bin
for %%o in (windows linux darwin) do (
    for %%a in (amd64 arm64) do (
        call :build %%o %%a
        if errorlevel 1 exit /b 1
    )
)
echo Done: all platforms built
exit /b 0

:build
set "GOOS=%~1"
set "GOARCH=%~2"
set "OUTPUT=bin\tavi-%~1-%~2"
if "%~1"=="windows" set "OUTPUT=%OUTPUT%.exe"
set "CGO_ENABLED=0"
go build -trimpath -ldflags "-s -w -X main.version=%VERSION%" -o "%OUTPUT%" .
exit /b %errorlevel%
