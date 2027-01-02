#[path = "worlds/hub.rs"]
#[allow(dead_code)]
mod hub;

use std::{collections::BTreeMap, sync::Arc};

use hub::{Hub, stamp};
use hw_state::{
    Clock, Data, Effect, Event, Held, HostRow, Incident, IncidentEvent, IncidentRow, Reply, State,
    Status, step, text::Zone, timeline,
};
use serde_json::{Value, json};

const NOW: i64 = 1_798_891_200_000;
const GIB: u64 = 1 << 30;

fn minutes_ago(minutes: i64) -> String {
    stamp(NOW - minutes * 60_000)
}

fn with(mut base: Value, more: Value) -> Value {
    base.as_object_mut()
        .unwrap()
        .extend(more.as_object().unwrap().clone());
    base
}

fn read<T: serde::de::DeserializeOwned>(value: Value) -> T {
    serde_json::from_value(value).unwrap()
}

fn host(more: Value) -> Value {
    let base = json!({
        "id": "hst_1", "name": "web-1", "group": { "id": "grp_1", "name": "g" }, "status": "ok", "paused": false, "open_incident_count": 0,
        "presence": { "state": "online", "last_seen_at": minutes_ago(0) }, "latest": null, "created_at": minutes_ago(0),
    });
    with(base, more)
}

fn incident(kind: &str, more: Value) -> Incident {
    let base = json!({
        "id": "inc_1", "rule": { "id": "rul_1", "name": "r", "kind": kind }, "urgency": "wake", "severity": "crit", "status": "open",
        "title": "t", "lede": "l", "opened_at": minutes_ago(90), "host": { "id": "hst_1", "name": "web-1" }, "check": { "id": "chk_1", "name": "Site" },
    });
    read(with(base, more))
}

fn data() -> Data {
    let mut hub = Hub::new();
    hub.page = 200;
    let mut state = State::default();
    let clock = |mono_ms| Clock {
        mono_ms,
        wall_ms: NOW,
    };
    step(&mut state, Event::SignedIn, clock(0));
    for effect in step(&mut state, Event::Tick, clock(100)) {
        if let Effect::Read { id, path } = effect {
            let (status, body) = hub.answer(&path);
            let reply = Ok(Reply {
                status,
                retry_after_seconds: None,
                body,
            });
            step(&mut state, Event::Answered { id, reply }, clock(100));
        }
    }
    let data = state.picture().data.clone();
    data.unwrap_or_else(|| panic!("{:?}", state.picture()))
}

fn says(incident: Incident, host: Option<Value>, result: Option<Value>) -> (String, String) {
    let mut data = data();
    data.hosts = Arc::new(
        host.into_iter()
            .map(|one| Arc::new(read(self::host(one))))
            .collect(),
    );
    let results: BTreeMap<_, _> = result
        .into_iter()
        .map(|one| ("chk_1".to_string(), read(one)))
        .collect();
    data.results = Arc::new(results);
    let row = IncidentRow::new(&incident, &data, NOW);
    let now = row.said.map(|now| format!("{}|{}|{}", now.0, now.1, now.2));
    (now.unwrap_or_default(), row.short.unwrap_or_default())
}

fn reading(value: f64, minutes: i64) -> Value {
    json!({ "metric_key": "cpu", "threshold": 90, "current_value": value, "current_at": minutes_ago(minutes) })
}

#[test]
fn an_incident_says_the_newest_reading() {
    let metric = "metric_threshold";
    let sampled = |minutes| {
        Some(json!({ "latest": { "sampled_at": minutes_ago(minutes), "cpu_pct": 50.44 } }))
    };
    let opened = |value: &str| format!("|when it opened, now |{value}");
    assert_eq!(
        says(incident(metric, reading(91.0, 1)), sampled(2), None),
        (opened("91%"), "CPU 91%".into())
    );
    assert_eq!(
        says(incident(metric, reading(91.0, 1)), sampled(0), None),
        (opened("50.4%"), "CPU 50.4%".into())
    );
    let near = with(reading(89.96, 1), json!({ "clear_threshold": 80 }));
    assert_eq!(
        says(incident(metric, near), None, None),
        (opened("89.96%"), "CPU 89.96%".into())
    );
    let disk = json!({ "metric_key": "disk", "mount": "/srv", "current_value": 80, "current_at": minutes_ago(3) });
    let disks = json!([{ "mount": "/srv", "total_bytes": 1, "used_bytes": 1, "used_pct": 81.25, "full_in_seconds": null }]);
    let latest = Some(json!({ "latest": { "sampled_at": minutes_ago(1), "disks": disks } }));
    assert_eq!(
        says(incident("disk_forecast", disk), latest, None),
        (",|now |81.3% used".into(), "disk /srv 81.3%".into())
    );
}

#[test]
fn a_reading_without_news_is_the_last_one() {
    let metric = "metric_threshold";
    let (said, short) = says(incident(metric, reading(91.0, 4)), None, None);
    assert_eq!(
        (said.as_str(), short.as_str()),
        ("|when it opened, last read |91%", "CPU last read 91%")
    );
    let memory = with(
        reading(9.0, 1),
        json!({ "metric_key": "mem_available", "threshold": 10 }),
    );
    let offline = Some(json!({ "presence": { "state": "offline" } }));
    let (said, short) = says(incident(metric, memory), offline, None);
    assert_eq!(
        (said.as_str(), short.as_str()),
        (
            "|when it opened, last read |9%",
            "last read 9% memory available"
        )
    );
    let (said, short) = says(
        incident(metric, json!({ "metric_key": "mem_available" })),
        None,
        None,
    );
    assert_eq!((said.as_str(), short.as_str()), ("", "no memory reading"));
}

#[test]
fn a_silent_server_and_a_check_say_what_changed() {
    let at = |minutes| json!({ "current_at": minutes_ago(minutes) });
    let pair = |said: &str, short: &str| (said.to_string(), short.to_string());
    let online = Some(json!({}));
    assert_eq!(
        says(incident("host_offline", at(50)), online, None),
        pair(",|now |reporting again", "reporting again")
    );
    let silent =
        Some(json!({ "presence": { "state": "offline", "last_seen_at": minutes_ago(45) } }));
    assert_eq!(
        says(incident("host_offline", at(50)), silent, None),
        pair(",|silent for |45 min", "")
    );
    let result = |more: Value| {
        Some(with(
            json!({ "ts": minutes_ago(1), "ok": true, "latency_ms": 42 }),
            more,
        ))
    };
    let failing = || with(at(5), json!({ "current_value": 3 }));
    assert_eq!(
        says(incident("check_failing", at(5)), None, result(json!({}))),
        pair(",|now |passing again", "Site passing again")
    );
    assert_eq!(
        says(
            incident("check_failing", failing()),
            None,
            result(json!({ "ok": false }))
        ),
        pair("", "")
    );
    assert_eq!(
        says(
            incident("cert_expiry", failing()),
            None,
            result(json!({ "tls_days_left": 1 }))
        ),
        pair(",||1 day left", "")
    );
    let expired = || with(at(5), json!({ "current_value": -1 }));
    assert_eq!(
        says(incident("cert_expiry", expired()), None, None),
        pair(",||expired", "")
    );
    let title = with(
        expired(),
        json!({ "title": "Site certificate has expired" }),
    );
    assert_eq!(
        says(incident("cert_expiry", title), None, None),
        pair("", "")
    );
    let resolved = with(
        failing(),
        json!({ "status": "resolved", "resolved_at": minutes_ago(1) }),
    );
    assert_eq!(
        says(incident("check_failing", resolved), None, None),
        pair("", "")
    );
}

fn held(silences: Value, windows: Value) -> Option<Held> {
    let mut data = data();
    let mut settings = (*data.settings).clone();
    settings.timezone = "America/New_York".into();
    data.settings = Arc::new(settings);
    data.hosts = Arc::new(vec![Arc::new(read(host(json!({}))))]);
    let silence = json!({ "id": "sil_1", "starts_at": minutes_ago(90), "active": true });
    let silences = silences
        .as_array()
        .unwrap()
        .iter()
        .map(|more| read(with(silence.clone(), more.clone())));
    data.silences = Arc::new(silences.collect());
    let window = json!({
        "id": "mnt_1", "name": "w", "kind": "weekly", "enabled": true, "active_now": true, "weekdays": ["sat"], "start_time": "06:00", "duration_minutes": 120,
        "affects": { "rules": "*", "hosts": "*" }, "next_runs": [{ "starts_at": "2027-01-02T11:00:00Z", "ends_at": "2027-01-02T13:00:00Z" }],
    });
    let windows = windows
        .as_array()
        .unwrap()
        .iter()
        .map(|more| read(with(window.clone(), more.clone())));
    data.windows = Arc::new(windows.collect());
    let incident = incident("host_offline", json!({ "check": null }));
    IncidentRow::new(&incident, &data, NOW).held
}

fn until(time: &str) -> Option<Held> {
    Some(Held::Until(
        time.parse::<jiff::Timestamp>().unwrap().as_millisecond(),
    ))
}

#[test]
fn a_mute_holds_what_it_names_until_it_ends() {
    let ends = "2027-01-02T14:00:00Z";
    assert_eq!(held(json!([{ "ends_at": ends }]), json!([])), until(ends));
    assert_eq!(
        held(json!([{ "ends_at": "2027-01-02T11:59:00Z" }]), json!([])),
        None
    );
    assert_eq!(
        held(
            json!([{ "ends_at": ends, "rule": { "id": "rul_2", "name": "r" } }]),
            json!([])
        ),
        None
    );
    assert_eq!(
        held(
            json!([{ "ends_at": ends, "incident_id": "inc_2" }]),
            json!([])
        ),
        None
    );
    assert_eq!(
        held(json!([{ "ends_at": "2027-01-02T12:30:00Z" }]), json!([{}])),
        until("2027-01-02T13:00:00Z")
    );
}

#[test]
fn a_window_holds_its_rules_servers_and_groups() {
    let one = until("2027-01-02T13:00:00Z");
    let in_group = |group: &str| json!([{ "affects": { "rules": ["rul_1"], "hosts": [], "groups": [group] } }]);
    assert_eq!(held(json!([]), json!([{ "enabled": false }])), None);
    assert_eq!(
        (
            held(json!([]), in_group("grp_1")),
            held(json!([]), in_group("grp_2"))
        ),
        (one, None)
    );
    assert_eq!(
        held(
            json!([]),
            json!([{ "affects": { "rules": ["rul_2"], "hosts": "*" } }])
        ),
        None
    );
    let later = json!([{ "next_runs": [{ "starts_at": "2027-01-02T12:30:00Z", "ends_at": "2027-01-02T13:00:00Z" }] }]);
    assert_eq!(held(json!([]), later), None);
}

#[test]
fn windows_that_touch_are_one() {
    let days = ["sat", "sun", "mon", "tue", "wed", "thu", "fri"];
    assert_eq!(
        held(
            json!([]),
            json!([{ "weekdays": days, "duration_minutes": 1_440 }])
        ),
        Some(Held::NoEnd)
    );
    let endless = json!([{ "duration_minutes": i64::MAX }]);
    assert_eq!(held(json!([]), endless), Some(Held::NoEnd));
    let run = json!([{ "starts_at": "2027-01-02T07:30:00Z", "ends_at": "2027-01-03T07:30:00Z" }]);
    let three = json!([{ "weekdays": days[..3], "start_time": "02:30", "duration_minutes": 1_440, "next_runs": run }]);
    assert_eq!(held(json!([]), three), until("2027-01-05T07:30:00Z"));
}

fn lines(events: &[(&str, &str, &str)]) -> Vec<String> {
    let event = |(kind, text, by): &(&str, &str, &str)| -> IncidentEvent {
        read(
            json!({ "id": "e", "ts": minutes_ago(1), "type": kind, "text": text, "actor": { "id": by, "display_name": by }, "actor_label": by }),
        )
    };
    let events: Vec<_> = events.iter().map(event).collect();
    timeline(&events)
        .into_iter()
        .map(|line| line.text)
        .collect()
}

#[test]
fn ticks_of_one_person_become_one_line() {
    let (on, off) = ("runbook_checked", "runbook_unchecked");
    let many = [
        (on, "Step 3 checked", "Ada"),
        (on, "Step 1 checked", "Ada"),
        (off, "Step 2 unchecked", "Ada"),
    ];
    assert_eq!(
        lines(&many),
        ["Steps 1, 3 checked, step 2 unchecked by Ada"]
    );
    let (one, undone) = (
        (on, "Step 1 checked", "Ada"),
        (off, "Step 1 unchecked", "Ada"),
    );
    assert!(lines(&[undone, one]).is_empty());
    assert_eq!(
        lines(&[one, undone, one, (on, "Step 2 checked", "Ada")]),
        ["Steps 1, 2 checked by Ada"]
    );
    let apart = [
        one,
        (on, "Step 2 checked", "Sam"),
        ("note", "Hello", "Sam"),
        one,
    ];
    assert_eq!(
        lines(&apart),
        [
            "Step 1 checked",
            "Step 2 checked",
            "Hello",
            "Step 1 checked"
        ]
    );
}

fn row(more: Value, zone: &str) -> HostRow {
    HostRow::new(&read(host(more)), NOW, &Zone::named(zone))
}

fn disks(disks: &[(&str, u64, Option<u64>)], worst: &str, off: &[&str]) -> (Vec<String>, String) {
    let disk = |(mount, pct, full): &(&str, u64, Option<u64>)| json!({ "mount": mount, "total_bytes": 100 * GIB, "used_bytes": pct * GIB, "used_pct": pct, "full_in_seconds": full, "file_manager": *mount == "/x" });
    let disks: Vec<_> = disks.iter().map(disk).collect();
    let latest = json!({ "sampled_at": minutes_ago(0), "disks": disks, "disk_worst_mount": worst, "disk_used_bytes": 50 * GIB, "disk_total_bytes": 100 * GIB });
    let row = row(json!({ "latest": latest, "alerts_off_mounts": off }), "UTC");
    (
        row.disks.into_iter().map(|disk| disk.name).collect(),
        row.disk_hint,
    )
}

#[test]
fn the_disks_that_matter_are_listed() {
    let names = |names: &[&str]| {
        names
            .iter()
            .map(|name| name.to_string())
            .collect::<Vec<_>>()
    };
    let root = ("/", 50, None);
    assert_eq!(
        disks(&[root, ("/boot", 90, None)], "/boot", &[]),
        (names(&["/", "/boot"]), "/boot · 50 of 100 GB".into())
    );
    assert_eq!(
        disks(&[root, ("/boot", 60, None)], "/boot", &[]),
        (names(&["/"]), "/ · 50 of 100 GB".into())
    );
    assert_eq!(
        disks(&[root, ("/boot", 20, None)], "/", &[]),
        (names(&[]), "/ · 50 of 100 GB".into())
    );
    assert_eq!(
        disks(&[("/", 50, Some(0))], "/", &["/"]),
        (
            names(&["/"]),
            "/ · 50 of 100 GB · almost no space left".into()
        )
    );
    let filling = [root, ("/srv", 60, Some(86_400)), ("/x", 60, Some(3_600))];
    assert_eq!(
        disks(&filling, "/", &[]),
        (
            names(&["/", "/srv", "x"]),
            "/ · 50 of 100 GB · /srv full in ~24 hours".into()
        )
    );
    assert!(
        disks(&[("/", 50, Some(2_592_000))], "/", &[])
            .1
            .ends_with("full in ~30 days")
    );
    assert!(
        disks(&[("/", 50, Some(2_592_001))], "/", &[])
            .1
            .ends_with("100 GB")
    );
}

#[test]
fn a_server_that_is_not_judged_says_why_and_since_when() {
    let seen = |minutes| {
        let presence = json!({ "state": "offline", "last_seen_at": minutes_ago(minutes), "clock_skewed": true, "clock_skew_ms": -700_000 });
        row(
            json!({ "status": "pending", "status_reason": "No internet.", "presence": presence }),
            "Asia/Jakarta",
        )
    };
    let last = [1_439, 1_440, 525_600, 525_601].map(|minutes| seen(minutes).last_report);
    assert_eq!(
        last,
        [
            "19:01:00",
            "1 Jan 19:00:00",
            "2 Jan 19:00:00",
            "2 Jan 2026 18:59:00"
        ]
    );
    let row = seen(1_440);
    assert_eq!(
        (row.note.as_str(), row.silent_for.as_str(), row.alert),
        ("No internet.", "1 d", None)
    );
    let skew = row.skew.unwrap();
    assert_eq!(
        (skew.ahead, skew.by.as_str(), skew.refused, row.status),
        (false, "11 min", false, Status::Pending)
    );
}
