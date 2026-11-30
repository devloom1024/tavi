@echo off
setlocal
if "%~1"=="build" goto :dispatch
if "%~1"=="build-all" goto :dispatch
if "%~1"=="test" goto :dispatch
if "%~1"=="clean" goto :dispatch
if "%~1"=="install" goto :dispatch
echo Usage: run.bat ^<build^|build-all^|test^|clean^|install^>
exit /b 1

:dispatch
call "%~dp0scripts\windows\%~1.bat" %2 %3 %4 %5
exit /b %errorlevel%
