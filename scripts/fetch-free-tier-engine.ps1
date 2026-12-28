# fetch-free-tier-engine.ps1
# ============================================================
# 获取免费层引擎（40080）二进制：github.com/wbi35772/opencode2api-win
# （tag v1.5.1-win.1；该 fork 已合并上游 jasonxu114514/opencode2api v1.5.1
#   全量，并保留 WARP / 会话亲和 / 免费通道增强。GPL-3.0 独立程序，本项目以
#   独立进程 + HTTP 方式使用，见 third_party/opencode2api-win/ 的 LICENSE / SOURCE.txt）
#
# 用法：
#   powershell -ExecutionPolicy Bypass -File scripts\fetch-free-tier-engine.ps1
#   powershell ... -Commit 1a208acbda4346e9492a6ad5266a46b70b21642f
#   powershell ... -SkipClone          # 复用 third_party\opencode2api-win\worktree
#   powershell ... -SkipClone -SrcDir <已解包/已打补丁源码目录>
#
# 为什么是「源码构建」而不是下载 release 资产：上游仓库当前没有可下载的
# release 二进制资产，只能用固定 commit 自行构建，以保证 bin/ 里的引擎与
# SOURCE.txt 登记的提交一致（提交号变更请同步改 -Commit 与 SOURCE.txt）。
#
# 前置条件：
#   - git 在 PATH 上
#   - go  在 PATH 上（上游 go.mod 声明 go 1.24，需 go >= 1.24）
#
# 输出：
#   bin/opencode2api-win.exe   （Windows）
#   bin/opencode2api-win       （非 Windows，带执行位）
#
# 本脚本只构建、不运行引擎；不含任何密钥。
# NOTE: PS 5.1 按 ANSI 读无 BOM 的 UTF-8；本文件带 UTF-8 BOM 保存，
#       以免中文注释在 5.1 下乱码。
# ============================================================

param(
    # 固定提交（pinned）：与 SOURCE.txt 保持一致，勿随意改成 "main"。
    [string]$Commit = "1a208acbda4346e9492a6ad5266a46b70b21642f",
    [string]$Repo = "https://github.com/wbi35772/opencode2api-win.git",
    # 留空 = 按当前 OS 选择（Windows 加 .exe）。
    [string]$OutBin = "",
    # 复用已存在的源码目录（离线/重复构建时用）；不删除、不重建目录。
    [switch]$SkipClone,
    # -SkipClone 时复用的目录；留空 = third_party\opencode2api-win\worktree。
    [string]$SrcDir = ""
)

$ErrorActionPreference = "Stop"

$IsWin = [bool]($IsWindows -or ($env:OS -eq "Windows_NT"))

$Root = Split-Path -Parent $PSScriptRoot
Set-Location $Root

Write-Host "== 拉取免费层引擎 opencode2api-win =="
Write-Host "  repo   : $Repo"
Write-Host "  commit : $Commit"

function Require-Cmd {
    param([string]$Name, [string]$Hint)
    if (-not (Get-Command $Name -ErrorAction SilentlyContinue)) {
        throw "未找到 '$Name'：$Hint"
    }
}

Require-Cmd "git" "需要 git 克隆上游引擎源码（安装 Git for Windows 后重试）"
Require-Cmd "go"  "需要 Go 工具链构建引擎（上游要求 go >= 1.24，https://go.dev/dl/）"
Require-Cmd "tar" "需要 tar 解包仓库内源码快照（Git for Windows 自带 tar）"

# ---- 产物路径 ----
if (-not $OutBin) {
    $OutBin = if ($IsWin) { "bin\opencode2api-win.exe" } else { "bin/opencode2api-win" }
}
if ([System.IO.Path]::IsPathRooted($OutBin)) {
    $OutBin = [System.IO.Path]::GetFullPath($OutBin)
} else {
    $OutBin = [System.IO.Path]::GetFullPath((Join-Path $Root $OutBin))
}
$outDir = Split-Path -Parent $OutBin
if (-not (Test-Path $outDir)) { New-Item -ItemType Directory -Force -Path $outDir | Out-Null }

# ---- 1. 取源码（优先用仓库内固定快照，失败才回退 clone）----
# 外部分叉 wbi35772/opencode2api-win 已两次 404，发布链路不能再依赖它：
# 源码快照 third_party\opencode2api-win\src\opencode2api-win-1a208ac.tar.gz
# 随仓库走，解包后再套 patches\ 下的补丁。快照提交固定在 SOURCE.txt 中；
# -Commit 与之不一致时不会误用快照，而是回退 clone 并校验 HEAD。
# 默认每次新建 GUID 临时目录，绝不删除固定 TEMP 目录；-SkipClone 复用稳定
# worktree（third_party\opencode2api-win\worktree）或 -SrcDir 指定的目录。
$PinnedCommit = "1a208acbda4346e9492a6ad5266a46b70b21642f"
$SnapshotSha256 = "e675f4b68667dbc274984d7d70baf873b4cb44f42eb389c2ef933eb343fa362c"
$PatchNames = @(
    "01-registration-proxies.patch",
    "02-registrar-stats.patch",
    "03-penalty-tuning.patch",
    "04-direct-routes.patch",
    "05-anonymous-concurrency.patch",
    "06-fallback-last.patch",
    "07-request-limit.patch",
    "08-pool-lifecycle.patch",
    "09-warp-cooldown-revalidation.patch",
    "10-precheck-retry-after.patch"
)

function Invoke-Native {
    param([string]$FilePath, [string[]]$Arguments)
    $prev = $ErrorActionPreference
    $ErrorActionPreference = "Continue"
    try {
        $out = @(& $FilePath @Arguments 2>&1)
        $code = $LASTEXITCODE
    } finally {
        $ErrorActionPreference = $prev
    }
    [pscustomobject]@{
        Code   = $code
        Output = $out
        Text   = (($out | ForEach-Object { "$_" }) -join "`n")
    }
}

$script:TarBaseArgs = @()
$tarVersion = Invoke-Native -FilePath "tar" -Arguments @("--version")
if ($IsWin -and $tarVersion.Code -eq 0 -and $tarVersion.Text -match "GNU tar") {
    # Git for Windows 的 GNU tar 会把带盘符的路径当远程主机，需 --force-local。
    $script:TarBaseArgs = @("--force-local")
}

function Assert-SafeTar {
    param([string]$Archive)
    $listArgs = @()
    $listArgs += $script:TarBaseArgs
    $listArgs += @("-tzf", $Archive)
    $listed = Invoke-Native -FilePath "tar" -Arguments $listArgs
    if ($listed.Code -ne 0) {
        throw ("读取快照条目失败（tar exit {0}）：{1}" -f $listed.Code, $listed.Text)
    }
    $names = @($listed.Output | ForEach-Object { "$_" })
    if ($names.Count -eq 0) { throw "源码快照为空：$Archive" }
    foreach ($name in $names) {
        if ([string]::IsNullOrWhiteSpace($name)) { throw "快照含空路径条目" }
        if ($name.StartsWith("/") -or $name.StartsWith("\") -or $name -match '^[A-Za-z]:' -or $name.Contains("\")) {
            throw "快照含不安全路径（绝对路径/盘符/UNC/反斜杠）：$name"
        }
        $trimmed = $name.TrimEnd("/")
        if (-not $trimmed) { throw "快照含不安全路径条目：$name" }
        foreach ($seg in $trimmed.Split("/")) {
            if ($seg -eq ".." -or $seg -eq "." -or $seg -ieq ".git") {
                throw "快照含不安全路径段（.. / .git）：$name"
            }
        }
    }

    $verboseArgs = @()
    $verboseArgs += $script:TarBaseArgs
    $verboseArgs += @("-tvzf", $Archive)
    $verbose = Invoke-Native -FilePath "tar" -Arguments $verboseArgs
    if ($verbose.Code -ne 0) {
        throw ("读取快照条目类型失败（tar exit {0}）：{1}" -f $verbose.Code, $verbose.Text)
    }
    $lines = @($verbose.Output | ForEach-Object { "$_" })
    if ($lines.Count -ne $names.Count) {
        throw ("快照条目列表与详细列表数量不一致（{0} vs {1}）" -f $names.Count, $lines.Count)
    }
    foreach ($line in $lines) {
        if ($line.Length -lt 1) { throw "无法识别快照条目类型（空行）" }
        $kind = $line.Substring(0, 1)
        if ($kind -ne "-" -and $kind -ne "d") {
            throw "快照含非普通文件/目录条目（类型 '$kind'）：$line"
        }
    }
}

function Assert-Contains {
    param([string]$Path, [string]$Pattern, [string]$Message)
    if (-not (Test-Path -LiteralPath $Path -PathType Leaf)) { throw "缺少源码文件：$Path" }
    if (-not (Select-String -LiteralPath $Path -Pattern $Pattern -SimpleMatch -Quiet)) { throw $Message }
}

function Test-Marker {
    param([string]$Path, [string]$Pattern)
    (Test-Path -LiteralPath $Path -PathType Leaf) -and
        (Select-String -LiteralPath $Path -Pattern $Pattern -SimpleMatch -Quiet)
}

function Test-FinalPatched {
    param([string]$SourceDir)
    $cfg = Join-Path $SourceDir "internal\config\config.go"
    if (-not (Test-Path -LiteralPath $cfg -PathType Leaf)) { return $false }
    $cfgText = Get-Content -LiteralPath $cfg -Raw
    if (([regex]::Matches($cfgText, 'json:"registration_proxies')).Count -ne 1) { return $false }
    if (-not (Test-Marker $cfg "RegistrationProxies")) { return $false }
    if (-not (Test-Marker $cfg "MaxAnonymousConcurrency")) { return $false }
    if (-not (Test-Marker $cfg "QuotaCooldownSeconds")) { return $false }
    $warpPool = Join-Path $SourceDir "internal\warp\pool.go"
    if (-not (Test-Marker $warpPool "RegistrarStat")) { return $false }
    if (-not (Test-Marker $warpPool "status == 403 && networkAnomaly(body)")) { return $false }
    if (-not (Test-Marker $warpPool "= 5 * time.Minute")) { return $false }
    if (-not (Test-Marker $warpPool "checkQuotaStrict")) { return $false }
    if (-not (Test-Marker (Join-Path $SourceDir "internal\config\proxy.go") "func DirectNetwork")) { return $false }
    if (-not (Test-Marker (Join-Path $SourceDir "internal\gateway\pool.go") "primaryCandidate")) { return $false }
    if (-not (Test-Marker (Join-Path $SourceDir "internal\gateway\upstream.go") "acquireAnonymousRequest")) { return $false }
    if (-not (Test-Marker (Join-Path $SourceDir "internal\gateway\health.go") "warp_init_failed")) { return $false }
    if (-not (Test-Marker $warpPool "QuotaSpentError")) { return $false }
    # 10 是最后一个补丁，完成态应能通过反向校验；未知补丁或只应用到 09 的目录
    # 不会被误判为完成态。
    $patch10 = Join-Path $Root "third_party\opencode2api-win\patches\10-precheck-retry-after.patch"
    if (Test-Path -LiteralPath $patch10 -PathType Leaf) {
        Push-Location $SourceDir
        try {
            $rev10 = Invoke-Native -FilePath "git" -Arguments @("apply", "--reverse", "--check", $patch10)
        } finally {
            Pop-Location
        }
        if ($rev10.Code -ne 0) { return $false }
    }
    return $true
}

$workDir = $null
$src = $null
$sourceInfo = ""
$srcTgz = Join-Path $Root "third_party\opencode2api-win\src\opencode2api-win-1a208ac.tar.gz"

if ($SkipClone) {
    $candidate = if ($SrcDir) { $SrcDir } else { "third_party\opencode2api-win\worktree" }
    if ([System.IO.Path]::IsPathRooted($candidate)) {
        $src = [System.IO.Path]::GetFullPath($candidate)
    } else {
        $src = [System.IO.Path]::GetFullPath((Join-Path $Root $candidate))
    }
    if (-not (Test-Path -LiteralPath (Join-Path $src "go.mod") -PathType Leaf)) {
        throw ("-SkipClone 但源码目录不存在或不完整（缺 go.mod）：{0}；请先不带 -SkipClone 运行一次，或用 -SrcDir 指定" -f $src)
    }
    Write-Host "[1/3] 复用源码目录: $src"
    $sourceInfo = "reused (-SkipClone): $src"
} else {
    $workDir = Join-Path ([System.IO.Path]::GetTempPath()) ("opencode2api-win-engine-" + [guid]::NewGuid().ToString("N"))
    New-Item -ItemType Directory -Path $workDir -ErrorAction Stop | Out-Null
    $src = Join-Path $workDir "src"

    if ($Commit -eq $PinnedCommit -and (Test-Path -LiteralPath $srcTgz -PathType Leaf)) {
        Write-Host "[1/3] 校验并解包仓库内源码快照 ..."
        $actualSha = (Get-FileHash -Algorithm SHA256 -LiteralPath $srcTgz).Hash.ToLowerInvariant()
        if ($actualSha -ne $SnapshotSha256) {
            throw ("源码快照 SHA256 不匹配：期望 {0}，实际 {1}：{2}" -f $SnapshotSha256, $actualSha, $srcTgz)
        }
        Assert-SafeTar -Archive $srcTgz
        New-Item -ItemType Directory -Path $src -ErrorAction Stop | Out-Null
        $extractArgs = @()
        $extractArgs += $script:TarBaseArgs
        $extractArgs += @("-xzf", $srcTgz)
        Push-Location $src
        try {
            $extracted = Invoke-Native -FilePath "tar" -Arguments $extractArgs
        } finally {
            Pop-Location
        }
        if ($extracted.Code -ne 0) {
            throw ("解包失败（tar exit {0}）：{1}`n{2}" -f $extracted.Code, $srcTgz, $extracted.Text)
        }
        $sourceInfo = "snapshot $srcTgz sha256=$actualSha commit=$Commit"
    } else {
        if ($Commit -ne $PinnedCommit) {
            Write-Host "[1/3] -Commit 与固定快照提交不一致，回退 git clone --no-checkout ..."
        } else {
            Write-Host "[1/3] 快照缺失，回退 git clone --no-checkout ..."
        }
        Write-Host "      注意：回退需要联网，仓库可能已不可见"
        $cloned = Invoke-Native -FilePath "git" -Arguments @("clone", "--no-checkout", $Repo, $src)
        if ($cloned.Code -ne 0) {
            throw ("git clone 失败（exit {0}）：检查网络 / 仓库地址 {1}`n{2}" -f $cloned.Code, $Repo, $cloned.Text)
        }
        $checked = Invoke-Native -FilePath "git" -Arguments @("-C", $src, "checkout", $Commit)
        if ($checked.Code -ne 0) {
            throw ("git checkout {0} 失败：该提交在上游可能已不可见，请更新 SOURCE.txt 与 -Commit`n{1}" -f $Commit, $checked.Text)
        }
        $headResult = Invoke-Native -FilePath "git" -Arguments @("-C", $src, "rev-parse", "HEAD")
        if ($headResult.Code -ne 0) { throw ("git rev-parse HEAD 失败：{0}" -f $headResult.Text) }
        $headSha = $headResult.Text.Trim().ToLowerInvariant()
        if ($headSha -ne $Commit.ToLowerInvariant()) {
            throw ("clone 回退后的 HEAD（{0}）与 -Commit（{1}）不一致" -f $headSha, $Commit)
        }
        $sourceInfo = "git clone $Repo commit=$headSha"
    }
}

$goMod = Join-Path $src "go.mod"
if (-not (Test-Path -LiteralPath $goMod -PathType Leaf)) { throw "源码目录缺少 go.mod：$src" }
if (-not (Select-String -LiteralPath $goMod -Pattern '^module\s+opencode2api\s*$' -Quiet)) {
    throw "源码目录不是 opencode2api 引擎源码（go.mod 模块名不符）：$src"
}

# 在嵌套 git 工作树（例如项目内 third_party/.../worktree）里运行 git 时，
# 阻断向上发现外层仓库：否则 git apply 会把补丁路径当作仓库根相对，目标在
# 当前目录之外时静默 “Skipped patch” 并返回 0。设为 $src 的父目录后，$src
# 自身有 .git（clone 回退）仍可正常识别，快照目录则按非仓库目录应用。
$env:GIT_CEILING_DIRECTORIES = Split-Path -Parent $src

# ---- 1b. 按固定顺序应用本地补丁 + 严格校验 ----
# 上游 1a208ac 既没有 registration_proxies，也没有 per-proxy 注册统计；
# 不补的话节点池只能写 socks_udp、面板也看不到每个节点的注册成败。
# 补丁清单写死并保持 SOURCE.txt 的顺序：缺失或出现未登记补丁都直接失败，
# 不再用通配符静默忽略。每个补丁要求 forward-check→apply→reverse-check；
# 已应用过的目录只有 reverse-check 通过才跳过，否则说明源码被改过，硬失败。
$patchDir = Join-Path $Root "third_party\opencode2api-win\patches"
if (-not (Test-Path -LiteralPath $patchDir -PathType Container)) {
    throw "补丁目录不存在：$patchDir"
}
$foundPatches = @(Get-ChildItem -LiteralPath $patchDir -Filter *.patch -File | Sort-Object Name)
$foundNames = @($foundPatches | ForEach-Object { $_.Name })
$unknownPatches = @($foundNames | Where-Object { $PatchNames -notcontains $_ })
if ($unknownPatches.Count -gt 0) {
    throw ("发现未登记的补丁（拒绝静默忽略）：{0}" -f ($unknownPatches -join ", "))
}
$missingPatches = @($PatchNames | Where-Object { $foundNames -notcontains $_ })
if ($missingPatches.Count -gt 0) {
    throw ("缺少必需的补丁：{0}" -f ($missingPatches -join ", "))
}

# 补丁按顺序叠加后，01/05 的上下文会被后续补丁改写，无法在最终树上单独
# reverse-check；-SkipClone 复用“已完成态”时改用源码标记、registration_proxies
# 唯一性与 10 补丁反向校验。
$alreadyPatched = $SkipClone -and (Test-FinalPatched -SourceDir $src)
if ($alreadyPatched) {
    Write-Host "[1b/3] 复用目录已是补丁完成态（源码标记与 registration_proxies 唯一性校验通过），跳过补丁应用"
} else {
    Push-Location $src
    try {
        foreach ($patchName in $PatchNames) {
            $patchFile = Join-Path $patchDir $patchName
            $forward = Invoke-Native -FilePath "git" -Arguments @("apply", "--check", $patchFile)
            if ($forward.Code -eq 0) {
                $applied = Invoke-Native -FilePath "git" -Arguments @("apply", $patchFile)
                if ($applied.Code -ne 0) {
                    throw ("git apply 失败：{0}`n{1}" -f $patchName, $applied.Text)
                }
                $reverse = Invoke-Native -FilePath "git" -Arguments @("apply", "--reverse", "--check", $patchFile)
                if ($reverse.Code -ne 0) {
                    throw ("补丁应用后反向校验失败：{0}`n{1}" -f $patchName, $reverse.Text)
                }
                Write-Host "[1b/3] 已应用补丁: $patchName"
            } else {
                $reverse = Invoke-Native -FilePath "git" -Arguments @("apply", "--reverse", "--check", $patchFile)
                if ($reverse.Code -eq 0) {
                    Write-Host "[1b/3] 补丁已应用（反向校验通过），跳过: $patchName"
                } else {
                    throw ("补丁无法正向应用且无法反向校验，源码可能已被改过：{0}`nforward: {1}`nreverse: {2}" -f $patchName, $forward.Text, $reverse.Text)
                }
            }
        }
    } finally {
        Pop-Location
    }
}

# 补丁是否真的落到源码上：退出码不可信，按内容验（与 CI/源码断言一致）。
$cfgFile = Join-Path $src "internal\config\config.go"
Assert-Contains $cfgFile "RegistrationProxies" "补丁未生效：$cfgFile 里没有 RegistrationProxies（引擎将不认 registration_proxies）"
$cfgText = Get-Content -LiteralPath $cfgFile -Raw
$rpFieldCount = ([regex]::Matches($cfgText, 'json:"registration_proxies')).Count
if ($rpFieldCount -ne 1) {
    throw ("registration_proxies 字段应恰好出现 1 次（实际 {0} 次），疑似重复应用 01 补丁：{1}" -f $rpFieldCount, $cfgFile)
}
$warpPoolFile = Join-Path $src "internal\warp\pool.go"
Assert-Contains $warpPoolFile "RegistrarStat" "补丁未生效：$warpPoolFile 里没有 RegistrarStat（面板将看不到每节点注册成败）"
Assert-Contains $warpPoolFile "status == 403 && networkAnomaly(body)" "补丁未生效：$warpPoolFile 里没有 403 network anomaly 短冷却分类"
Assert-Contains $warpPoolFile "= 5 * time.Minute" "补丁未生效：$warpPoolFile 里没有 refillBackoffMax 5 分钟退避"
Assert-Contains (Join-Path $src "internal\config\proxy.go") "func DirectNetwork" "补丁未生效：internal\config\proxy.go 里没有 DirectNetwork"
Assert-Contains $cfgFile "MaxAnonymousConcurrency" "补丁未生效：$cfgFile 里没有 MaxAnonymousConcurrency"
Assert-Contains (Join-Path $src "internal\gateway\pool.go") "primaryCandidate" "补丁未生效：internal\gateway\pool.go 里没有 primaryCandidate"
Assert-Contains (Join-Path $src "internal\gateway\upstream.go") "acquireAnonymousRequest" "补丁未生效：internal\gateway\upstream.go 里没有 acquireAnonymousRequest"
Assert-Contains $cfgFile "QuotaCooldownSeconds" "补丁未生效：$cfgFile 里没有 QuotaCooldownSeconds（WARP 冷却配置未落盘）"
Assert-Contains $warpPoolFile "checkQuotaStrict" "补丁未生效：$warpPoolFile 里没有 checkQuotaStrict（冷却重验未生效）"
Assert-Contains (Join-Path $src "internal\gateway\health.go") "warp_init_failed" "补丁未生效：internal\gateway\health.go 里没有 warp_init_failed"
Assert-Contains $warpPoolFile "QuotaSpentError" "补丁未生效：internal\warp\pool.go 里没有 QuotaSpentError（precheck Retry-After 未生效）"

# 版本来源：快照无 .git，不调用 git rev-parse；只有 clone 回退才在上面校验 HEAD。
$sha = $Commit
if ($sourceInfo.StartsWith("git clone")) { $sha = $headSha }
Write-Host ("      来源: {0}" -f $sourceInfo)
Write-Host ("      实际提交: {0}" -f $sha)

# ---- 2. 构建（CGO 关闭：只产宿主平台二进制）----
Write-Host "[2/3] go build (CGO_ENABLED=0) ..."
# GOOS/GOARCH 取宿主值：上游引擎依赖 wireguard / gVisor 的平台实现，
# 本地脚本只负责宿主平台产物；跨平台打包由 CI 矩阵（build-release.yml）完成。
# 隔离 Go 工作区/工具链：避免从父目录读入 go.work、自动下载工具链或继承 GOFLAGS。
$env:GOWORK = "off"
$env:GOTOOLCHAIN = "local"
$env:GOFLAGS = ""
$goos = ((& go env GOOS) | Out-String).Trim()
$goarch = ((& go env GOARCH) | Out-String).Trim()
if (-not $goos -or -not $goarch) { throw "go env GOOS/GOARCH 返回空，Go 环境异常" }

# embed.rs / Go 侧按 platform_name() 解析，构建名不带平台后缀。
$binName = Split-Path -Leaf $OutBin
if ($binName -match '\.exe$') { $binName = $binName -replace '\.exe$', '' }

$supportedGo = ((& go env GOVERSION) | Out-String).Trim()
if (-not $supportedGo) { throw "go env GOVERSION 返回空，Go 环境异常" }
Push-Location $src
$env:CGO_ENABLED = "0"
$env:GOOS = $goos
$env:GOARCH = $goarch
& go build -trimpath -ldflags "-s -w" -o $binName ./cmd/opencode2api
$rc = $LASTEXITCODE
Pop-Location
if ($rc -ne 0) { throw "引擎构建失败（exit $rc）。宿主 $goos/$goarch，需 go >= 1.24" }

$built = Join-Path $src $binName
if (-not (Test-Path $built)) { throw "构建未产生产物：$built" }

# 构建元数据自检：确认嵌入的是关闭 CGO、目标平台一致的 Go 二进制，
# 并把工具链与源码基线打印出来，便于发布记录和回溯。
$buildInfo = Invoke-Native -FilePath "go" -Arguments @("version", "-m", $built)
if ($buildInfo.Code -ne 0) { throw ("go version -m 读取构建信息失败（exit {0}）：{1}" -f $buildInfo.Code, $buildInfo.Text) }
foreach ($needle in @("CGO_ENABLED=0", "GOOS=$goos", "GOARCH=$goarch")) {
    if (-not $buildInfo.Text.Contains($needle)) {
        throw ("产物构建信息缺少 {0}：{1}" -f $needle, $buildInfo.Text)
    }
}

# ---- 3. 安装到 bin/ ----
Write-Host "[3/3] 安装 -> $OutBin"
Copy-Item $built $OutBin -Force
if (-not $IsWin) {
    # 非 Windows 需要执行位；chmod 是 PS 在 Unix 上最稳的写法。
    if (Get-Command chmod -ErrorAction SilentlyContinue) {
        & chmod 755 $OutBin
    }
}
$len = (Get-Item $OutBin).Length
if ($len -lt 1048576) { throw "产物过小（$len 字节），疑似构建异常" }
$hash = "n/a"
try { $hash = (Get-FileHash -Algorithm SHA256 $OutBin).Hash } catch { }

Write-Host ""
Write-Host "== 免费层引擎就绪 =="
Write-Host ("  path   : {0}" -f $OutBin)
Write-Host ("  size   : {0:N2} MB" -f ($len / 1MB))
Write-Host ("  sha256 : {0}" -f $hash)
Write-Host ("  source : {0}" -f $sourceInfo)
Write-Host ("  commit : {0}" -f $sha)
Write-Host ("  base   : commit={0} snapshot_sha256={1}" -f $PinnedCommit, $SnapshotSha256)
Write-Host ("  go     : {0} (GOWORK=off GOTOOLCHAIN=local GOFLAGS='')" -f $supportedGo)
Write-Host ("  target : GOOS={0} GOARCH={1} CGO_ENABLED=0" -f $goos, $goarch)
Write-Host ("  patches: {0}" -f ($PatchNames -join ", "))
Write-Host "  buildinfo (go version -m):"
Write-Host ($buildInfo.Text.Trim())
Write-Host "  下一步 : 重新 cargo build（build.rs 会自动内嵌 bin/ 下的引擎）"
Write-Host "           并同步 third_party/opencode2api-win/SOURCE.txt 的 commit 号"
