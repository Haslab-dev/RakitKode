$ErrorActionPreference = "Stop"

$Repo = "Haslab-dev/RakitKode"
$Version = if ($env:RAKIT_VERSION) { $env:RAKIT_VERSION } else { "latest" }
$InstallDir = if ($env:RAKIT_INSTALL_DIR) { $env:RAKIT_INSTALL_DIR } else { Join-Path $env:LOCALAPPDATA "RakitKode\bin" }

$Arch = switch ($env:PROCESSOR_ARCHITECTURE) {
    "ARM64" { "arm64" }
    "AMD64" { "amd64" }
    default {
        if ([Environment]::Is64BitOperatingSystem) { "amd64" } else { throw "Unsupported Windows architecture: $env:PROCESSOR_ARCHITECTURE" }
    }
}

$Asset = "rakit-windows-$Arch.exe"
$Url = if ($Version -eq "latest") {
    "https://github.com/$Repo/releases/latest/download/$Asset"
} else {
    "https://github.com/$Repo/releases/download/$Version/$Asset"
}

New-Item -ItemType Directory -Force -Path $InstallDir | Out-Null
$Dest = Join-Path $InstallDir "rakit.exe"

Write-Host "Downloading $Asset ($Version)..."
Invoke-WebRequest -Uri $Url -OutFile $Dest

$UserPath = [Environment]::GetEnvironmentVariable("Path", "User")
$PathParts = if ($UserPath) { $UserPath -split ";" } else { @() }
if ($PathParts -notcontains $InstallDir) {
    $NewPath = if ($UserPath) { "$UserPath;$InstallDir" } else { $InstallDir }
    [Environment]::SetEnvironmentVariable("Path", $NewPath, "User")
    $env:Path = "$env:Path;$InstallDir"
    Write-Host "Added $InstallDir to User PATH. Restart terminal if 'rakit' is not immediately recognized."
}

Write-Host "Installed rakit to $Dest"
& $Dest version
