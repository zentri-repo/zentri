# SPDX-License-Identifier: Apache-2.0
#
# zt-paste.ps1 saves the clipboard image to a private temp file, copies it into
# the Zentri session with `zt upload`, and prints the uploaded path on stdout.
# On failure it prints one line on stderr, prints nothing on stdout, and exits 1.
# Windows PowerShell 5.1 and PowerShell 7. See README.md in this directory.
#
# The session is $env:ZENTRI_SESSION_ID, else whatever `zt upload` picks (the
# only live session). $env:ZT names the zt binary (default `zt`).

$ErrorActionPreference = 'Stop'
# zt prints UTF-8. Without this, a non-ASCII path is decoded with the console
# code page.
[Console]::OutputEncoding = New-Object System.Text.UTF8Encoding $false

function Get-ClipboardImage {
    Add-Type -AssemblyName System.Windows.Forms, System.Drawing
    if ([Threading.Thread]::CurrentThread.GetApartmentState() -eq 'STA') {
        return [Windows.Forms.Clipboard]::GetImage()
    }
    # The clipboard needs a single-threaded apartment.
    $rs = [RunspaceFactory]::CreateRunspace()
    $rs.ApartmentState = 'STA'
    $rs.Open()
    try {
        $ps = [PowerShell]::Create()
        $ps.Runspace = $rs
        [void]$ps.AddScript('Add-Type -AssemblyName System.Windows.Forms; [Windows.Forms.Clipboard]::GetImage()')
        return $ps.Invoke() | Select-Object -First 1
    } finally {
        $rs.Close()
    }
}

function Invoke-ZtPaste([string]$dir) {
    $zt = if ($env:ZT) { $env:ZT } else { 'zt' }
    if (-not (Get-Command $zt -CommandType Application -ErrorAction SilentlyContinue)) {
        throw "$zt not found; put zt on PATH or set ZT to its path"
    }

    $image = Get-ClipboardImage
    if ($null -eq $image) { throw 'no image on the clipboard' }
    $file = Join-Path $dir ('clipboard-{0}.png' -f (Get-Date -Format 'yyyyMMdd-HHmmss'))
    try {
        $image.Save($file, [Drawing.Imaging.ImageFormat]::Png)
    } finally {
        $image.Dispose()
    }

    $ztArgs = @('upload', $file)
    if ($env:ZENTRI_SESSION_ID) { $ztArgs += "--session=$env:ZENTRI_SESSION_ID" }
    # 2>&1 keeps native stderr from becoming a terminating error in 5.1.
    $ErrorActionPreference = 'Continue'
    $lines = @(& $zt @ztArgs 2>&1)
    $code = $LASTEXITCODE
    $ErrorActionPreference = 'Stop'
    $stdout = @($lines | Where-Object { $_ -isnot [Management.Automation.ErrorRecord] } | ForEach-Object { "$_" })
    $stderr = @($lines | Where-Object { $_ -is [Management.Automation.ErrorRecord] } | ForEach-Object { "$_".Trim() } | Where-Object { $_ })
    if ($code -ne 0) {
        $msg = if ($stderr.Count) { $stderr[-1] } else { "exit $code" }
        throw "zt upload failed: $msg"
    }

    # The path is typed into a terminal, so refuse anything but one absolute line.
    $out = @($stdout | Where-Object { $_ })
    if ($out.Count -ne 1 -or -not [IO.Path]::IsPathRooted($out[0])) {
        throw 'zt upload printed no absolute path'
    }
    if ($out[0] -match '[\x00-\x1f\x7f]') {
        throw 'zt upload printed a path with control characters'
    }
    return $out[0]
}

# %TEMP% is per user. The random directory keeps the file name readable for
# the agent and out of reach of a guessed name.
$dir = Join-Path ([IO.Path]::GetTempPath()) ('zt-paste.' + [Guid]::NewGuid().ToString('N'))
$failure = $null
try {
    [void](New-Item -ItemType Directory -Path $dir)
    $path = Invoke-ZtPaste $dir
} catch {
    $failure = ($_.Exception.Message -split "`r?`n")[0]
} finally {
    Remove-Item -LiteralPath $dir -Recurse -Force -ErrorAction SilentlyContinue
}

if ($failure) {
    [Console]::Error.WriteLine("zt-paste: $failure")
    exit 1
}
[Console]::Out.WriteLine($path)
