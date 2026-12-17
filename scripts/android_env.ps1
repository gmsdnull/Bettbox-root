<#
.SYNOPSIS
Loads the local Android build toolchain into the current PowerShell process.
.DESCRIPTION
Uses existing installations only. No packages, User/Machine environment variables,
or persistent Flutter settings are installed, removed, or changed.
#>
[CmdletBinding()]
param(
    [string]$FlutterSdk,
    [string]$AndroidSdk
)

& {
    param($SelectedFlutter, $SelectedAndroid)
    $ErrorActionPreference = 'Stop'
    $exe = if ($env:OS -eq 'Windows_NT') { '.exe' } else { '' }
    $flutterName = if ($env:OS -eq 'Windows_NT') { 'flutter.bat' } else { 'flutter' }

    function Get-UserEnvironment([string]$Name) {
        [Environment]::GetEnvironmentVariable($Name, 'User')
    }

    function Resolve-LocalDirectory([string]$Name, [string[]]$Candidates) {
        foreach ($candidate in $Candidates) {
            if ([string]::IsNullOrWhiteSpace($candidate)) { continue }
            if (Test-Path -LiteralPath $candidate -PathType Container) {
                return (Resolve-Path -LiteralPath $candidate).ProviderPath
            }
        }
        throw "$Name was not found. Configure its process/User environment variable or pass an explicit SDK path."
    }

    function Require-File([string]$Path) {
        if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) {
            throw "Required build tool is missing: $Path"
        }
    }

    $scoop = @($env:SCOOP, (Get-UserEnvironment 'SCOOP'), (Join-Path $HOME 'scoop')) |
        Where-Object { -not [string]::IsNullOrWhiteSpace($_) } | Select-Object -First 1
    $cargoHome = Resolve-LocalDirectory 'CARGO_HOME' @(
        $env:CARGO_HOME, (Get-UserEnvironment 'CARGO_HOME'), (Join-Path $scoop 'persist/rustup/.cargo')
    )
    $rustupHome = Resolve-LocalDirectory 'RUSTUP_HOME' @(
        $env:RUSTUP_HOME, (Get-UserEnvironment 'RUSTUP_HOME'), (Join-Path $scoop 'persist/rustup/.rustup')
    )
    $javaHome = Resolve-LocalDirectory 'JAVA_HOME' @(
        $env:JAVA_HOME, (Get-UserEnvironment 'JAVA_HOME'),
        (Join-Path $scoop 'apps/temurin21-jdk/current'), (Join-Path $scoop 'apps/openjdk21/current')
    )
    $androidCandidates = if ($SelectedAndroid) { @($SelectedAndroid) } else { @(
        $env:ANDROID_HOME, (Get-UserEnvironment 'ANDROID_HOME'),
        $env:ANDROID_SDK_ROOT, (Get-UserEnvironment 'ANDROID_SDK_ROOT'),
        (Join-Path $scoop 'apps/android-clt/current')
    ) }
    $androidHome = Resolve-LocalDirectory 'Android SDK' $androidCandidates
    $flutterCandidates = if ($SelectedFlutter) { @($SelectedFlutter) } else { @(
        $env:FLUTTER_ROOT, (Get-UserEnvironment 'FLUTTER_ROOT'), (Join-Path $scoop 'apps/flutter/current')
    ) }
    $flutterHome = Resolve-LocalDirectory 'Flutter SDK' $flutterCandidates
    $libclangPath = Resolve-LocalDirectory 'LIBCLANG_PATH' @(
        $env:LIBCLANG_PATH, (Get-UserEnvironment 'LIBCLANG_PATH'), (Join-Path $scoop 'apps/llvm/current/bin')
    )
    $cargoBin = Join-Path $cargoHome 'bin'
    $javaBin = Join-Path $javaHome 'bin'
    $flutterBin = Join-Path $flutterHome 'bin'
    $flutterCommand = Join-Path $flutterBin $flutterName

    # Validate before changing the current process, including partial SDK installs.
    Require-File (Join-Path $cargoBin "cargo$exe")
    Require-File (Join-Path $cargoBin "rustup$exe")
    Require-File (Join-Path $javaBin "java$exe")
    Require-File $flutterCommand
    Require-File (Join-Path $libclangPath 'libclang.dll')
    Require-File (Join-Path $androidHome 'ndk/28.2.13676358/source.properties')
    $ndkClang = @(Get-ChildItem -Path (Join-Path $androidHome "ndk/28.2.13676358/toolchains/llvm/prebuilt/*/bin/clang$exe") -File -ErrorAction SilentlyContinue)
    if ($ndkClang.Count -ne 1) {
        throw "Expected one installed NDK clang$exe under $androidHome/ndk/28.2.13676358/toolchains/llvm/prebuilt."
    }
    Require-File (Join-Path $androidHome 'build-tools/36.0.0/source.properties')
    Require-File (Join-Path $androidHome "build-tools/36.0.0/aapt2$exe")

    $env:CARGO_HOME = $cargoHome
    $env:RUSTUP_HOME = $rustupHome
    $env:JAVA_HOME = $javaHome
    $env:ANDROID_HOME = $androidHome
    $env:ANDROID_SDK_ROOT = $androidHome
    $env:FLUTTER_ROOT = $flutterHome
    $env:LIBCLANG_PATH = $libclangPath
    $pathEntries = @()
    foreach ($entry in (@($cargoBin, $javaBin, $flutterBin, $libclangPath) + $env:PATH.Split([IO.Path]::PathSeparator))) {
        if (-not [string]::IsNullOrWhiteSpace($entry) -and $pathEntries -notcontains $entry) {
            $pathEntries += $entry
        }
    }
    $env:PATH = $pathEntries -join [IO.Path]::PathSeparator

    # Flutter's saved android-sdk can take precedence over ANDROID_HOME. Read it
    # only: selecting another SDK here must not change the user's global config.
    $previousExitCode = $global:LASTEXITCODE
    try {
        $settings = & $flutterCommand config --list 2>&1
        if ($LASTEXITCODE -ne 0) {
            Write-Warning 'Could not read Flutter config --list; check its persistent android-sdk setting before building.'
        } else {
            $sdkLine = $settings | ForEach-Object { "$_" } |
                Where-Object { $_ -match '^\s*android-sdk:\s*(.+?)\s*$' } | Select-Object -First 1
            if ($sdkLine -and $sdkLine -match '^\s*android-sdk:\s*(.+?)\s*$') {
                $configuredSdk = $Matches[1]
                if ($configuredSdk -ne '(Not set)') {
                    $configuredPath = [IO.Path]::GetFullPath($configuredSdk).TrimEnd('\', '/')
                    $selectedPath = [IO.Path]::GetFullPath($androidHome).TrimEnd('\', '/')
                    if ($configuredPath -ne $selectedPath) {
                        Write-Warning "Flutter's persistent android-sdk is '$configuredSdk', but ANDROID_HOME is '$androidHome'. Flutter may use the saved SDK instead. Choose a matching -AndroidSdk, or explicitly configure Flutter yourself if intended. No persistent setting was changed."
                    }
                }
            }
        }
    } catch {
        Write-Warning "Could not inspect Flutter's Android SDK setting: $($_.Exception.Message)"
    } finally {
        $global:LASTEXITCODE = $previousExitCode
    }

    Write-Host "CARGO_HOME=$cargoHome"
    Write-Host "RUSTUP_HOME=$rustupHome"
    Write-Host "JAVA_HOME=$javaHome"
    Write-Host "ANDROID_HOME=$androidHome (NDK 28.2.13676358, Build Tools 36.0.0 checked)"
    Write-Host "FLUTTER_ROOT=$flutterHome"
    Write-Host "LIBCLANG_PATH=$libclangPath"
} $FlutterSdk $AndroidSdk
