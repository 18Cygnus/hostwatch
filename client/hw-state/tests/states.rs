use std::{collections::BTreeMap, fs, path::Path};

use hw_state::{
    Clock, Data, Effect, Event, EventRow, Held, HostRow, Incident, IncidentDetail, IncidentRow,
    Lost, PersonRow, Read, Reply, State, step, text::Zone,
};
use serde_json::{Value, json};

const FEW: &str = concat!(env!("CARGO_MANIFEST_DIR"), "/tests/states");
const STATES: &str = concat!(env!("CARGO_MANIFEST_DIR"), "/../target/states");

fn query(text: &str) -> BTreeMap<String, String> {
    let pairs = text
        .trim_start_matches('?')
        .split('&')
        .filter(|pair| *pair != "limit=200")
        .filter_map(|pair| pair.split_once('='));
    pairs
        .map(|(name, value)| (name.into(), value.into()))
        .collect()
}

fn answer<'a>(phases: &'a [Value], path: &str) -> Option<&'a Value> {
    let (path, wanted) = path.split_once('?').unwrap_or((path, ""));
    let same = |one: &&Value| {
        one["method"] == "GET"
            && one["path"] == path
            && query(one["query"].as_str().unwrap()) == query(wanted)
    };
    phases
        .iter()
        .rev()
        .find_map(|phase| phase["answers"].as_array().unwrap().iter().rfind(same))
}

fn reply(phases: &[Value], path: &str) -> Result<Reply, Lost> {
    let empty = json!({ "status": 200, "body": { "items": [], "next_cursor": null } });
    let found = answer(phases, path);
    if answer(phases, "/api/v1/me").is_none_or(|me| me["status"] == 401) {
        return Ok(Reply {
            status: 401,
            retry_after_seconds: None,
            body: String::new(),
        });
    }
    if found.is_none() && !path.contains("status=") {
        panic!("nothing was recorded for {path}");
    }
    let found = found.unwrap_or(&empty);
    let status = found["status"].as_u64().unwrap() as u16;
    Ok(Reply {
        status,
        retry_after_seconds: None,
        body: found["body"].to_string(),
    })
}

fn frames(phase: &Value, greeting: bool) -> Vec<u8> {
    let events = phase["events"].as_array().unwrap().iter();
    let wanted = events.filter(|one| (one["event"] == "hello") == greeting);
    let text = wanted.map(|one| {
        let (id, event) = (one["id"].as_str().unwrap(), one["event"].as_str().unwrap());
        format!("id: {id}\nevent: {event}\ndata: {}\n\n", one["data"])
    });
    text.collect::<String>().into_bytes()
}

fn open_app(phases: &[Value], now: i64) -> Option<Data> {
    let clock = Clock {
        mono_ms: 1_000,
        wall_ms: now,
    };
    let mut state = State::default();
    let mut effects = step(&mut state, Event::SignedIn, clock);
    let later = Clock {
        mono_ms: 1_100,
        wall_ms: now + 100,
    };
    let phase = phases.last().unwrap();
    effects.extend(step(
        &mut state,
        Event::Bytes {
            conn: 1,
            bytes: frames(phase, true),
        },
        later,
    ));
    effects.extend(step(&mut state, Event::Tick, later));
    while let Some(effect) = effects.pop() {
        if let Effect::Read { id, path } = effect {
            let reply = reply(phases, &path);
            effects.extend(step(&mut state, Event::Answered { id, reply }, later));
        }
    }
    let settled = Clock {
        mono_ms: 7_100,
        wall_ms: now + 6_100,
    };
    step(
        &mut state,
        Event::Bytes {
            conn: 1,
            bytes: frames(phase, false),
        },
        settled,
    );
    let data = state.picture().data.clone();
    assert!(data.is_none() || state.picture().skipped_rows == 0);
    data
}

fn same(ours: &Value, web: &Value) -> bool {
    match (ours, web) {
        (Value::Number(ours), Value::Number(web)) => ours.as_f64() == web.as_f64(),
        (Value::Array(ours), Value::Array(web)) => {
            ours.len() == web.len() && ours.iter().zip(web).all(|(ours, web)| same(ours, web))
        }
        (Value::Object(ours), Value::Object(web)) => {
            ours.keys().eq(web.keys()) && ours.iter().all(|(key, value)| same(value, &web[key]))
        }
        _ => ours == web,
    }
}

fn compare(name: &str, ours: impl serde::Serialize, web: &Value) {
    let ours = serde_json::to_value(ours).unwrap();
    if same(&ours, web) {
        return;
    }
    let fields = web
        .as_object()
        .into_iter()
        .flatten()
        .filter(|(key, value)| !same(&ours[key], value));
    let fields: Vec<_> = fields
        .map(|(key, value)| format!("{key}: ours {} web {value}", ours[key]))
        .collect();
    panic!(
        "{name}: {}",
        if fields.is_empty() {
            format!("ours {ours} web {web}")
        } else {
            fields.join(", ")
        }
    );
}

fn incident_by_id(data: &Data, phases: &[Value], id: &str) -> Incident {
    let detail =
        answer(phases, &format!("/api/v1/incidents/{id}")).filter(|found| found["status"] == 200);
    if let Some(found) = detail {
        let detail: IncidentDetail = serde_json::from_value(found["body"].clone()).unwrap();
        return detail.incident;
    }
    let active = data.open.items.iter().chain(&data.acknowledged.items);
    (**active.into_iter().find(|one| one.id == id).unwrap()).clone()
}

fn check_phase(name: &str, phases: &[Value]) -> [usize; 3] {
    let phase = phases.last().unwrap();
    let rows = &phase["rows"];
    if rows.is_null() {
        return [0; 3];
    }
    let now: jiff::Timestamp = phase["time"].as_str().unwrap().parse().unwrap();
    let now = now.as_millisecond();
    let data = open_app(phases, now).unwrap_or_else(|| panic!("{name}: nothing was read"));
    let zone = Zone::named(&data.settings.timezone);
    let hosts: Vec<_> = data
        .hosts
        .iter()
        .map(|host| HostRow::new(host, now, &zone))
        .collect();
    let events: Vec<_> = data
        .events
        .iter()
        .map(|event| EventRow::new(event, &zone))
        .collect();
    for (ours, web) in hosts.iter().zip(rows["hosts"].as_array().unwrap()) {
        compare(&format!("{name} {}", ours.name), ours, web);
    }
    assert_eq!(
        hosts.len(),
        rows["hosts"].as_array().unwrap().len(),
        "{name}"
    );
    compare(name, &events, &rows["events"]);
    let incidents = rows["incidents"].as_array().unwrap();
    for web in incidents {
        let id = web["id"].as_str().unwrap();
        let ours = IncidentRow::new(&incident_by_id(&data, phases, id), &data, now);
        let until = match &ours.held {
            None => Value::Null,
            Some(Held::NoEnd) => json!({ "until": null }),
            Some(Held::Until(until)) => json!({ "until": until }),
        };
        let mut web = web.clone();
        let fields = web.as_object_mut().unwrap();
        fields.remove("back");
        let held = fields.remove("held").filter(|held| held.is_object());
        let held = held.map_or(Value::Null, |held| json!({ "until": held["until"] }));
        compare(&format!("{name} {id}"), &ours, &web);
        assert_eq!(until, held, "{name} {id}");
    }
    [hosts.len(), events.len(), incidents.len()]
}

fn compare_rows(folder: &str) -> (usize, [usize; 3]) {
    let mut files: Vec<_> = fs::read_dir(Path::new(folder))
        .unwrap()
        .map(|file| file.unwrap().path())
        .collect();
    files.sort();
    let mut total = [0; 3];
    for file in &files {
        let state: Value = serde_json::from_str(&fs::read_to_string(file).unwrap()).unwrap();
        let recorded = state["phases"].as_array().unwrap();
        for last in 1..=recorded.len() {
            let found = check_phase(state["state"].as_str().unwrap(), &recorded[..last]);
            total
                .iter_mut()
                .zip(found)
                .for_each(|(sum, found)| *sum += found);
        }
    }
    (files.len(), total)
}

#[test]
fn the_rows_of_a_few_states_equal_those_of_the_web() {
    let (files, rows) = compare_rows(FEW);
    assert!(
        files == 9 && rows.iter().all(|rows| *rows > 5),
        "{files} {rows:?}"
    );
}

#[test]
#[ignore = "needs the files of `make states`"]
fn every_row_of_every_state_equals_the_row_of_the_web() {
    let (files, rows) = compare_rows(STATES);
    println!("{files} states, [hosts, events, incidents] {rows:?}");
    assert!(
        files >= 151 && rows.iter().all(|rows| *rows > 100),
        "{files} {rows:?}"
    );
}

#[test]
#[ignore = "needs the files of `make states`"]
fn every_recorded_answer_can_be_read_without_losing_a_row() {
    let mut read = 0;
    for file in fs::read_dir(Path::new(STATES)).unwrap() {
        let state: Value =
            serde_json::from_str(&fs::read_to_string(file.unwrap().path()).unwrap()).unwrap();
        for phase in state["phases"].as_array().unwrap() {
            for answer in phase["answers"].as_array().unwrap() {
                let id = || {
                    answer["path"]
                        .as_str()
                        .unwrap()
                        .split('/')
                        .nth(4)
                        .unwrap_or_default()
                        .to_string()
                };
                let of = match answer["operation"].as_str().unwrap_or_default() {
                    "getMe" => Read::Me,
                    "getHubStatus" => Read::Hub,
                    "getHubSettings" => Read::Settings,
                    "listHosts" => Read::Hosts,
                    "listEvents" => Read::Events,
                    "getIncidentCounts" => Read::Counts { group: None },
                    "listIncidents" => Read::Active(hw_state::IncidentStatus::Open),
                    "listSilences" => Read::Silences,
                    "listMaintenanceWindows" => Read::Windows,
                    "listChecks" => Read::Checks { host: None },
                    "getHostSparklines" => Read::Sparklines,
                    "getHostSeries" => Read::Series {
                        host: id(),
                        range: hw_state::Range::Day,
                        mount: None,
                    },
                    "getIncident" => Read::Incident(id()),
                    _ => continue,
                };
                if answer["status"] != 200 || answer["method"] != "GET" {
                    continue;
                }
                let sent = answer["body"]["items"].as_array().map_or(0, Vec::len);
                let found = of.decode(&answer["body"].to_string());
                let found = found
                    .unwrap_or_else(|| panic!("{}: {of:?} {}", state["state"], answer["body"]));
                assert_eq!(found.rows(), sent, "{}: {of:?}", state["state"]);
                read += 1;
            }
        }
    }
    assert!(read > 1_000, "{read}");
}

#[test]
fn a_person_is_shown_by_the_first_letters_of_two_names() {
    let user = json!({ "id": "usr_1", "email": "a@example.test", "display_name": " ada  king lovelace", "role": "admin" });
    let row = PersonRow::new(&serde_json::from_value(user).unwrap());
    assert_eq!(
        (row.name.as_str(), row.initials.as_str()),
        (" ada  king lovelace", "AK")
    );
}
