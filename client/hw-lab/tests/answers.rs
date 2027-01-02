#![cfg(target_os = "linux")]

use hw_lab::{LabHub, binary};
use hw_state::{Answer, Filter, IncidentStatus, Range, Read, Time};
use reqwest::Client;
use serde_json::Value;

async fn every_answer_is_read_from(wanted: &str) {
    let lab = LabHub::start(&binary::obtain(wanted).unwrap())
        .await
        .unwrap();
    let client = Client::new();
    let ask = async |read: Read| {
        let url = format!("{}{}", lab.url, read.path(None));
        let answer = client
            .get(&url)
            .bearer_auth(&lab.token)
            .send()
            .await
            .unwrap();
        assert!(
            answer.status().is_success(),
            "{wanted}: {url} {}",
            answer.status()
        );
        let body = answer.text().await.unwrap();
        let found = read
            .decode(&body)
            .unwrap_or_else(|| panic!("{wanted}: {read:?} {body}"));
        let sent: Value = serde_json::from_str(&body).unwrap();
        assert_eq!(
            found.rows(),
            sent["items"].as_array().map_or(0, Vec::len),
            "{wanted}: {read:?} {body}"
        );
        assert!(
            !format!("{found:?}").contains("Unknown("),
            "{wanted}: {read:?} {body}"
        );
        found
    };
    let open = IncidentStatus::Open;
    let Answer::Hosts(hosts) = ask(Read::Hosts).await else {
        panic!()
    };
    let Answer::Incidents { items, .. } = ask(Read::Active(open.clone())).await else {
        panic!()
    };
    let host = hosts
        .iter()
        .find(|host| host.name == "web-1")
        .unwrap()
        .id
        .clone();
    assert_eq!(items[0].host.as_ref().unwrap().id, host);
    let list = Filter {
        status: open,
        group: Some(hosts[0].group.id.clone()),
        search: "web".into(),
        want: 50,
    };
    for read in [
        Read::Me,
        Read::Hub,
        Read::Settings,
        Read::Events,
        Read::Counts { group: None },
        Read::Silences,
        Read::Windows,
        Read::Checks { host: None },
        Read::Checks {
            host: Some(host.clone()),
        },
        Read::Sparklines,
        Read::Series {
            host: host.clone(),
            range: Range::Hour,
            mount: Some("/".into()),
        },
        Read::HostEvents {
            host,
            since: Time(0),
        },
        Read::Incidents(list),
        Read::Incident(items[0].id.clone()),
    ] {
        ask(read).await;
    }
}

#[tokio::test]
async fn every_answer_of_the_oldest_supported_hub_is_read() {
    every_answer_is_read_from("0.1.1").await;
}

#[tokio::test]
async fn every_answer_of_the_latest_hub_is_read() {
    every_answer_is_read_from("latest").await;
}

#[tokio::test]
#[ignore = "builds main"]
async fn every_answer_of_main_is_read() {
    every_answer_is_read_from("main").await;
}
