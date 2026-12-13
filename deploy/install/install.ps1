# SPDX-License-Identifier: Apache-2.0
#
# Installs the Zentri CLI, zentri, and its short name zt, on Windows.
#
#   irm https://get.zentri.dev/install.ps1 | iex
#
# It downloads a release from GitHub Releases, checks the SSH signature on
# checksums.txt against the release key below, checks the archive against
# checksums.txt, and only then installs. Any failed check stops it before it
# writes to the install directory. ADR-0014 explains the choices. It also runs
# under PowerShell 7 on Linux and macOS, where install.sh is the usual route.
#
# Environment:
#   ZENTRI_VERSION       release tag to install, like v0.1.0 (default: the latest release)
#   ZENTRI_INSTALL_DIR   where zentri and zt go (default: %LOCALAPPDATA%\Programs\zentri,
#                        or ~/.local/bin off Windows)
#   ZENTRI_DOWNLOAD_URL  releases base URL (default: https://github.com/zentri-repo/zentri/releases)
#
# Needs Windows PowerShell 5.1 or PowerShell 7, and ssh-keygen from OpenSSH 8.1
# or later (Settings > System > Optional features > OpenSSH Client).

# The public half of the release signing key. The owner replaces this line
# after the key ceremony in docs/plan/DEPLOY.md; until then every install
# stops at the signature check. install.sh holds the same line.
$ReleaseKey = 'ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIPqjvo4q3YUSqupbJgV8P/fLsppak6Nab7ToUE6L+6D7 release@zentri.dev'

# Everything runs inside this function: `irm | iex` runs a script in the
# caller's session, so settings stay local and failures throw rather than exit.
function Install-Zentri {
    Set-StrictMode -Version 3.0
    $ErrorActionPreference = 'Stop'
    $ProgressPreference = 'SilentlyContinue'

    $signer = 'release@zentri.dev'
    $namespace = 'zentri-release'

    function Say([string]$Message) { Write-Host "zentri-install: $Message" }

    $onWindows = [Environment]::OSVersion.Platform -eq [PlatformID]::Win32NT
    if ($onWindows) {
        $os = 'windows'
    } elseif ([Runtime.InteropServices.RuntimeInformation]::IsOSPlatform([Runtime.InteropServices.OSPlatform]::OSX)) {
        $os = 'darwin'
    } else {
        $os = 'linux'
    }
    switch ([Runtime.InteropServices.RuntimeInformation]::OSArchitecture.ToString()) {
        'X64' { $arch = 'amd64' }
        'Arm64' {
            # No Windows arm64 build yet; Windows 11 on Arm runs the x64 one.
            if ($onWindows) { $arch = 'amd64' } else { $arch = 'arm64' }
        }
        default { throw "no Zentri build for $_; build from source: https://github.com/zentri-repo/zentri" }
    }

    $base = $env:ZENTRI_DOWNLOAD_URL
    if (-not $base) { $base = 'https://github.com/zentri-repo/zentri/releases' }
    $base = $base.TrimEnd('/')
    # Anything but HTTPS is refused, except a server on this machine, which
    # the installer tests use.
    if (-not ($base -match '^https://' -or $base -match '^http://(127\.0\.0\.1|localhost):')) {
        throw "ZENTRI_DOWNLOAD_URL must start with https://, got $base"
    }
    $version = $env:ZENTRI_VERSION
    if (-not $version) {
        $from = "$base/latest/download"
    } elseif ($version -cmatch '^v[0-9][A-Za-z0-9._-]*$') {
        $from = "$base/download/$version"
    } else {
        throw "ZENTRI_VERSION must look like v0.1.0, got $version"
    }
    $dir = $env:ZENTRI_INSTALL_DIR
    if (-not $dir) {
        if ($onWindows) { $dir = Join-Path $env:LOCALAPPDATA 'Programs\zentri' } else { $dir = Join-Path $HOME '.local/bin' }
    }

    if ($ReleaseKey -like '*REPLACE_WITH_THE_RELEASE_PUBLIC_KEY*') {
        throw 'this installer has no release signing key yet, so it cannot check a download; Zentri has not published a release'
    }
    $sshKeygen = Get-Command ssh-keygen -CommandType Application -ErrorAction SilentlyContinue | Select-Object -First 1
    if (-not $sshKeygen -and $onWindows) {
        $sshKeygen = Get-Command (Join-Path $env:SystemRoot 'System32\OpenSSH\ssh-keygen.exe') -ErrorAction SilentlyContinue
    }
    if (-not $sshKeygen) {
        throw 'needs ssh-keygen (OpenSSH 8.1 or later) to check the release signature; add the OpenSSH Client optional feature'
    }

    if ($os -eq 'windows') { $archive = "zentri_windows_$arch.zip"; $exe = 'zentri.exe'; $alias = 'zt.exe' }
    else { $archive = "zentri_${os}_$arch.tar.gz"; $exe = 'zentri'; $alias = 'zt' }

    # Windows PowerShell 5.1 may not offer TLS 1.2 by default.
    if ($PSVersionTable.PSEdition -eq 'Desktop') {
        [Net.ServicePointManager]::SecurityProtocol = [Net.ServicePointManager]::SecurityProtocol -bor [Net.SecurityProtocolType]::Tls12
    }

    $tmp = Join-Path ([IO.Path]::GetTempPath()) ("zentri-install-" + [Guid]::NewGuid().ToString('N'))
    New-Item -ItemType Directory -Path $tmp | Out-Null
    try {
        function Fetch([string]$Name) {
            $out = Join-Path $tmp $Name
            try {
                Invoke-WebRequest -UseBasicParsing -Uri "$from/$Name" -OutFile $out
            } catch {
                throw "download failed: $from/$Name ($($_.Exception.Message))"
            }
            return $out
        }

        if ($version) { $what = $version } else { $what = 'the latest release' }
        Say "downloading $what for $os/$arch"
        $sums = Fetch 'checksums.txt'
        $sig = Fetch 'checksums.txt.sig'

        # allowed_signers wants "type key", without the comment.
        $parts = $ReleaseKey -split '\s+'
        [IO.File]::WriteAllText((Join-Path $tmp 'allowed_signers'), "$signer namespaces=`"$namespace`" $($parts[0]) $($parts[1])`n")
        # ssh-keygen reads the signed file on stdin, which must arrive byte for
        # byte. PowerShell pipes and Start-Process -RedirectStandardInput
        # rewrite it (pwsh 7.4 on Linux appends a newline), so a shell
        # redirects it instead. Relative names in $tmp keep paths out of the
        # command line; only the ssh-keygen path is quoted.
        $verify = "-Y verify -f allowed_signers -I $signer -n $namespace -s checksums.txt.sig < checksums.txt 2>&1"
        $psi = New-Object Diagnostics.ProcessStartInfo
        $psi.WorkingDirectory = $tmp
        $psi.UseShellExecute = $false
        $psi.RedirectStandardOutput = $true
        if ($onWindows) {
            $psi.FileName = Join-Path $env:SystemRoot 'System32\cmd.exe'
            $psi.Arguments = "/d /s /c `"`"$($sshKeygen.Path)`" $verify`""
        } else {
            $psi.FileName = '/bin/sh'
            foreach ($a in @('-c', "exec `"`$0`" $verify", $sshKeygen.Path)) { $psi.ArgumentList.Add($a) }
        }
        $p = [Diagnostics.Process]::Start($psi)
        $verifyOut = $p.StandardOutput.ReadToEnd()
        $p.WaitForExit()
        if ($p.ExitCode -ne 0) {
            Write-Host $verifyOut
            throw 'checksums.txt is not signed by the Zentri release key; nothing was installed (ssh-keygen -Y needs OpenSSH 8.1 or later)'
        }

        $file = Fetch $archive
        $want = $null
        foreach ($line in Get-Content $sums) {
            $f = $line -split '\s+'
            if ($f.Count -ge 2 -and ($f[1] -ceq $archive -or $f[1] -ceq "*$archive")) { $want = $f[0]; break }
        }
        if (-not $want) { throw "checksums.txt has no entry for $archive; nothing was installed" }
        $got = (Get-FileHash -Algorithm SHA256 -Path $file).Hash.ToLowerInvariant()
        if ($got -ne $want.ToLowerInvariant()) {
            throw "SHA-256 of $archive is $got, checksums.txt says $want; nothing was installed"
        }
        Say 'signature and SHA-256 checked'

        $x = Join-Path $tmp 'x'
        New-Item -ItemType Directory -Path $x | Out-Null
        if ($os -eq 'windows') {
            Expand-Archive -Path $file -DestinationPath $x -Force
        } else {
            & tar -xzf $file -C $x zentri
            if ($LASTEXITCODE -ne 0) { throw "cannot unpack $archive" }
        }

        New-Item -ItemType Directory -Path $dir -Force | Out-Null
        $target = Join-Path $dir $exe
        $staged = Join-Path $dir ".$exe.new"
        Copy-Item -Path (Join-Path $x $exe) -Destination $staged -Force
        try {
            Move-Item -Path $staged -Destination $target -Force
        } catch {
            Remove-Item -Path $staged -Force -ErrorAction SilentlyContinue
            throw "cannot replace $target; close any running zentri and try again ($($_.Exception.Message))"
        }
        $link = Join-Path $dir $alias
        Remove-Item -Path $link -Force -ErrorAction SilentlyContinue
        if ($onWindows) {
            # A hard link needs no admin rights. Copy where links are not
            # supported (FAT volumes).
            try { New-Item -ItemType HardLink -Path $link -Target $target | Out-Null }
            catch { Copy-Item -Path $target -Destination $link }
        } else {
            New-Item -ItemType SymbolicLink -Path $link -Target $exe | Out-Null
        }

        $installed = & $target --version
        if ($LASTEXITCODE -ne 0) { throw "installed $target, but it does not run" }
        Say "installed $installed"
        Say "  $target"
        Say "  $link"

        $sep = [IO.Path]::PathSeparator
        $onPath = ($env:PATH -split [regex]::Escape($sep)) -contains $dir
        if (-not $onPath) {
            if ($onWindows) {
                $userPath = [Environment]::GetEnvironmentVariable('Path', 'User')
                if (-not $userPath) { $userPath = '' }
                if (-not (($userPath -split ';') -contains $dir)) {
                    [Environment]::SetEnvironmentVariable('Path', ($userPath.TrimEnd(';') + ";$dir").TrimStart(';'), 'User')
                }
                $env:PATH = "$env:PATH;$dir"
                Say "added $dir to your user PATH; open a new terminal to use zt there"
            } else {
                Say ''
                Say "$dir is not on your PATH. Add it, then open a new shell:"
                Say "  echo 'export PATH=`"${dir}:`$PATH`"' >> ~/.profile"
            }
        }
        Say ''
        Say 'Next steps:'
        Say '  zt quickstart   try Zentri on this machine, with Docker'
        Say '  zt doctor       check git, tmux and your coding agent'
        Say '  zt login --server <url> --project <name> --invite -   join your team (ask your admin for an invite)'
        Say '  Docs: https://docs.zentri.dev'
    } finally {
        Remove-Item -Path $tmp -Recurse -Force -ErrorAction SilentlyContinue
    }
}

Install-Zentri
