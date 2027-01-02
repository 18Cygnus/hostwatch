#![cfg(target_os = "linux")]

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
