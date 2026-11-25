param([switch]$Uninstall)
# Installs db-work for this user under %LOCALAPPDATA%\db-work: release-<guid>\db-work.exe, with
# bin\db-work.cmd and a Git Bash launcher. Upgrades in place over 2.x and keeps %USERPROFILE%\.db-work.
$ErrorActionPreference = 'Stop'
$root = Join-Path $env:LOCALAPPDATA 'db-work'
$bin = Join-Path $root 'bin'
$shim = Join-Path $bin 'db-work.cmd'
$startup = Join-Path ([Environment]::GetFolderPath('Startup')) 'db-work.lnk'
$envKey = [Microsoft.Win32.Registry]::CurrentUser.CreateSubKey('Environment')
$userPath = $envKey.GetValue('Path','',[Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
$pathKind = if ($envKey.GetValueNames() -contains 'Path') { $envKey.GetValueKind('Path') } else { [Microsoft.Win32.RegistryValueKind]::ExpandString }
$entries = @($userPath -split ';' | Where-Object { $_ -and $_ -ne $bin })
function Set-UserPath([string]$value) {
  $envKey.SetValue('Path', $value, $pathKind)
  if (-not ('DbWork.EnvironmentUpdate' -as [type])) { Add-Type -Namespace DbWork -Name EnvironmentUpdate -MemberDefinition '[System.Runtime.InteropServices.DllImport("user32.dll", CharSet=System.Runtime.InteropServices.CharSet.Unicode)] public static extern IntPtr SendMessageTimeout(IntPtr h, uint msg, UIntPtr w, string l, uint flags, uint ms, out UIntPtr result);' }
  $result = [UIntPtr]::Zero
  [void][DbWork.EnvironmentUpdate]::SendMessageTimeout([IntPtr]0xffff,0x1a,[UIntPtr]::Zero,'Environment',2,1000,[ref]$result)
}
# Stops the running service through the installed version's own launcher and waits for it to exit.
function Stop-InstalledService {
  if (Test-Path $shim) {
    $reply = & $shim stop --json | ConvertFrom-Json
    if ($LASTEXITCODE -or !$reply.ok) { throw 'Unable to stop installed service' }
    if ($reply.rows[0].pid) {
      $service = Get-Process -Id $reply.rows[0].pid -ErrorAction SilentlyContinue
      if ($service -and !$service.WaitForExit(15000)) { throw 'Service is still stopping. Retry installation.' }
    }
  }
}
if ($Uninstall) {
  Stop-InstalledService
  Remove-Item $startup -Force -ErrorAction SilentlyContinue
  if (Test-Path $root) { Remove-Item $root -Recurse -Force }
  Set-UserPath ($entries -join ';')
  return
}
if ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString() -ne 'X64') { throw 'Requires Windows x64' }
$release = Join-Path $root ('release-' + [Guid]::NewGuid())
New-Item -ItemType Directory -Force $bin,$release | Out-Null
$exe = Join-Path $release 'db-work.exe'
Copy-Item (Join-Path $PSScriptRoot 'db-work.exe') $exe
$version = & $exe version
if ($LASTEXITCODE) { throw 'db-work.exe failed to run' }
Stop-InstalledService
# Relative launchers, so profile paths with non-ASCII characters need no batch-file encoding.
$rel = Split-Path $release -Leaf
[IO.File]::WriteAllText("$shim.tmp", "@echo off`r`n`"%~dp0..\$rel\db-work.exe`" %*`r`n", [Text.Encoding]::ASCII)
Move-Item "$shim.tmp" $shim -Force
# Extensionless launcher so plain `db-work` works in Git Bash, which does not run .cmd files by bare name.
[IO.File]::WriteAllText("$bin\db-work.tmp", "#!/bin/sh`nbase=`$(dirname `"`$0`")`nexec `"`$base/../$rel/db-work.exe`" `"`$@`"`n", [Text.Encoding]::ASCII)
Move-Item "$bin\db-work.tmp" (Join-Path $bin 'db-work') -Force
# db-work starts with the first command and stops when idle, so remove the start-at-login shortcut older builds created.
Remove-Item $startup -Force -ErrorAction SilentlyContinue
Set-UserPath ((@($bin) + $entries) -join ';')
$status = & $shim status --json | ConvertFrom-Json
if ($LASTEXITCODE -or !$status.ok) { throw 'Unable to start db-work' }
# Remove earlier releases; only the one the launcher now points to is kept.
Get-ChildItem $root -Directory -Filter 'release-*' | Where-Object { $_.FullName -ne $release -and $_.Name -match '^release-[a-f0-9-]{36}$' } | Remove-Item -Recurse -Force -ErrorAction SilentlyContinue
$found = (Get-Command db-work -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1).Source
Write-Host ''
Write-Host "Installed db-work $version at $shim"
Write-Host "Service running at $($status.rows[0].url)"
Write-Host ''
Write-Host 'New terminals have db-work on PATH. To use it in this terminal, first paste the line for your shell:'
Write-Host "  PowerShell:  `$env:Path = `"$bin;`$env:Path`""
Write-Host "  cmd:         set `"PATH=$bin;%PATH%`""
Write-Host '  Git Bash:    export PATH="$(cygpath -u "$LOCALAPPDATA")/db-work/bin:$PATH"'
if ($found -and (Split-Path $found) -ne $bin) { Write-Host "  (A different db-work comes first on PATH: $found. The line above puts $version first.)" }
Write-Host 'Then:'
Write-Host '  db-work version'
Write-Host "  db-work open            # add a connection, or click Import for a teammate's file"
Write-Host '  db-work doctor ALIAS    # check a connection'
Write-Host ''
Write-Host "Agents: run $shim by its full path in this session (in Git Bash: `"`$(cygpath -u `"`$LOCALAPPDATA`")/db-work/bin/db-work`"), then continue with AGENTS.md step 4."
