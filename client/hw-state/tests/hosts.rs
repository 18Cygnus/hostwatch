use hw_state::{Host, HostPage, Status};

const ANSWER: &str = include_str!("../../fixtures/hosts.json");
const CONTRACT: &str = include_str!("../../../spec/openapi.yaml");

#[test]
fn a_host_is_read_from_an_answer_of_the_hub() {
    let page: HostPage = serde_json::from_str(ANSWER).unwrap();
    assert_eq!(
        page,
        HostPage {
            items: vec![Host {
                id: "hst_01JFD3X8Q4M2K9Z7V5T1R6N0BC".into(),
                name: "web-1".into(),
                status: Status::Warn,
            }],
            next_cursor: None,
        }
    );
}

#[test]
fn a_status_of_a_newer_hub_does_not_lose_the_host() {
    let newer = ANSWER.replace(r#""warn""#, r#""draining""#);
    let page: HostPage = serde_json::from_str(&newer).unwrap();
    assert_eq!(page.items[0].status, Status::Unknown("draining".into()));
}

#[test]
fn every_status_of_the_contract_is_known() {
    let (_, schema) = CONTRACT.split_once("\n    Status:\n").unwrap();
    let values: Vec<&str> = schema
        .lines()
        .skip_while(|line| line.trim() != "enum:")
        .skip(1)
        .map_while(|line| line.strip_prefix("      - "))
        .collect();
    assert!(values.contains(&"ok"), "{values:?}");
    for value in values {
        let status: Status = serde_json::from_value(value.into()).unwrap();
        assert!(!matches!(status, Status::Unknown(_)), "{value}");
    }
}
