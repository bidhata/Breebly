@echo off
setlocal
cd /d "%~dp0"

echo ==================================================================
echo  Breebly - Automated Windows Host Test Suite
echo ==================================================================
echo.

if exist "dist\test-suite-windows.exe" (
    echo Running compiled test runner: dist\test-suite-windows.exe
    "dist\test-suite-windows.exe"
    goto finish
)

if exist "test-suite-windows.exe" (
    echo Running compiled test runner: test-suite-windows.exe
    "test-suite-windows.exe"
    goto finish
)

echo test-suite-windows.exe was not found next to this file or in dist\.
echo Download it from the Breebly release page, or build it with: make build-all

:finish
echo.
pause
