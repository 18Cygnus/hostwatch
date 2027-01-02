#![cfg(target_os = "linux")]

use std::time::{Duration, Instant};

use hw_core::Hub;
use hw_lab::{LabHub, SERVERS, binary};
use hw_state::Status;

async fn sample_data_is_read_from(wanted: &str) {
    let lab = LabHub::start(&binary::find(wanted).unwrap()).await.unwrap();
    let hub = Hub::new(lab.url.parse().unwrap(), lab.token.clone().into()).unwrap();
    let start = Instant::now();
    loop {
        let page = hub.hosts().await.unwrap();
        for server in SERVERS {
            assert!(
                page.items.iter().any(|host| host.name == server),
                "{page:?}"
            );
        }
        let web = page
            .items
            .iter()
            .find(|host| host.name == SERVERS[0])
            .unwrap();
        if web.status == Status::Crit {
            return;
        }
        assert!(
            start.elapsed() < Duration::from_secs(40),
            "no incident on {web:?}"
        );
        tokio::time::sleep(Duration::from_millis(200)).await;
    }
}

#[tokio::test]
async fn the_oldest_supported_hub_starts_with_sample_data() {
    sample_data_is_read_from("0.1.1").await;
}

#[tokio::test]
async fn the_latest_hub_starts_with_sample_data() {
    sample_data_is_read_from("latest").await;
}
