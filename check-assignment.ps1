$ErrorActionPreference = "Stop"

$ProjectRoot = Split-Path -Parent $MyInvocation.MyCommand.Path
Set-Location $ProjectRoot

function Get-GoCommand {
    $go = Get-Command go -ErrorAction SilentlyContinue
    if ($go) {
        return $go.Source
    }

    $fallback = "C:\Program Files\Go\bin\go.exe"
    if (Test-Path $fallback) {
        return $fallback
    }

    throw "Go executable not found. Install Go and ensure it is on PATH."
}

function Write-Pass($name) {
    Write-Host "[PASS] $name" -ForegroundColor Green
}

function Write-FailAndStop($name, $details) {
    Write-Host "[FAIL] $name" -ForegroundColor Red
    if ($details) {
        Write-Host "       $details"
    }
    throw "Verification failed"
}

function Assert-Equal($name, $actual, $expected, $details) {
    if ($actual -eq $expected) {
        Write-Pass $name
        return
    }

    $extra = "expected=$expected actual=$actual"
    if ($details) {
        $extra = "$extra; $details"
    }
    Write-FailAndStop $name $extra
}

function Invoke-JsonRequest {
    param(
        [Parameter(Mandatory = $true)] [string] $Method,
        [Parameter(Mandatory = $true)] [string] $Url,
        [string] $Body
    )

    $request = [System.Net.HttpWebRequest]::Create($Url)
    $request.Method = $Method
    $request.ContentType = "application/json"

    if ($Body) {
        $bytes = [System.Text.Encoding]::UTF8.GetBytes($Body)
        $request.ContentLength = $bytes.Length
        $stream = $request.GetRequestStream()
        $stream.Write($bytes, 0, $bytes.Length)
        $stream.Dispose()
    } else {
        $request.ContentLength = 0
    }

    try {
        $response = $request.GetResponse()
        $status = [int]$response.StatusCode
        $reader = New-Object System.IO.StreamReader($response.GetResponseStream())
        $raw = $reader.ReadToEnd()
        $reader.Dispose()
        $response.Dispose()
        return [PSCustomObject]@{ Status = $status; Raw = $raw }
    } catch [System.Net.WebException] {
        $resp = $_.Exception.Response
        if ($null -eq $resp) {
            throw
        }
        $status = [int]$resp.StatusCode
        $reader = New-Object System.IO.StreamReader($resp.GetResponseStream())
        $raw = $reader.ReadToEnd()
        $reader.Dispose()
        $resp.Dispose()
        return [PSCustomObject]@{ Status = $status; Raw = $raw }
    }
}

function Parse-JsonOrFail($name, $raw) {
    try {
        return $raw | ConvertFrom-Json
    } catch {
        Write-FailAndStop $name "response was not valid JSON: $raw"
    }
}

function Test-ServerReachable($baseUrl) {
    try {
        $resp = Invoke-JsonRequest -Method "GET" -Url "$baseUrl/stats"
        return ($resp.Status -eq 200)
    } catch {
        return $false
    }
}

$goCmd = Get-GoCommand

Write-Host "Using Go: $goCmd"
Write-Host "Running unit tests..."
& $goCmd test ./...
if ($LASTEXITCODE -ne 0) {
    throw "go test failed"
}
Write-Pass "go test ./..."

$baseUrl = "http://localhost:8080"
$serverStartedByScript = $false
$serverProcess = $null

if (-not (Test-ServerReachable -baseUrl $baseUrl)) {
    Write-Host "Starting server on :8080..."
    $serverProcess = Start-Process -FilePath $goCmd -ArgumentList @("run", ".") -WorkingDirectory $ProjectRoot -PassThru
    $serverStartedByScript = $true

    $deadline = (Get-Date).AddSeconds(20)
    $ready = $false
    while ((Get-Date) -lt $deadline) {
        if (Test-ServerReachable -baseUrl $baseUrl) {
            $ready = $true
            break
        }
    }

    if (-not $ready) {
        if ($serverProcess -and -not $serverProcess.HasExited) {
            Stop-Process -Id $serverProcess.Id -Force
        }
        throw "Server did not become ready on :8080"
    }

    Write-Pass "Server startup"
} else {
    Write-Host "Server already running on :8080; using existing process."
}

try {
    $userId = "u-check-" + [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds()

    for ($i = 1; $i -le 6; $i++) {
		$body = "{`"user_id`":`"$userId`",`"payload`":{`"n`":$i}}"
        $resp = Invoke-JsonRequest -Method "POST" -Url "$baseUrl/request" -Body $body
        if ($i -le 5) {
            Assert-Equal "Part1 request $i accepted" $resp.Status 201 $null
        } else {
            Assert-Equal "Part1 request 6 rate-limited" $resp.Status 429 $null
        }
    }

    $statsResp = Invoke-JsonRequest -Method "GET" -Url "$baseUrl/stats"
    Assert-Equal "Part1 stats status" $statsResp.Status 200 $null
    $stats = Parse-JsonOrFail "Part1 stats JSON" $statsResp.Raw
    if ($null -eq $stats.users.$userId) {
        Write-FailAndStop "Part1 stats includes user" "expected user_id $userId in stats"
    }
    Write-Pass "Part1 stats includes user"

    $sku = "SKU-CHECK-" + [DateTimeOffset]::UtcNow.ToUnixTimeMilliseconds()
    $createBody = @"
{
  "name": "Widget Check",
  "sku": "$sku",
  "image_urls": ["https://cdn.example.com/products/$sku/img-1.jpg"],
  "video_urls": ["https://cdn.example.com/products/$sku/demo.mp4"]
}
"@
    $createResp = Invoke-JsonRequest -Method "POST" -Url "$baseUrl/products" -Body $createBody
    Assert-Equal "Part2 create product" $createResp.Status 201 $null
    $created = Parse-JsonOrFail "Part2 create JSON" $createResp.Raw
    $productId = [int64]$created.id
    if ($productId -le 0) {
        Write-FailAndStop "Part2 create returns id" "id was not positive"
    }
    Write-Pass "Part2 create returns id"

    $listResp = Invoke-JsonRequest -Method "GET" -Url "$baseUrl/products?limit=20&offset=0"
    Assert-Equal "Part2 list products" $listResp.Status 200 $null
    $list = Parse-JsonOrFail "Part2 list JSON" $listResp.Raw
    $item = $null
    foreach ($it in $list.items) {
        if ([int64]$it.id -eq $productId) {
            $item = $it
            break
        }
    }
    if ($null -eq $item) {
        Write-FailAndStop "Part2 list includes created product" "product id $productId not found in list page"
    }
    Write-Pass "Part2 list includes created product"

    $itemProps = @($item.PSObject.Properties.Name)
    if ($itemProps -contains "image_urls" -or $itemProps -contains "video_urls") {
        Write-FailAndStop "Part2 list omits media arrays" "list item unexpectedly contains image_urls/video_urls"
    }
    Write-Pass "Part2 list omits media arrays"

    $detailResp = Invoke-JsonRequest -Method "GET" -Url "$baseUrl/products/$productId"
    Assert-Equal "Part2 detail product" $detailResp.Status 200 $null
    $detail = Parse-JsonOrFail "Part2 detail JSON" $detailResp.Raw
    if ($null -eq $detail.image_urls -or $null -eq $detail.video_urls) {
        Write-FailAndStop "Part2 detail includes media arrays" "missing image_urls or video_urls"
    }
    Write-Pass "Part2 detail includes media arrays"

    $appendBody = @"
{
  "image_urls": ["https://cdn.example.com/products/$sku/img-2.jpg"]
}
"@
    $appendResp = Invoke-JsonRequest -Method "POST" -Url "$baseUrl/products/$productId/media" -Body $appendBody
    Assert-Equal "Part2 append media" $appendResp.Status 200 $null

    $dupResp = Invoke-JsonRequest -Method "POST" -Url "$baseUrl/products" -Body $createBody
    Assert-Equal "Part2 duplicate sku rejected" $dupResp.Status 409 $null

    $badResp = Invoke-JsonRequest -Method "POST" -Url "$baseUrl/products" -Body '{"name":"Bad","sku":"BAD-URL","image_urls":["ftp://bad.example.com/file.jpg"]}'
    Assert-Equal "Part2 invalid URL rejected" $badResp.Status 400 $null

    $notFoundResp = Invoke-JsonRequest -Method "GET" -Url "$baseUrl/products/99999999"
    Assert-Equal "Part2 unknown id returns 404" $notFoundResp.Status 404 $null

    Write-Host ""
    Write-Host "All assignment checks passed." -ForegroundColor Cyan
} finally {
    if ($serverStartedByScript -and $serverProcess -and -not $serverProcess.HasExited) {
        Stop-Process -Id $serverProcess.Id -Force
        Write-Host "Stopped server process started by script."
    }
}
