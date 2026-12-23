# Creates the test-database secrets in .local/secrets (household init --files, with Go
# or inside the image without Go) and restricts the folder to the current Windows account
# and SYSTEM.
# The app itself uses .env from `household init > .env`; see docs/installation.md.
# Usage: ./scripts/initialize.ps1
# No parameters: an unknown switch such as -Development is an error, not ignored.
[CmdletBinding()]param()
$ErrorActionPreference = 'Stop'
$taskRoot = Split-Path -Parent $PSScriptRoot
$taskArguments = @('init','--files')
Push-Location $taskRoot
try {
    if (Get-Command go -ErrorAction SilentlyContinue) {
        & go run ./cmd/household @taskArguments
    } else {
        docker build --quiet --target ocr -t household:local . | Out-Null
        if ($LASTEXITCODE) {throw 'Image build failed'}
        # Outside Windows the files must belong to the caller, not to the image user.
        $taskUser = @()
        if ($env:OS -ne 'Windows_NT') {$taskUser = @('--user', "$(id -u):$(id -g)")}
        & docker run --rm --read-only @taskUser -v "${taskRoot}:/work" -w /work household:local @taskArguments
    }
    if ($LASTEXITCODE) {throw 'household init failed'}
} finally {Pop-Location}
if ($env:OS -eq 'Windows_NT') {
    # Only the current account and SYSTEM keep access; the secret files inherit it.
    $taskSecrets = Join-Path $taskRoot '.local/secrets'
    $taskIdentity = [Security.Principal.WindowsIdentity]::GetCurrent().Name
    & icacls $taskSecrets /inheritance:r /grant:r "${taskIdentity}:(OI)(CI)F" 'SYSTEM:(OI)(CI)F' /Q | Out-Null
    if ($LASTEXITCODE) {throw 'Could not restrict .local/secrets'}
}
