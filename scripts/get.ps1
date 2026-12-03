# Installs ahto for this user on Windows from a release. The Windows twin of scripts/get.sh:
#
#   irm https://github.com/inorbithr/ahto/releases/latest/download/get.ps1 -OutFile get.ps1; .\get.ps1
#   .\scripts\get.ps1 -DryRun                      say every step, change nothing
#   .\scripts\get.ps1 -Version v0.1.0 -Setup       that release, and register it with the coding agents
#   .\scripts\get.ps1 -From dist                   the release `scripts/build.sh` wrote to dist\
#
# The release is ahto-windows-amd64.zip, holding ahto-windows-amd64\ahto.exe, with SHA256SUMS
# beside it (.github/workflows/release.yml). The zip is checked against SHA256SUMS before it
# is opened; a release without the sum is refused. It needs Windows PowerShell 5.1 or newer
# and nothing else, and never asks for administrator rights: ahto.exe goes into
# %LOCALAPPDATA%\ahto\bin, which is added to the user's PATH (-NoPath skips that).
#
# Parameters (each also has an environment variable):
#   -Version <v>    a release, such as v0.1.0; default the newest (AHTO_VERSION)
#   -From <url|dir> where the release is, instead of GitHub (AHTO_DOWNLOAD_URL)
#   -BinDir <dir>   where ahto.exe goes (AHTO_BIN_DIR)
#   -Setup          run `ahto setup`, which registers the gateway with the coding agents found
#   -McpUrl <url>   the gateway's MCP address, default http://127.0.0.1:8080/mcp (AHTO_MCP_URL)
#   -NoDoctor       skip `ahto doctor` after the install
#   -NoPath         leave the user's PATH alone
#   -DryRun         print what would happen and change nothing (AHTO_DRY_RUN=1)
#
# A running ahto.exe cannot be overwritten but can be renamed, so the old file is moved
# aside (ahto.exe.old) and the new one moved in.
[CmdletBinding()]
param(
	[string]$Version = $env:AHTO_VERSION,
	[string]$From = $env:AHTO_DOWNLOAD_URL,
	[string]$BinDir = $env:AHTO_BIN_DIR,
	[switch]$Setup,
	[string]$McpUrl = $(if ($env:AHTO_MCP_URL) { $env:AHTO_MCP_URL } else { 'http://127.0.0.1:8080/mcp' }),
	[switch]$NoDoctor,
	[switch]$NoPath,
	[switch]$DryRun
)

# Everything runs inside Install-Ahto, called on the last line, so a download cut short runs nothing.
function Install-Ahto {
	$ErrorActionPreference = 'Stop'
	$dry = $DryRun.IsPresent -or ($env:AHTO_DRY_RUN -eq '1')
	try { [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12 } catch { }

	$arch = $env:PROCESSOR_ARCHITEW6432
	if (-not $arch) { $arch = $env:PROCESSOR_ARCHITECTURE }
	if ($arch -notin @('AMD64', 'ARM64')) {
		throw "$arch is not supported yet; ahto has a Windows release for amd64 (it also runs on ARM64 Windows)"
	}
	if ($arch -eq 'ARM64') { Write-Host 'note: ARM64 Windows runs the amd64 build through its emulation' }
	$name = 'ahto-windows-amd64.zip'

	if (-not $BinDir) { $BinDir = Join-Path $env:LOCALAPPDATA 'ahto\bin' }
	if (-not $From) {
		if ($Version) {
			if ($Version -notmatch '^v\d+\.\d+\.\d+$') { throw "-Version $Version is not a release version, such as v0.1.0" }
			$From = "https://github.com/inorbithr/ahto/releases/download/$Version"
		} else {
			$From = 'https://github.com/inorbithr/ahto/releases/latest/download'
		}
	}
	$From = $From.TrimEnd('/', '\')
	Write-Host "ahto: installing $name from $From into $BinDir"
	if ($dry) {
		Write-Host "would check $name against SHA256SUMS, unpack ahto.exe and put it at $BinDir\ahto.exe"
		return
	}

	$tmp = Join-Path ([IO.Path]::GetTempPath()) ("ahto-get-" + [Guid]::NewGuid().ToString('N'))
	New-Item -ItemType Directory -Path $tmp | Out-Null
	try {
		foreach ($f in @('SHA256SUMS', $name)) {
			$out = Join-Path $tmp $f
			if ($From -match '^https?://') {
				if ($From -notmatch '^https://') { throw "$From : a release is downloaded over https only" }
				$ProgressPreference = 'SilentlyContinue'
				Invoke-WebRequest -UseBasicParsing -Uri "$From/$f" -OutFile $out
			} else {
				$src = Join-Path $From $f
				if (-not (Test-Path -LiteralPath $src)) { throw "no such file: $src" }
				Copy-Item -LiteralPath $src -Destination $out
			}
		}

		# Verify before anything is opened.
		$want = $null
		foreach ($line in Get-Content -LiteralPath (Join-Path $tmp 'SHA256SUMS')) {
			$p = $line.Trim() -split '\s+'
			if ($p.Count -eq 2 -and $p[1].TrimStart('*') -eq $name -and $p[0].Length -eq 64) { $want = $p[0].ToLower() }
		}
		if (-not $want) { throw "SHA256SUMS has no line for $name" }
		$got = (Get-FileHash -Algorithm SHA256 -LiteralPath (Join-Path $tmp $name)).Hash.ToLower()
		if ($got -ne $want) { throw "$name does not match SHA256SUMS (got $got, want $want); nothing was installed" }
		Write-Host "ok: checked $name against SHA256SUMS"

		$unpacked = Join-Path $tmp 'unpacked'
		Expand-Archive -LiteralPath (Join-Path $tmp $name) -DestinationPath $unpacked
		$new = Join-Path $unpacked 'ahto-windows-amd64\ahto.exe'
		if (-not (Test-Path -LiteralPath $new)) { throw "$name does not hold ahto-windows-amd64\ahto.exe; nothing was installed" }

		New-Item -ItemType Directory -Force -Path $BinDir | Out-Null
		$exe = Join-Path $BinDir 'ahto.exe'
		$stage = Join-Path $BinDir '.ahto.exe.new'
		Copy-Item -LiteralPath $new -Destination $stage -Force
		$old = "$exe.old"
		if (Test-Path -LiteralPath $old) { Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue }
		if (Test-Path -LiteralPath $exe) { Move-Item -LiteralPath $exe -Destination $old -Force }
		Move-Item -LiteralPath $stage -Destination $exe -Force
		if (Test-Path -LiteralPath $old) { Remove-Item -LiteralPath $old -Force -ErrorAction SilentlyContinue }
		Write-Host "ok: installed $exe ($(& $exe --version))"
	} finally {
		Remove-Item -LiteralPath $tmp -Recurse -Force -ErrorAction SilentlyContinue
	}

	$onPath = ($env:Path -split ';') -contains $BinDir
	if (-not $onPath -and -not $NoPath) {
		$user = [Environment]::GetEnvironmentVariable('Path', 'User')
		if (-not (($user -split ';') -contains $BinDir)) {
			[Environment]::SetEnvironmentVariable('Path', ($user.TrimEnd(';') + ';' + $BinDir).TrimStart(';'), 'User')
			Write-Host "ok: added $BinDir to your PATH; open a new terminal to use ahto"
		}
		$env:Path = "$env:Path;$BinDir"
	} elseif (-not $onPath) {
		Write-Host "note: $BinDir is not on your PATH"
	}

	if (-not $NoDoctor) { & $exe doctor }
	if ($Setup) {
		& $exe setup --mcp-url $McpUrl
		if ($LASTEXITCODE -ne 0) { Write-Host 'note: ahto setup could not finish; it said why above, and you can run it again any time' }
	}
}

Install-Ahto
