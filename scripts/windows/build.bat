@echo off
setlocal

set "PROJECT_DIR=%~dp0..\.."
cd /d "%PROJECT_DIR%"

if "%VERSION%"=="" set "VERSION=dev"

echo Building tavi %VERSION% ...
if not exist bin mkdir bin
go build -ldflags "-s -w -X main.version=%VERSION%" -o bin\tavi.exe .
if errorlevel 1 exit /b %errorlevel%
echo Done: bin\tavi.exe
