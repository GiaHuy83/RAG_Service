param(
  [string]$BaseUrl = "https://core-platform-8zlf.onrender.com/api/chat",
  [string]$ApiKey = $env:RAG_API_KEY,
  [string]$Namespace = "default",
  [string]$EmbedProvider = "none"
)

if (-not $ApiKey) {
  Write-Error "Missing -ApiKey or RAG_API_KEY environment variable."
  exit 1
}

$scriptDir = Split-Path -Parent $MyInvocation.MyCommand.Path
$jsonPath = Join-Path $scriptDir "..\testdata\sample_docs.json"
$docs = Get-Content -Raw -Encoding UTF8 $jsonPath | ConvertFrom-Json

Write-Host "Seeding $($docs.Count) sample documents into $BaseUrl (namespace=$Namespace, embed=$EmbedProvider)..."

$ok = 0
$fail = 0
foreach ($d in $docs) {
  $payload = @{
    title            = $d.title
    source           = $d.source
    namespace        = $Namespace
    category_path    = $d.category_path
    allowed_roles    = $d.allowed_roles
    summary          = $d.summary
    content          = $d.content
    upsert_by_source = $true
    embed_provider   = $EmbedProvider
  } | ConvertTo-Json -Depth 6

  $bytes = [System.Text.Encoding]::UTF8.GetBytes($payload)
  try {
    $res = Invoke-RestMethod -Uri "$BaseUrl/api/v1/documents" -Method Post -Headers @{
      "X-API-Key"    = $ApiKey
      "Content-Type" = "application/json; charset=utf-8"
    } -Body $bytes -TimeoutSec 30
    $flag = if ($res.metadata -and $res.metadata.security_flag) { " [FLAG: $($res.metadata.security_flag)]" } else { "" }
    Write-Host ("  [OK] {0} -> {1} ({2} chunks, roles={3}){4}" -f $d.source, $res.id, $res.chunk_count, ($d.allowed_roles -join ","), $flag)
    $ok++
  } catch {
    Write-Host ("  [FAIL] {0}: {1}" -f $d.source, $_.Exception.Message) -ForegroundColor Red
    $fail++
  }
}

Write-Host "Done seeding docs: $ok succeeded, $fail failed."

Write-Host "Seeding 6 RBAC role policies into $BaseUrl (namespace=$Namespace)..."
$policies = @(
  @{ namespace=$Namespace; role="guest";       allowed_prefixes=@("public");                        denied_prefixes=@("hr","finance","engineering","admin"); allow_web_search=$true;  max_context_tokens=1600 },
  @{ namespace=$Namespace; role="employee";    allowed_prefixes=@("public","hr");                   denied_prefixes=@("finance","admin");                    allow_web_search=$true;  max_context_tokens=2200 },
  @{ namespace=$Namespace; role="hr";          allowed_prefixes=@("public","hr","finance/payroll"); denied_prefixes=@("finance/reports","admin");            allow_web_search=$true;  max_context_tokens=2400 },
  @{ namespace=$Namespace; role="finance";     allowed_prefixes=@("public","finance");              denied_prefixes=@("admin");                              allow_web_search=$false; max_context_tokens=2400 },
  @{ namespace=$Namespace; role="engineering"; allowed_prefixes=@("public","hr","engineering");     denied_prefixes=@("finance","admin");                    allow_web_search=$true;  max_context_tokens=3000 },
  @{ namespace=$Namespace; role="admin";       allowed_prefixes=@("*");                             denied_prefixes=@();                                     allow_web_search=$true;  max_context_tokens=4000 }
)
foreach ($p in $policies) {
  $pJson = $p | ConvertTo-Json -Depth 4
  try {
    Invoke-RestMethod -Uri "$BaseUrl/api/v1/rbac/policies" -Method Put -Headers @{
      "X-API-Key"    = $ApiKey
      "Content-Type" = "application/json; charset=utf-8"
    } -Body $pJson -TimeoutSec 20 | Out-Null
    Write-Host ("  [OK] policy role={0}" -f $p.role)
  } catch {
    Write-Host ("  [FAIL] policy role={0}: {1}" -f $p.role, $_.Exception.Message) -ForegroundColor Red
  }
}
