#![cfg(target_os = "linux")]

use std::{
    fs,
    io::{BufRead, BufReader},
    process::{Command, Stdio},
    thread::sleep,
    time::Duration,
};

use hw_core::Hub;
use hw_lab::{LabHub, SERVERS, binary};
use hw_state::Status;

async fn sample_data_is_read_from(wanted: &str) {
    let lab = LabHub::start(&binary::obtain(wanted).unwrap())
        .await
        .unwrap();
    let hub = Hub::new(lab.url.parse().unwrap(), lab.token.clone().into()).unwrap();
    let hosts = hub.hosts().await.unwrap().items;
    let mut names: Vec<_> = hosts.iter().map(|host| host.name.as_str()).collect();
    names.sort();
    assert_eq!(names, ["backup-1", "db-1", "web-1"]);
    let web = hosts.iter().find(|host| host.name == SERVERS[0]).unwrap();
    assert_eq!(web.status, Status::Crit);
}

#[tokio::test]
async fn the_oldest_supported_hub_starts_with_sample_data() {
    sample_data_is_read_from("0.1.1").await;
}

#[tokio::test]
async fn the_latest_hub_starts_with_sample_data() {
    sample_data_is_read_from("latest").await;
}

fn processes_with(argument: &str) -> usize {
    let processes = fs::read_dir("/proc").unwrap().flatten();
    let lines = processes.filter_map(|process| fs::read(process.path().join("cmdline")).ok());
    lines
        .filter(|line| String::from_utf8_lossy(line).contains(argument))
        .count()
}

#[test]
fn a_killed_lab_leaves_no_process_and_ignores_the_settings_of_a_real_hub() {
    let folder = tempfile::tempdir().unwrap();
    let mut lab = Command::new(env!("CARGO_BIN_EXE_hwc"))
        .args(["hub", "latest"])
        .env("HOSTWATCH_MASTER_KEY", "of-a-real-hub")
        .env("TMPDIR", folder.path())
        .stdout(Stdio::piped())
        .spawn()
        .unwrap();
    let mut printed = BufReader::new(lab.stdout.take().unwrap()).lines();
    let first = printed.next().unwrap().unwrap();
    let url = first.strip_prefix("url").unwrap().trim();
    assert_eq!(processes_with(url), 1 + SERVERS.len());
    lab.kill().unwrap();
    lab.wait().unwrap();
    for _ in 0..50 {
        if processes_with(url) == 0 {
            return;
        }
        sleep(Duration::from_millis(100));
    }
    panic!("{} processes of the lab are left", processes_with(url));
}
