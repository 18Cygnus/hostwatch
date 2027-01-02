use hw_state::{
    Connection, Event, Filter, Host, HostPage, IncidentStatus, Level, PresenceState, Read, Role,
    RuleKind, SecretsState, Severity, State, Status, Time, Urgency, Weekday, WindowKind, Write,
    step,
};
use serde::de::DeserializeOwned;
use serde_json::{Value, json};

const ANSWER: &str = include_str!("../../fixtures/hosts.json");
const CONTRACT: &str = include_str!("../../../spec/openapi.yaml");

fn words(path: &[&str]) -> Vec<&'static str> {
    let mut rest = CONTRACT;
    for (depth, name) in path.iter().enumerate() {
        let indent = if depth == 0 { 4 } else { 4 + 4 * depth };
        let head = format!("\n{}{name}:\n", " ".repeat(indent));
        rest = rest
            .split_once(&head)
            .unwrap_or_else(|| panic!("{path:?}"))
            .1;
    }
    let lines = rest
        .lines()
        .skip_while(|line| line.trim() != "enum:")
        .skip(1);
    lines
        .map_while(|line| line.trim_start().strip_prefix("- "))
        .map(|word| word.trim_matches('\''))
        .collect()
}

fn knows<T: DeserializeOwned + std::fmt::Debug>(path: &[&str]) {
    let words = words(path);
    assert!(words.len() > 1, "{path:?} {words:?}");
    for word in words {
        let read: T = serde_json::from_value(word.into()).unwrap();
        assert!(
            !format!("{read:?}").starts_with("Unknown"),
            "{path:?} {word}"
        );
    }
    let newer: T = serde_json::from_value("newer".into()).unwrap();
    assert_eq!(format!("{newer:?}"), r#"Unknown("newer")"#);
}

#[test]
fn every_word_of_the_contract_is_known_and_a_newer_one_is_kept() {
    knows::<Status>(&["Status"]);
    knows::<Severity>(&["Severity"]);
    knows::<Role>(&["Role"]);
    knows::<Urgency>(&["Urgency"]);
    knows::<RuleKind>(&["RuleKind"]);
    knows::<Weekday>(&["Weekday"]);
    knows::<PresenceState>(&["Presence", "state"]);
    knows::<Level>(&["HubEvent", "level"]);
    knows::<IncidentStatus>(&["Incident", "status"]);
    knows::<WindowKind>(&["MaintenanceWindow", "kind"]);
    knows::<SecretsState>(&["HubStatus", "secrets", "state"]);
}

#[test]
fn every_path_is_in_the_contract() {
    let id = || "x_1".to_string();
    let list = Filter {
        status: IncidentStatus::Ack,
        group: Some(id()),
        search: "a b&c".into(),
        want: 50,
    };
    let reads = [
        Read::Me,
        Read::Hub,
        Read::Settings,
        Read::Hosts,
        Read::Events,
        Read::Counts { group: None },
        Read::Silences,
        Read::Windows,
        Read::Checks { host: None },
        Read::Sparklines,
        Read::Series {
            host: id(),
            range: hw_state::Range::Day,
            mount: Some("/a b".into()),
        },
        Read::HostEvents {
            host: id(),
            since: Time(0),
        },
        Read::Incidents(list.clone()),
        Read::Incident(id()),
    ];
    let writes = [
        Write::Acknowledge(id()),
        Write::Resolve(id()),
        Write::Reopen(id()),
        Write::Step {
            incident: id(),
            step: 2,
            checked: true,
        },
        Write::DiskAlerts {
            host: id(),
            mount: "/".into(),
            alerts: false,
        },
    ];
    let paths = reads.iter().map(|read| ("GET", read.path(None)));
    for (method, path) in paths.chain(
        writes
            .iter()
            .map(|write| (write.request().0, write.request().1)),
    ) {
        let path = path.split('?').next().unwrap();
        let found = CONTRACT.split("\n  /").skip(1).any(|block| {
            let (route, rest) = block.split_once(':').unwrap();
            let (route, path) = (route.split('/'), path[1..].split('/'));
            let same = route.clone().count() == path.clone().count()
                && route.zip(path).all(|(a, b)| a == b || a.starts_with('{'));
            same && rest.contains(&format!("\n    {}:\n", method.to_lowercase()))
        });
        assert!(found, "{method} {path}");
    }
    let path = Read::Incidents(list).path(Some("c=1"));
    assert_eq!(
        path,
        "/api/v1/incidents?status=ack&limit=50&group_id=x_1&q=a%20b%26c&cursor=c%3D1"
    );
    assert_eq!(
        writes[3].request(),
        (
            "PUT",
            "/api/v1/incidents/x_1/runbook/2".into(),
            r#"{"checked":true}"#.into()
        )
    );
}

#[test]
fn a_host_of_a_newer_hub_keeps_what_is_known() {
    let mut page: Value = serde_json::from_str(ANSWER).unwrap();
    page["items"][0]["status"] = "draining".into();
    page["items"][0]["orbit"] = json!({ "height": 400 });
    page["items"][0]["latest"] = json!({
        "sampled_at": "2026-12-20T14:09:31.5Z",
        "disks": [{ "mount": "/", "total_bytes": 2, "used_bytes": 1, "used_pct": 50, "full_in_seconds": null }, { "mount": 7 }],
    });
    let page: HostPage = serde_json::from_value(page).unwrap();
    let host: &Host = &page.items[0];
    assert_eq!(
        (host.name.as_str(), &host.status),
        ("web-1", &Status::Unknown("draining".into()))
    );
    let latest = host.latest.as_ref().unwrap();
    assert_eq!(
        (latest.sampled_at, latest.disks.len()),
        (Time(1_797_775_771_500), 1)
    );
}

#[test]
fn nothing_happens_before_a_sign_in() {
    let mut state = State::default();
    let clock = |mono_ms| hw_state::Clock {
        mono_ms,
        wall_ms: 0,
    };
    assert_eq!(step(&mut state, Event::Tick, clock(0)), []);
    assert_eq!(step(&mut state, Event::Retry, clock(90_000)), []);
    assert_eq!(
        (state.picture().connection, state.wake_at()),
        (Connection::SignedOut, None)
    );
}
