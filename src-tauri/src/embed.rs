use anyhow::{Context, Result};
use std::fs;
use std::path::Path;

// 内嵌子程序源：按平台由 build.rs 的 cfg 选择（Windows 版 bin/*.exe；
// Linux/macOS 优先 bin/* 无扩展名，缺失时回退 .exe）。platform_name 决定
// 释放时的目标文件名——与 core/manager 的 EngineBinPath() 解析逻辑对应。
#[cfg(embed_unix_bin)]
pub const OPENCODE2API: &[u8] = include_bytes!("../../bin/opencode2api");
#[cfg(not(embed_unix_bin))]
pub const OPENCODE2API: &[u8] = include_bytes!("../../bin/opencode2api.exe");

// 免费层引擎（40080，opencode2api-win）：存在才内嵌。
// 引擎是 GPL-3.0 的**独立可执行程序**，我们只以独立进程 + HTTP 方式使用它
// （mere aggregation）：把它随主程序分发时必须同时附上 LICENSE / SOURCE.txt
// （见 third_party/opencode2api-win/）。
// 缺失不阻断编译——管理器会报「引擎未安装」，自定义源/插件（50080）不受影响。
#[cfg(all(embed_free_tier_engine, embed_unix_bin))]
pub const FREE_TIER_ENGINE: Option<&[u8]> = Some(include_bytes!("../../bin/opencode2api-win"));
#[cfg(all(embed_free_tier_engine, not(embed_unix_bin)))]
pub const FREE_TIER_ENGINE: Option<&[u8]> = Some(include_bytes!("../../bin/opencode2api-win.exe"));
#[cfg(not(embed_free_tier_engine))]
pub const FREE_TIER_ENGINE: Option<&[u8]> = None;

// 节点池内核 mihomo（GPL-3.0 独立进程）：存在才内嵌。
// 只用于把订阅节点映射成本地端口供 WARP 注册，缺失时节点池不可用、其余功能正常。
// 分发合规件见 third_party/mihomo/（LICENSE + SOURCE.txt，已进 bundle.resources）。
#[cfg(all(embed_mihomo, embed_unix_bin))]
pub const MIHOMO: Option<&[u8]> = Some(include_bytes!("../../bin/mihomo"));
#[cfg(all(embed_mihomo, not(embed_unix_bin)))]
pub const MIHOMO: Option<&[u8]> = Some(include_bytes!("../../bin/mihomo.exe"));
#[cfg(not(embed_mihomo))]
pub const MIHOMO: Option<&[u8]> = None;

/// 当前平台下子程序的文件名（Windows 带 .exe，其余平台不带）
fn platform_name(name: &str) -> String {
    if cfg!(windows) {
        format!("{}.exe", name)
    } else {
        name.to_string()
    }
}

/// 确保 bin 目录下的子程序存在且与内嵌版本一致。
/// 返回是否发生了写入（True 表示首次释放或更新）。
pub fn ensure_binaries(bin_dir: &Path) -> Result<bool> {
    fs::create_dir_all(bin_dir).with_context(|| format!("创建目录失败: {}", bin_dir.display()))?;
    let mut wrote = ensure_file(bin_dir, &platform_name("opencode2api"), OPENCODE2API)?;
    // 引擎仅在构建期找到 bin/opencode2api-win[.exe] 时释放；未内嵌时不动已有文件
    // （允许用户手工放一份引擎而无需重新编译主程序）。
    if let Some(data) = FREE_TIER_ENGINE {
        wrote |= ensure_file(bin_dir, &platform_name("opencode2api-win"), data)?;
    }
    // 节点池内核同理：未内嵌时不动用户手工放入的 mihomo。
    if let Some(data) = MIHOMO {
        wrote |= ensure_file(bin_dir, &platform_name("mihomo"), data)?;
    }
    Ok(wrote)
}

fn ensure_file(dir: &Path, name: &str, data: &[u8]) -> Result<bool> {
    let path = dir.join(name);
    // 内容级校验：仅比大小可能因不同构建恰好同长而漏更新（导致旧版残留）。
    // 已释放文件本来就要整份读入才能核对，直接逐字节比较，避免抽样哈希漏检改动。
    let need_write = match fs::read(&path) {
        Ok(existing) => !same_content(&existing, data),
        Err(_) => true,
    };
    if need_write {
        fs::write(&path, data)
            .with_context(|| format!("写入 {} 失败: {}", name, path.display()))?;
        // Unix 下释放的子程序必须可执行：fs::write 默认 0644 无执行位，
        // 直接执行会报 Permission denied（Windows 无执行位概念不受影响）。
        #[cfg(unix)]
        {
            use std::os::unix::fs::PermissionsExt;
            let mut perms = fs::metadata(&path)?.permissions();
            perms.set_mode(0o755);
            fs::set_permissions(&path, perms)?;
        }
        Ok(true)
    } else {
        Ok(false)
    }
}

/// 完整内容比较：长度不同或任一字节不同都视为需要重写。
/// 不抽样，避免中段以外被替换的同长二进制漏更新。
fn same_content(a: &[u8], b: &[u8]) -> bool {
    a == b
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn same_content_detects_same_length_change() {
        let mut a = vec![0u8; 4096];
        let b = a.clone();
        assert!(same_content(&a, &b));
        // 首/中/尾抽样区间之外的同长改动也必须被发现。
        a[1500] = 1;
        assert!(!same_content(&a, &b));
    }

    #[test]
    fn ensure_file_rewrites_same_length_changed_content() {
        let dir = std::env::temp_dir().join(format!(
            "opencode2api-embed-test-{}-{}",
            std::process::id(),
            std::time::SystemTime::now()
                .duration_since(std::time::UNIX_EPOCH)
                .unwrap()
                .as_nanos()
        ));
        fs::create_dir_all(&dir).unwrap();
        let old = vec![0u8; 4096];
        let mut new = old.clone();
        new[1500] = 1;
        fs::write(dir.join("engine.bin"), &old).unwrap();
        assert!(ensure_file(&dir, "engine.bin", &new).unwrap());
        assert_eq!(fs::read(dir.join("engine.bin")).unwrap(), new);
        assert!(!ensure_file(&dir, "engine.bin", &new).unwrap());
        let _ = fs::remove_dir_all(&dir);
    }
}
