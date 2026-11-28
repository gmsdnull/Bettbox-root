param(
  [string]$Sdk = $env:ANDROID_HOME,
  [string]$Jdk = $env:JAVA_HOME,
  [string]$Output = (Join-Path $PSScriptRoot '..\..\dist\root\bettbox-root-probe.apk')
)
$ErrorActionPreference='Stop'
$bt=Join-Path $Sdk 'build-tools\36.0.0'
$jar=Join-Path $Sdk 'platforms\android-36\android.jar'
$env:JAVA_HOME=$Jdk
$env:PATH="$Jdk\bin;$env:PATH"
$tmpRoot = if ($env:PI_SCRATCH_DIR) { $env:PI_SCRATCH_DIR } else { [IO.Path]::GetTempPath() }
$tmp = Join-Path $tmpRoot ('bettbox-probe-' + [Guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Force "$tmp\classes","$tmp\dex",(Split-Path $Output) | Out-Null
function AssertExit { if($LASTEXITCODE -ne 0){throw "Android test build command failed ($LASTEXITCODE)"} }
try {
  & "$Jdk\bin\javac.exe" -source 8 -target 8 -encoding UTF-8 -classpath $jar -d "$tmp\classes" "$PSScriptRoot\Probe.java"; AssertExit
  $classFiles = @(Get-ChildItem "$tmp\classes" -Recurse -File -Filter '*.class' | ForEach-Object FullName)
  & "$bt\d8.bat" --min-api 24 --lib $jar --output "$tmp\dex" @classFiles; AssertExit
  & "$bt\aapt.exe" package -f -M "$PSScriptRoot\AndroidManifest.xml" -I $jar -F "$tmp\raw.apk"; AssertExit
  Push-Location "$tmp\dex"
  try { & "$bt\aapt.exe" add "$tmp\raw.apk" classes.dex; AssertExit } finally { Pop-Location }
  & "$bt\zipalign.exe" -f 4 "$tmp\raw.apk" "$tmp\aligned.apk"; AssertExit
  & "$Jdk\bin\keytool.exe" -genkeypair -keystore "$tmp\probe.jks" -storepass android -keypass android -keyalg RSA -keysize 2048 -validity 30 -alias probe -dname 'CN=Bettbox disposable probe'; AssertExit
  & "$bt\apksigner.bat" sign --ks "$tmp\probe.jks" --ks-pass pass:android --key-pass pass:android --out $Output "$tmp\aligned.apk"; AssertExit
  & "$bt\apksigner.bat" verify $Output; AssertExit
  Get-Item $Output
} finally { Remove-Item -LiteralPath $tmp -Recurse -Force }
