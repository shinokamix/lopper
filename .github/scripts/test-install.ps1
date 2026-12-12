$ErrorActionPreference = 'Stop'
$running = @()
try {
	$script = Get-Content -Raw install.ps1
	$name = "bin[$($PSVersionTable.PSEdition)]"
	$dir = Join-Path $env:RUNNER_TEMP $name
	$other = Join-Path $env:RUNNER_TEMP "other-$($PSVersionTable.PSEdition)"
	New-Item -ItemType Directory -Force $other | Out-Null
	Set-Content "$other\lopper.cmd" '@echo off'
	$fresh = "$other;$env:Path"
	Push-Location $env:RUNNER_TEMP
	$env:LOPPER_INSTALL_DIR = ".\$name"
	try {
		$env:LOPPER_VERSION = '0.1.0-rc.1'
		$env:Path = $fresh
		$script | Invoke-Expression
		$version = & "$dir\lopper.exe" --version
		if ($LASTEXITCODE -or $version -notlike '* 0.1.0-rc.1 *') { throw "LOPPER_VERSION=0.1.0-rc.1 installed $version" }
		$env:LOPPER_VERSION = $null
		$latest = curl.exe -fsSI -o NUL -w '%{redirect_url}' https://github.com/shinokamix/lopper/releases/latest
		if ($LASTEXITCODE -or $latest -notmatch '/tag/v([^/]+)$') { throw "cannot resolve latest release: $latest" }
		$expected = $Matches[1]

		foreach ($i in 1..2) {
			[IO.File]::Copy($env:ComSpec, "$dir\lopper.exe", $true)
			$start = New-Object Diagnostics.ProcessStartInfo "$dir\lopper.exe", '/d /q'
			$start.UseShellExecute = $false
			$start.CreateNoWindow = $true
			$start.RedirectStandardInput = $true
			$running += [Diagnostics.Process]::Start($start)
			$env:Path = $fresh
			$warnings = $script | Invoke-Expression 3>&1
			if ($running.HasExited -contains $true) { throw 'a running executable exited during replacement' }
			$version = & "$dir\lopper.exe" --version
			if ($LASTEXITCODE -or $version -notlike "* $expected *") { throw "expected latest release $expected, got $version" }
		}
	} finally {
		Pop-Location
	}

	if ("$warnings" -notlike "*$other\lopper.cmd comes first in your PATH*") {
		throw "no warning about $other\lopper.cmd, got: $warnings"
	}
	if (($env:Path -split ';') -notcontains $dir) { throw "an install already in PATH left this terminal without $dir" }
	$path = (Get-Item 'HKCU:\Environment').GetValue('Path', '', 'DoNotExpandEnvironmentNames') -split ';'
	if (@($path | Where-Object { $_ -eq $dir }).Count -ne 1 -or $path -contains ".\$name") {
		throw "PATH does not list $dir exactly once, as an absolute path: $path"
	}
	$left = Get-ChildItem -LiteralPath $dir -Force | Where-Object { $_.Name -notlike '.lopper-*.old' }
	if ("$($left.Name)" -ne 'lopper.exe') { throw "$dir holds more than lopper.exe and renamed ones: $($left.Name)" }
} finally {
	foreach ($process in $running) {
		$process.StandardInput.Close()
		$process.Dispose()
	}
}
