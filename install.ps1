# Installs cachezip for this account, without administrator rights:
#   irm https://raw.githubusercontent.com/YashMahawa/cachezip/main/install.ps1 | iex
& {
  $ErrorActionPreference = 'Stop'
  $ProgressPreference = 'SilentlyContinue'
  $cpu = if ($env:PROCESSOR_ARCHITECTURE -eq 'ARM64' -or $env:PROCESSOR_ARCHITEW6432 -eq 'ARM64') { 'arm64' } else { 'x64' }
  $file = "cachezip-windows-$cpu.zip"
  $from = if ($env:CACHEZIP_FROM) { $env:CACHEZIP_FROM } else { 'https://github.com/YashMahawa/cachezip/releases/latest/download' }
  $bin = Join-Path $env:LOCALAPPDATA 'Programs\cachezip'
  $tmp = Join-Path ([IO.Path]::GetTempPath()) ([IO.Path]::GetRandomFileName())
  New-Item -ItemType Directory $tmp | Out-Null
  try {
    Invoke-WebRequest -UseBasicParsing "$from/$file" -OutFile "$tmp\$file"
    Invoke-WebRequest -UseBasicParsing "$from/checksums.txt" -OutFile "$tmp\checksums.txt"
    $line = Get-Content "$tmp\checksums.txt" | Where-Object { $_ -like "*$file" }
    if (-not $line -or ($line -split ' ')[0] -ne (Get-FileHash "$tmp\$file" -Algorithm SHA256).Hash) {
      throw 'cachezip: the download does not match its checksum; nothing was installed'
    }
    Expand-Archive "$tmp\$file" $tmp
    New-Item -ItemType Directory -Force $bin | Out-Null
    Copy-Item -Force "$tmp\cachezip.exe" $bin
  } finally {
    Remove-Item -Recurse -Force $tmp
  }
  $path = [Environment]::GetEnvironmentVariable('Path', 'User')
  if (($path -split ';') -notcontains $bin) {
    [Environment]::SetEnvironmentVariable('Path', (@($path, $bin) | Where-Object { $_ }) -join ';', 'User')
  }
  if (($env:Path -split ';') -notcontains $bin) { $env:Path += ";$bin" }
  Write-Host "Installed $(& "$bin\cachezip.exe" version) in $bin"
  Write-Host 'Start it with: cachezip'
}
