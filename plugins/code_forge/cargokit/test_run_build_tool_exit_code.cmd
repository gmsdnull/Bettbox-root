@echo off
setlocal EnableExtensions EnableDelayedExpansion

if not defined FLUTTER_ROOT (
    echo FAIL: Set FLUTTER_ROOT to the Flutter SDK used by this project. 1>&2
    exit /b 2
)

if not exist "%FLUTTER_ROOT%\bin\cache\dart-sdk\bin\dart.exe" (
    echo FAIL: Dart executable not found under FLUTTER_ROOT. 1>&2
    exit /b 2
)

set "CARGOKIT_TOOL_TEMP_DIR=%TEMP%\bettbox-cargokit-exit-code-test"
call "%~dp0run_build_tool.cmd" --help >nul 2>&1
if !ERRORLEVEL! neq 0 (
    echo FAIL: Cargokit runner could not run the help command successfully.
    exit /b 1
)

call "%~dp0run_build_tool.cmd" __cargokit_exit_code_probe__ >nul 2>&1
set "RUNNER_EXIT_CODE=!ERRORLEVEL!"

if not "!RUNNER_EXIT_CODE!"=="1" (
    echo FAIL: expected Cargokit runner exit code 1 for an invalid command, got !RUNNER_EXIT_CODE!.
    exit /b 1
)

echo PASS: Cargokit runner returned 0 for help and propagated failure exit code 1.
exit /b 0
