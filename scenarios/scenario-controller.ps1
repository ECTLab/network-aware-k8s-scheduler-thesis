param(

    [Parameter(Mandatory=$true)]
    [ValidateSet(
        "stable",
        "gradual",
        "periodic",
        "bursty"
    )]
    [string]$Scenario
)


# -----------------------------
# Configuration
# -----------------------------

$Worker = "desktop-worker2"
$Interface = "eth0"

$SourceNode = "desktop-worker2"
$DestinationNode = "desktop-worker"

$CollectorBaseUrl = "http://localhost:8090"

$OutputDirectory = "datasets\scenarios"

New-Item `
    -ItemType Directory `
    -Force `
    $OutputDirectory |
    Out-Null


# -----------------------------
# Helper functions
# -----------------------------

function Get-LatestMeasurementId {

    $url = (
        "$CollectorBaseUrl/measurements" +
        "?source=$SourceNode" +
        "&destination=$DestinationNode" +
        "&limit=1"
    )

    $result = @(
        Invoke-RestMethod $url
    )

    if ($result.Count -eq 0) {

        throw "No measurements found."
    }

    return [int]$result[0].id
}


function Remove-Delay {

    docker exec `
        $Worker `
        sh -c `
        "tc qdisc del dev $Interface root 2>/dev/null || true" |
        Out-Null
}


$ScenarioLog = @()


function Set-Delay {

    param(
        [int]$DelayMs
    )

    if ($DelayMs -eq 0) {

        Remove-Delay

    }
    else {

        docker exec `
            $Worker `
            tc qdisc replace `
            dev $Interface `
            root netem `
            delay "$($DelayMs)ms" |
            Out-Null
    }


    $entry = [PSCustomObject]@{

        timestamp_utc = (
            [DateTime]::UtcNow.ToString("o")
        )

        scenario = $Scenario

        worker = $Worker

        interface = $Interface

        configured_delay_ms = $DelayMs
    }


    $script:ScenarioLog += $entry


    Write-Host (
        "$(Get-Date -Format HH:mm:ss)" +
        " | $Scenario" +
        " | Delay = $DelayMs ms"
    )
}


# -----------------------------
# Start experiment
# -----------------------------

Write-Host ""
Write-Host "=================================="
Write-Host "Starting scenario: $Scenario"
Write-Host "=================================="
Write-Host ""


# Clean previous qdisc
Remove-Delay


# Record experiment boundary
$StartTimeUtc = (
    [DateTime]::UtcNow.ToString("o")
)

$StartId = Get-LatestMeasurementId


Write-Host "Start ID   : $StartId"
Write-Host "Start time : $StartTimeUtc"
Write-Host ""


# -----------------------------
# Run selected scenario
# -----------------------------

switch ($Scenario) {


    "stable" {

        Set-Delay 0

        Start-Sleep -Seconds 120
    }


    "gradual" {

        $Delays = @(

            0,
            5,
            10,
            15,
            20,
            25,
            30,
            25,
            20,
            15,
            10,
            5,
            0
        )


        foreach ($Delay in $Delays) {

            Set-Delay $Delay

            Start-Sleep -Seconds 15
        }
    }


    "periodic" {

        1..6 |
        ForEach-Object {

            Set-Delay 0

            Start-Sleep -Seconds 10


            Set-Delay 20

            Start-Sleep -Seconds 10
        }
    }


    "bursty" {

        Set-Delay 0

        Start-Sleep -Seconds 30


        Set-Delay 50

        Start-Sleep -Seconds 10


        Set-Delay 0

        Start-Sleep -Seconds 30


        Set-Delay 50

        Start-Sleep -Seconds 10


        Set-Delay 0

        Start-Sleep -Seconds 30


        Set-Delay 50

        Start-Sleep -Seconds 10


        Set-Delay 0

        Start-Sleep -Seconds 30
    }
}


# -----------------------------
# Record end boundary immediately
# -----------------------------

$EndId = Get-LatestMeasurementId

$EndTimeUtc = (
    [DateTime]::UtcNow.ToString("o")
)


Write-Host ""
Write-Host "End ID   : $EndId"
Write-Host "End time : $EndTimeUtc"


# Always clean network after experiment
Remove-Delay


# -----------------------------
# Download exact RTT records
# -----------------------------

# -----------------------------
# Download exact RTT records
# -----------------------------

$url = (
    "$CollectorBaseUrl/measurements" +
    "?source=$([uri]::EscapeDataString($SourceNode))" +
    "&destination=$([uri]::EscapeDataString($DestinationNode))" +
    "&limit=1000"
)

Write-Host ""
Write-Host "Downloading measurements..."
Write-Host "URL: $url"


$AllData = @(
    Invoke-RestMethod -Uri $url
)


Write-Host "Records returned by Collector: $($AllData.Count)"

# -----------------------------
# Download exact RTT records
# -----------------------------

$url = (
    "$CollectorBaseUrl/measurements" +
    "?source=$SourceNode" +
    "&destination=$DestinationNode" +
    "&limit=1000"
)

Write-Host ""
Write-Host "Downloading measurements..."
Write-Host "Start ID: $StartId"
Write-Host "End ID  : $EndId"


$response = Invoke-RestMethod -Uri $url


$ScenarioData = @(

    foreach ($row in $response) {

        $currentId = [long]$row.id

        if (
            ($currentId -gt [long]$StartId) -and
            ($currentId -le [long]$EndId)
        ) {

            $row
        }
    }
)


$ScenarioData = @(
    $ScenarioData |
        Sort-Object {
            [long]$_.id
        }
)


Write-Host (
    "Samples inside boundary: " +
    $ScenarioData.Count
)


if ($ScenarioData.Count -eq 0) {

    Write-Host ""
    Write-Host "ERROR: No RTT samples found inside scenario boundary."
    Write-Host "Dataset will not be considered valid."

    throw "Scenario dataset is empty."
}

# -----------------------------
# Save measured RTT
# -----------------------------

$RttFile = Join-Path `
    $OutputDirectory `
    "$Scenario-rtt.csv"


$ScenarioData |
    Export-Csv `
        $RttFile `
        -NoTypeInformation


# -----------------------------
# Save configured delays
# -----------------------------

$ConfigFile = Join-Path `
    $OutputDirectory `
    "$Scenario-config.csv"


$ScenarioLog |
    Export-Csv `
        $ConfigFile `
        -NoTypeInformation


# -----------------------------
# Save experiment metadata
# -----------------------------

$Metadata = [PSCustomObject]@{

    scenario = $Scenario

    source_node = $SourceNode

    destination_node = $DestinationNode

    worker_with_netem = $Worker

    interface = $Interface

    start_id = $StartId

    end_id = $EndId

    start_time_utc = $StartTimeUtc

    end_time_utc = $EndTimeUtc

    sample_count = $ScenarioData.Count

    sampling_interval_seconds = 2
}


$MetadataFile = Join-Path `
    $OutputDirectory `
    "$Scenario-meta.csv"


$Metadata |
    Export-Csv `
        $MetadataFile `
        -NoTypeInformation


# -----------------------------
# Result
# -----------------------------

Write-Host ""
Write-Host "=================================="
Write-Host "Scenario completed successfully."
Write-Host "=================================="

Write-Host ""
Write-Host "Samples saved: $($ScenarioData.Count)"

Write-Host ""
Write-Host "RTT data:"
Write-Host $RttFile

Write-Host ""
Write-Host "Configuration:"
Write-Host $ConfigFile

Write-Host ""
Write-Host "Metadata:"
Write-Host $MetadataFile