param(
    [ValidateSet('uart', 'usb-validation', 'cellular-ppp-native-usb', 'cellular-rndis-uart',
        'cellular-ppp-native-usb-wired', 'cellular-rndis-uart-wired')]
    [string]$Transport = 'uart',
    [string]$IdfPath = $env:IDF_PATH
)
$ErrorActionPreference = 'Stop'
$projectRoot = Split-Path $PSScriptRoot -Parent
$firmwarePath = Join-Path $projectRoot 'firmware'
if (-not $IdfPath -or -not (Test-Path (Join-Path $IdfPath 'tools/idf.py'))) {
    throw 'Open an ESP-IDF 6.0.1 environment first, or pass -IdfPath after activating its tools.'
}
$env:IDF_PATH = $IdfPath
$pythonExe = (Get-Command python -ErrorAction Stop).Source
& $pythonExe (Join-Path $IdfPath 'tools/idf.py') --version
if ($LASTEXITCODE -ne 0) { throw 'ESP-IDF environment is not active.' }
$wiredValidation = $Transport.EndsWith('-wired')
$baseTransport = if ($wiredValidation) { $Transport.Substring(0, $Transport.Length - 6) } else { $Transport }
if ($baseTransport -eq 'uart') {
    $buildPath = Join-Path $firmwarePath 'build'
    $configPath = Join-Path $firmwarePath 'sdkconfig'
    $defaults = 'sdkconfig.defaults'
} elseif ($baseTransport -eq 'usb-validation') {
    $buildPath = Join-Path $firmwarePath 'build-usb'
    $configPath = Join-Path $buildPath 'sdkconfig'
    $defaults = 'sdkconfig.usb-validation'
} else {
    $buildPath = Join-Path $firmwarePath "build-$Transport"
    $configPath = Join-Path $buildPath 'sdkconfig'
    $defaults = "sdkconfig.$baseTransport"
    if ($wiredValidation) {
        $fixture = if ($baseTransport -eq 'cellular-ppp-native-usb') {
            'tests/cellular-ppp-wired.defaults.txt'
        } else {
            'tests/cellular-rndis-wired.defaults.txt'
        }
        $defaults = "$defaults;$fixture"
        Write-Warning 'Synthetic wired compile-validation image: do not flash without matching real board wiring.'
    }
}
& $pythonExe (Join-Path $IdfPath 'tools/idf.py') -C $firmwarePath -B $buildPath '-D' "SDKCONFIG=$configPath" '-D' "SDKCONFIG_DEFAULTS=$defaults" build
if ($LASTEXITCODE -ne 0) { throw "ESP-IDF build failed ($LASTEXITCODE)." }
$usbEnabled = [bool](Select-String -LiteralPath $configPath -Pattern '^CONFIG_U2_USB_VALIDATION=y$' -Quiet)
if ($usbEnabled -ne ($baseTransport -in @('usb-validation', 'cellular-ppp-native-usb'))) {
    throw 'Existing sdkconfig selects the wrong transport. Correct its U2_USB_VALIDATION setting before using this image.'
}
function Test-ConfigEnabled([string]$Name) {
    return [bool](Select-String -LiteralPath $configPath -Pattern "^$([regex]::Escape($Name))=y$" -Quiet)
}
$pppProfile = $baseTransport -eq 'cellular-ppp-native-usb'
$rndisProfile = $baseTransport -eq 'cellular-rndis-uart'
if ((Test-ConfigEnabled 'CONFIG_U2_CELLULAR_UART_PPP_DRIVER') -ne $pppProfile -or
    (Test-ConfigEnabled 'CONFIG_U2_CELLULAR_RNDIS_DRIVER') -ne $rndisProfile) {
    throw 'Generated sdkconfig selects the wrong cellular driver profile.'
}
if ($wiredValidation -and
    ((Test-ConfigEnabled 'CONFIG_U2_CELLULAR_UART_WIRED') -ne $pppProfile -or
     (Test-ConfigEnabled 'CONFIG_U2_CELLULAR_USB_HOST_WIRED') -ne $rndisProfile)) {
    throw 'Generated sdkconfig does not contain the requested synthetic wiring capability.'
}
if (-not $pppProfile -and -not $rndisProfile -and
    ((Test-ConfigEnabled 'CONFIG_U2_CELLULAR_UART_WIRED') -or
     (Test-ConfigEnabled 'CONFIG_U2_CELLULAR_USB_HOST_WIRED'))) {
    throw 'Non-cellular firmware unexpectedly declares cellular board wiring.'
}
if (-not (Test-ConfigEnabled 'CONFIG_ESP_NETIF_SET_DNS_PER_DEFAULT_NETIF')) {
    throw 'Per-default-netif DNS support is required for uplink switching.'
}
Get-FileHash (Join-Path $buildPath 'uart2llm.bin') -Algorithm SHA256
