param(
    [Parameter(Mandatory = $true)]
    [string]$ContractFile,
    [ValidateSet('read-only', 'workspace-write')]
    [string]$Sandbox = 'workspace-write',
    [string]$Model = 'gpt-6.2-sol',
    [ValidateSet('low', 'medium', 'high', 'xhigh', 'max', 'ultra')]
    [string]$ReasoningEffort = 'high',
    [switch]$Worktree,
    [string]$ResumeSessionId = '',
    [string]$ReportFile = '',
    [string]$LogFile = ''
)

$ErrorActionPreference = 'Stop'
$root = Split-Path $PSScriptRoot -Parent
$schemaFile = Join-Path $PSScriptRoot 'codex-report.schema.json'

if (!(Test-Path -LiteralPath $ContractFile)) {
    throw "Contract file not found: $ContractFile"
}
if (!(Test-Path -LiteralPath $schemaFile)) {
    throw "Schema file not found: $schemaFile"
}

$runDir = Join-Path $root 'data\codex-runs'
New-Item -ItemType Directory -Force -Path $runDir | Out-Null
$stamp = Get-Date -Format 'yyyyMMdd-HHmmss'
if ([string]::IsNullOrWhiteSpace($ReportFile)) {
    $ReportFile = Join-Path $runDir "report-$stamp.json"
}
if ([string]::IsNullOrWhiteSpace($LogFile)) {
    $LogFile = Join-Path $runDir "run-$stamp.log"
}

# 读取 UTF-8 契约全文，经 stdin 管道传入 codex exec，彻底避免 Windows PowerShell 参数转义与 EOF 挂起
$promptText = [System.IO.File]::ReadAllText((Resolve-Path $ContractFile).Path, [System.Text.Encoding]::UTF8)

if ([string]::IsNullOrWhiteSpace($ResumeSessionId)) {
    $argsList = @(
        'exec',
        '--ignore-user-config',
        '-m', $Model,
        '-c', "model_reasoning_effort=`"$ReasoningEffort`"",
        '-c', 'approval_policy="never"',
        '-c', 'windows.sandbox="elevated"',
        '-C', $root,
        '-s', $Sandbox,
        '--output-schema', $schemaFile,
        '-o', $ReportFile
    )
    if ($Sandbox -eq 'workspace-write') {
        $extraDirs = @(
            (Join-Path $env:USERPROFILE 'go'),
            (Join-Path $env:LOCALAPPDATA 'go-build'),
            'F:\CodexMoved\go_build_cache',
            (Join-Path $env:LOCALAPPDATA 'pnpm')
        )
        foreach ($d in $extraDirs) {
            if (Test-Path -LiteralPath $d) {
                $argsList += @('--add-dir', $d)
            }
        }
    }
    if ($Worktree) {
        $argsList += '--worktree'
    }
    $argsList += '-'
} else {
    $argsList = @(
        'exec', 'resume',
        '--ignore-user-config',
        '-m', $Model,
        '-c', "model_reasoning_effort=`"$ReasoningEffort`"",
        '-c', 'approval_policy="never"',
        '-c', 'windows.sandbox="elevated"',
        '--output-schema', $schemaFile,
        '-o', $ReportFile,
        $ResumeSessionId,
        '-'
    )
}

Write-Host "[dispatch-codex] model=$Model effort=$ReasoningEffort sandbox=$Sandbox worktree=$($Worktree.IsPresent) resume=$ResumeSessionId"
Write-Host "[dispatch-codex] contract=$ContractFile"
Write-Host "[dispatch-codex] report=$ReportFile"
Write-Host "[dispatch-codex] log=$LogFile"

$sw = [System.Diagnostics.Stopwatch]::StartNew()
# PowerShell 5.1 下 native 命令写 stderr 在 ErrorActionPreference=Stop 时会误触发异常，调用期间临时放宽
$prevPref = $ErrorActionPreference
$ErrorActionPreference = 'Continue'
try {
    $output = $promptText | & codex @argsList 2>&1
    $exitCode = $LASTEXITCODE
} finally {
    $ErrorActionPreference = $prevPref
}
$sw.Stop()

$output | Out-File -FilePath $LogFile -Encoding utf8

$sessionLine = ($output | Select-String -Pattern '^session id:\s*(.+)$' | Select-Object -First 1)
if ($sessionLine) {
    Write-Host "[dispatch-codex] $($sessionLine.Line)"
}
Write-Host "[dispatch-codex] exit=$exitCode elapsed=$([math]::Round($sw.Elapsed.TotalSeconds, 2))s"

if (Test-Path -LiteralPath $ReportFile) {
    Write-Host "=== CODEX STRUCTURED REPORT ==="
    Get-Content -LiteralPath $ReportFile -Raw -Encoding utf8
} else {
    Write-Warning "Report file was not produced. Inspect log: $LogFile"
    Get-Content -LiteralPath $LogFile -Tail 30
}

exit $exitCode
