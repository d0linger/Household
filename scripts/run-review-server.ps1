$ErrorActionPreference='Stop'
$taskRoot=Split-Path -Parent $PSScriptRoot
# The caller's values come back afterwards, also after Ctrl+C. A leaked review setting
# would otherwise override .env for later commands in this session, including the
# settings the Compose backup service takes from the shell. A variable the caller did
# not have is removed: restoring $null would leave it set to an empty value.
$taskPrevious=@{}
foreach($taskName in @('HOUSEHOLD_ENV','HOUSEHOLD_ORIGIN','HOUSEHOLD_LISTEN','HOUSEHOLD_CSRF_SECRET','HOUSEHOLD_ENCRYPTION_KEY','HOUSEHOLD_RATE_SECRET','HOUSEHOLD_ADMIN_USERNAME','HOUSEHOLD_ADMIN_PASSWORD','HOUSEHOLD_UPLOAD_DIR','HOUSEHOLD_DATABASE_URL')){$taskPrevious[$taskName]=[Environment]::GetEnvironmentVariable($taskName)}
Push-Location $taskRoot
try {
    docker compose -f compose.test.yaml up -d --wait
    if($LASTEXITCODE -ne 0){throw 'Isolated review database failed to start'}
    $taskOwner=[uri]::EscapeDataString([IO.File]::ReadAllText((Join-Path $taskRoot '.local/secrets/owner_password')).TrimEnd("`r","`n"))
    $taskApp=[uri]::EscapeDataString([IO.File]::ReadAllText((Join-Path $taskRoot '.local/secrets/app_password')).TrimEnd("`r","`n"))
    $env:HOUSEHOLD_ENV='development'
    $env:HOUSEHOLD_ORIGIN='http://localhost:8101'
    $env:HOUSEHOLD_LISTEN='127.0.0.1:8101'
    $env:HOUSEHOLD_CSRF_SECRET=[IO.File]::ReadAllText((Join-Path $taskRoot '.local/secrets/csrf_secret')).TrimEnd("`r","`n")
    $env:HOUSEHOLD_ENCRYPTION_KEY=[IO.File]::ReadAllText((Join-Path $taskRoot '.local/secrets/encryption_key')).TrimEnd("`r","`n")
    $env:HOUSEHOLD_RATE_SECRET=[IO.File]::ReadAllText((Join-Path $taskRoot '.local/secrets/rate_secret')).TrimEnd("`r","`n")
    $env:HOUSEHOLD_ADMIN_USERNAME='bootstrap'
    $env:HOUSEHOLD_ADMIN_PASSWORD='Bootstrap testing 1234'
    $env:HOUSEHOLD_UPLOAD_DIR=Join-Path $taskRoot '.local/review-uploads'
    go build -o bin/household.exe ./cmd/household
    if($LASTEXITCODE -ne 0){throw 'Review server build failed'}
    $env:HOUSEHOLD_DATABASE_URL="postgres://household_owner:${taskOwner}@localhost:55434/household_test?sslmode=disable"
    go run -tags=testtools ./cmd/test-fixture
    if($LASTEXITCODE -ne 0){throw 'Isolated browser fixture failed'}
    $env:HOUSEHOLD_DATABASE_URL="postgres://household_app:${taskApp}@localhost:55434/household_test?sslmode=disable"
    & ./bin/household.exe serve
} finally {
    foreach($taskName in $taskPrevious.Keys){if($null -eq $taskPrevious[$taskName]){Remove-Item -LiteralPath "Env:$taskName" -ErrorAction Ignore}else{[Environment]::SetEnvironmentVariable($taskName,$taskPrevious[$taskName])}}
    Pop-Location
}
