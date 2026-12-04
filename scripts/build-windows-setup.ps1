# Build and smoke-test the exact installer that the release workflow publishes.
param([Parameter(Mandatory = $true)][ValidatePattern('^v?[0-9]+\.[0-9]+\.[0-9]+$')][string]$Version, [switch]$SmokeTest)
$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot
$out = Join-Path $root 'dist'
$stage = Join-Path ([IO.Path]::GetTempPath()) ('breebly-setup-' + [guid]::NewGuid())
New-Item -ItemType Directory -Path $stage | Out-Null
New-Item -ItemType Directory -Force -Path $out | Out-Null
try {
    Push-Location $root
    try {
        go build -ldflags "-s -w -X main.version=$Version" -o "$stage/breebly-companion.exe" ./host/cmd/breebly-companion
        if ($LASTEXITCODE -ne 0) { throw 'Companion build failed' }
    } finally { Pop-Location }
    foreach ($browser in 'Chrome','Firefox') {
        $dir = Join-Path $stage $browser
        Copy-Item "$root/extension" $dir -Recurse
        Copy-Item "$dir/manifest_$($browser.ToLower()).json" "$dir/manifest.json"
        Remove-Item "$dir/manifest_chrome.json", "$dir/manifest_firefox.json"
        $manifest = Get-Content "$dir/manifest.json" -Raw | ConvertFrom-Json
        if ($manifest.version -ne $Version.TrimStart('v')) { throw 'Tag and extension version differ' }
    }
    $iscc = Join-Path ${env:ProgramFiles(x86)} 'Inno Setup 6/ISCC.exe'
    if (!(Test-Path $iscc)) { $iscc = (Get-Command ISCC.exe -ErrorAction Stop).Source }
    & $iscc "/DReleaseVersion=$($Version.TrimStart('v'))" "/DPayload=$stage" "/DOutputPath=$out" "$root/packaging/windows/setup.iss"
    if ($LASTEXITCODE -ne 0) { throw 'Installer compilation failed' }
    if ($SmokeTest) {
        # Run only on a disposable Windows user: this exercises real per-user registration.
        $app = Join-Path $stage 'Test Install'
        $exe = Join-Path $out 'Breebly-Setup-Windows-x64.exe'
        foreach ($iteration in 1..2) {
            $run = Start-Process $exe -ArgumentList "/VERYSILENT /SUPPRESSMSGBOXES /NORESTART /DIR=`"$app`"" -PassThru -Wait
            if ($run.ExitCode -ne 0) { throw "Install attempt $iteration failed: $($run.ExitCode)" }
            & "$app/breebly-companion.exe" --diagnostic
            if ($LASTEXITCODE -ne 0) { throw 'Installed companion diagnostics failed' }
            foreach ($browser in 'Chrome','Firefox') {
                $manifest = Get-Content "$app/$browser/manifest.json" -Raw | ConvertFrom-Json
                foreach ($icon in $manifest.action.default_icon.PSObject.Properties) {
                    if (!(Test-Path "$app/$browser/$($icon.Value)")) { throw "Missing toolbar icon: $($icon.Value)" }
                }
            }
        }
        $run = Start-Process "$app/unins000.exe" -ArgumentList '/VERYSILENT /SUPPRESSMSGBOXES /NORESTART' -PassThru -Wait
        if ($run.ExitCode -ne 0 -or (Test-Path "$app/breebly-companion.exe")) { throw 'Uninstall failed' }
        if (Test-Path 'HKCU:/Software/Google/Chrome/NativeMessagingHosts/com.breebly.host') { throw 'Chrome registration was left behind' }
    }
} finally { Remove-Item $stage -Recurse -Force }
