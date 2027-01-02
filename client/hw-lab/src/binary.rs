use std::{
    fs,
    path::{Path, PathBuf},
    process::Command,
};

use anyhow::{Context, Result, bail, ensure};

const RELEASES: &str = "https://github.com/18Cygnus/hostwatch/releases";
const CACHE: &str = concat!(env!("CARGO_MANIFEST_DIR"), "/../target/hubs");

pub fn find(wanted: &str) -> Result<PathBuf> {
    match wanted {
        "main" => build_main(),
        "latest" => download(&latest()?),
        version if version.starts_with(|first: char| first.is_ascii_digit()) => download(version),
        path => fs::canonicalize(path)
            .with_context(|| format!("{path} is not a version, latest, main or a file")),
    }
}

fn run(command: &mut Command) -> Result<String> {
    let output = command.output().with_context(|| format!("{command:?}"))?;
    ensure!(
        output.status.success(),
        "{command:?}: {}",
        String::from_utf8_lossy(&output.stderr)
    );
    Ok(String::from_utf8(output.stdout)?)
}

fn latest() -> Result<String> {
    let url = run(Command::new("curl")
        .args([
            "-fsSLI",
            "--retry",
            "3",
            "-o",
            "/dev/null",
            "-w",
            "%{url_effective}",
        ])
        .arg(format!("{RELEASES}/latest")))?;
    let (_, version) = url
        .rsplit_once("/tag/v")
        .with_context(|| format!("no release at {url}"))?;
    Ok(version.into())
}

fn download(version: &str) -> Result<PathBuf> {
    let binary = Path::new(CACHE).join(version).join("hw");
    if binary.exists() {
        return Ok(binary);
    }
    let arch = match std::env::consts::ARCH {
        "x86_64" => "amd64",
        "aarch64" => "arm64",
        other => bail!("no hub is released for {other}"),
    };
    fs::create_dir_all(CACHE)?;
    let folder = tempfile::tempdir_in(CACHE)?;
    let archive = folder.path().join("release.tar.gz");
    run(Command::new("curl")
        .args(["-fsSL", "--retry", "3", "-o"])
        .arg(&archive)
        .arg(format!(
            "{RELEASES}/download/v{version}/hostwatch_{version}_linux_{arch}.tar.gz"
        )))?;
    run(Command::new("tar")
        .arg("-xzf")
        .arg(&archive)
        .arg("-C")
        .arg(folder.path())
        .arg("hw"))?;
    fs::create_dir_all(binary.with_file_name(""))?;
    fs::rename(folder.path().join("hw"), &binary)?;
    Ok(binary)
}

fn build_main() -> Result<PathBuf> {
    let folder = Path::new(CACHE).join("main");
    fs::create_dir_all(&folder)?;
    let folder = fs::canonicalize(folder)?;
    run(Command::new("go")
        .args(["install", "github.com/18cygnus/hostwatch/cmd/hw@main"])
        .env("GOBIN", &folder)
        .env("GOPRIVATE", "github.com/18cygnus/hostwatch")
        .env("CGO_ENABLED", "0"))?;
    Ok(folder.join("hw"))
}
