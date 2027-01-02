#[path = "worlds/hub.rs"]
#[allow(dead_code)]
mod hub;

use std::sync::Arc;

use hub::{Hub, START};
use hw_state::{
    Answer, Clock, Connection, Effect, Event, Filter, IncidentStatus, Lost, Notice, Outcome, Part,
    Picture, Range, Reply, Screen, State, Subject, Write, step,
};
use serde_json::json;

struct Desk {
    state: State,
    hub: Hub,
    now: u64,
    slept: i64,
    answers: bool,
    streams: bool,
    conn: u32,
    did: Vec<(u64, Effect)>,
}

impl Desk {
    fn signed_out() -> Self {
        let state = State::default();
        let mut hub = Hub::new();
        hub.page = 200;
        Self {
            state,
            hub,
            now: 0,
            slept: 0,
            answers: true,
            streams: true,
            conn: 0,
            did: vec![],
        }
    }

    fn live() -> Self {
        let mut desk = Self::signed_out();
        desk.tell(Event::SignedIn);
        desk.run(1_000);
        assert_eq!(desk.connection(), Connection::Live);
        desk.did.clear();
        desk
    }

    fn picture(&self) -> Arc<Picture> {
        self.state.picture()
    }

    fn connection(&self) -> Connection {
        self.picture().connection
    }

    fn tell(&mut self, event: Event) {
        let wall_ms = START + self.now as i64 + self.slept;
        let effects = step(
            &mut self.state,
            event,
            Clock {
                mono_ms: self.now,
                wall_ms,
            },
        );
        self.hub.now = wall_ms;
        for effect in effects {
            self.did.push((self.now, effect.clone()));
            match effect {
                Effect::OpenStream {
                    conn,
                    last_event_id,
                } => {
                    self.conn = conn;
                    if self.streams {
                        let seen = last_event_id.map(|id| id.parse().unwrap());
                        let (mut text, cursor) = self.hub.greet(seen);
                        text.extend(self.hub.after(cursor).into_iter().map(|(_, text)| text));
                        self.say(&text);
                    }
                }
                Effect::Read { id, path } if self.answers => {
                    let (status, body) = self.hub.answer(&path);
                    self.reply(id, status, body);
                }
                _ => {}
            }
        }
    }

    fn reply(&mut self, id: u32, status: u16, body: String) {
        let reply = Ok(Reply {
            status,
            retry_after_seconds: None,
            body,
        });
        self.tell(Event::Answered { id, reply });
    }

    fn say(&mut self, text: &str) {
        self.tell(Event::Bytes {
            conn: self.conn,
            bytes: text.as_bytes().to_vec(),
        });
    }

    fn publish(&mut self, change: impl FnOnce(&mut Hub)) {
        let before = self.hub.last;
        change(&mut self.hub);
        for (_, text) in self.hub.after(before) {
            self.say(&text);
        }
    }

    fn cut(&mut self, status: Option<u16>, retry_after_seconds: Option<u64>) {
        self.tell(Event::StreamEnded {
            conn: self.conn,
            status,
            retry_after_seconds,
        });
    }

    fn run(&mut self, ms: u64) {
        let end = self.now + ms;
        while let Some(at) = self.state.wake_at().filter(|at| *at <= end) {
            self.now = at.max(self.now);
            self.tell(Event::Tick);
        }
        self.now = end;
        self.tell(Event::Tick);
    }

    fn sleep(&mut self, ms: i64) {
        self.slept += ms;
        self.tell(Event::Tick);
    }

    fn opened(&self) -> Vec<u64> {
        let opens = self
            .did
            .iter()
            .filter(|(_, effect)| matches!(effect, Effect::OpenStream { .. }));
        opens.map(|(at, _)| *at).collect()
    }

    fn reads(&self, of: &str) -> Vec<u64> {
        let reads = self
            .did
            .iter()
            .filter(|(_, effect)| matches!(effect, Effect::Read { path, .. } if path.contains(of)));
        reads.map(|(at, _)| *at).collect()
    }

    fn writes(&self) -> Vec<u32> {
        let writes = self.did.iter().filter_map(|(_, effect)| match effect {
            Effect::Write { id, .. } => Some(*id),
            _ => None,
        });
        writes.collect()
    }

    fn outcomes(&self) -> Vec<Outcome> {
        let acted = self.did.iter().filter_map(|(_, effect)| match effect {
            Effect::Acted { outcome, .. } => Some(outcome.clone()),
            _ => None,
        });
        acted.collect()
    }

    fn notices(&self) -> Vec<String> {
        let notices = self.did.iter().filter_map(|(_, effect)| match effect {
            Effect::Notify(Notice::Incident(one)) => {
                Some(format!("{} {}", one.id, one.notify_count))
            }
            Effect::Notify(Notice::Summary { incidents }) => {
                let ids: Vec<_> = incidents.iter().map(|one| one.id.as_str()).collect();
                Some(format!("summary {}", ids.join(" ")))
            }
            Effect::Withdraw(Subject::Incident(id)) => Some(format!("-{id}")),
            Effect::Withdraw(Subject::Summary) => Some("-summary".into()),
            _ => None,
        });
        notices.collect()
    }

    fn show(&mut self, screen: Screen) {
        self.tell(Event::Show(Some(screen)));
    }

    fn part(&self, part: Part) -> Option<Arc<Answer>> {
        let picture = self.picture();
        picture
            .view
            .as_ref()?
            .parts
            .get(&part)
            .map(|(_, answer)| answer.clone())
    }
}

fn host(id: &str, range: Range) -> Screen {
    Screen::Host {
        id: id.into(),
        range,
        mount: None,
    }
}

fn inbox(status: IncidentStatus, open: Option<&str>) -> Screen {
    let list = Filter {
        status,
        group: None,
        search: String::new(),
        want: 50,
    };
    Screen::Incidents {
        list,
        open: open.map(Into::into),
    }
}

#[test]
fn s1_the_stream_is_opened_first_and_the_read_waits_for_its_greeting() {
    let mut desk = Desk::signed_out();
    desk.streams = false;
    desk.tell(Event::SignedIn);
    desk.run(99);
    assert_eq!((desk.opened(), desk.reads("")), (vec![0], vec![]));
    desk.run(1);
    assert_eq!(desk.reads("/hosts"), [100], "{:?}", desk.did);
    let mut desk = Desk::signed_out();
    desk.tell(Event::SignedIn);
    assert_eq!(desk.reads("/hosts"), [0]);
}

#[test]
fn s6_a_new_connection_says_what_was_seen_last() {
    let mut desk = Desk::live();
    desk.publish(|hub| hub.publish("something.new", json!({})));
    let last = desk.hub.last.to_string();
    desk.cut(None, None);
    desk.run(1_000);
    assert!(desk.did.contains(&(
        2_000,
        Effect::OpenStream {
            conn: 2,
            last_event_id: Some(last)
        }
    )));
}

#[test]
fn s8_and_s9_a_silent_or_refused_stream_is_tried_again_ever_later() {
    let mut desk = Desk::live();
    desk.streams = false;
    desk.cut(None, None);
    desk.run(80_000);
    assert_eq!(desk.opened(), [2_000, 14_000, 28_000, 46_000, 72_000]);
    desk.did.clear();
    desk.cut(Some(429), Some(45));
    desk.cut(None, None);
    desk.run(45_000);
    assert_eq!(desk.opened(), [126_000]);
    desk.did.clear();
    desk.cut(Some(503), Some(86_400));
    desk.run(60_000);
    assert_eq!(desk.opened(), [186_000]);
}

#[test]
fn s10_the_pauses_start_again_only_after_ten_good_seconds() {
    let mut desk = Desk::live();
    for _ in 0..3 {
        desk.cut(None, None);
        desk.run(8_000);
    }
    assert_eq!(desk.opened(), [2_000, 11_000, 21_000]);
    desk.run(9_000);
    desk.did.clear();
    desk.cut(None, None);
    desk.run(5_000);
    assert_eq!(desk.opened(), [35_000]);
}

#[test]
fn s12_a_hub_that_always_says_bye_gets_twenty_streams_a_minute() {
    let mut desk = Desk::live();
    for _ in 0..300 {
        desk.say("id: 1\nevent: bye\ndata: {}\n\n");
        desk.run(200);
    }
    assert_eq!(desk.opened().len(), 20);
    assert_ne!(desk.connection(), Connection::SessionEnded);
}

#[test]
fn s14_a_poll_that_reaches_the_hub_again_opens_the_stream_at_once() {
    let mut desk = Desk::live();
    desk.answers = false;
    desk.cut(None, Some(50));
    desk.run(3_000);
    let read = desk.did.iter().rev().find_map(|(_, effect)| match effect {
        Effect::Read { id, .. } => Some(*id),
        _ => None,
    });
    let (id, reply) = (read.unwrap(), Err(Lost::Network));
    desk.tell(Event::Answered { id, reply });
    assert_eq!(desk.connection(), Connection::Offline);
    desk.answers = true;
    desk.run(5_000);
    assert_eq!(
        (desk.opened(), desk.connection()),
        (vec![9_000], Connection::Live)
    );
}

#[test]
fn s4_an_event_is_applied_once() {
    let mut desk = Desk::live();
    let result = |latency: u64| json!({ "check_id": "chk_1", "last_result": hub::result(latency) });
    let latency = |desk: &Desk| desk.picture().data.as_ref().unwrap().results["chk_1"].latency_ms;
    for (id, sent, shown) in [
        (2_000, 7, 7.0),
        (2_000, 8, 7.0),
        (1_999, 9, 7.0),
        (2_001, 10, 10.0),
    ] {
        desk.say(&format!(
            "id: {id}\nevent: check.updated\ndata: {}\n\n",
            result(sent)
        ));
        assert_eq!(latency(&desk), Some(shown));
    }
}

#[test]
fn s5_after_a_resync_the_numbers_start_again() {
    let mut desk = Desk::live();
    desk.answers = false;
    desk.publish(|hub| hub.publish("hub.status_changed", json!({})));
    desk.run(200);
    let held = json!({ "check_id": "chk_1", "last_result": hub::result(1) });
    desk.say(&format!("id: 9000\nevent: check.updated\ndata: {held}\n\n"));
    desk.answers = true;
    desk.say("id: 5\nevent: resync\ndata: {}\n\n");
    let next = json!({ "check_id": "chk_2", "last_result": hub::result(2) });
    desk.say(&format!("id: 6\nevent: check.updated\ndata: {next}\n\n"));
    let results = desk.picture().data.as_ref().unwrap().results.clone();
    assert_eq!(results.keys().collect::<Vec<_>>(), ["chk_1", "chk_2"]);
}

#[test]
fn t3b_small_steps_of_a_clock_read_the_hub_again() {
    let mut desk = Desk::live();
    desk.sleep(-3_000);
    desk.run(1_000);
    assert!(desk.reads("").is_empty());
    desk.sleep(-3_000);
    desk.run(1_000);
    assert_eq!(
        (desk.reads("").len(), desk.reads("/hub/status").len()),
        (1, 1)
    );
    assert_eq!(desk.picture().hub_ahead_ms, 0);
}

#[test]
fn t2_after_a_sleep_everything_is_opened_and_read_again_at_once() {
    let mut desk = Desk::live();
    (desk.streams, desk.answers) = (false, false);
    desk.sleep(20_000);
    let did: Vec<_> = desk.did.iter().map(|(_, effect)| effect.clone()).collect();
    assert_eq!(did[0], Effect::DropConnections);
    assert!(matches!(did[1], Effect::OpenStream { conn: 2, .. }));
    assert_eq!(
        (desk.reads("/hosts").len(), desk.connection()),
        (1, Connection::Stale)
    );
    let mut desk = Desk::live();
    desk.tell(Event::Woke);
    assert_eq!(
        (desk.opened(), desk.connection()),
        (vec![1_000], Connection::Live)
    );
}

#[test]
fn t3_short_sleeps_do_not_stretch_the_silence() {
    let mut desk = Desk::live();
    for _ in 0..9 {
        desk.run(1_000);
        desk.sleep(4_000);
    }
    assert_eq!(desk.connection(), Connection::Stale);
}

#[test]
fn t4_ages_follow_the_clock_of_the_hub() {
    let mut desk = Desk::signed_out();
    desk.hub.clock_off = 90_000;
    desk.answers = false;
    desk.tell(Event::SignedIn);
    assert_eq!(desk.picture().hub_ahead_ms, 90_000);
    let (_, body) = desk.hub.answer("/api/v1/hub/status");
    desk.now += 400;
    desk.hub.clock_off = 0;
    desk.reply(2, 200, body);
    assert_eq!(desk.picture().hub_ahead_ms, 90_000 - 400 + 200);
}

#[test]
fn an_absurd_interval_does_not_stop_the_app() {
    let mut desk = Desk::signed_out();
    desk.answers = false;
    desk.tell(Event::SignedIn);
    for (_, effect) in desk.did.clone() {
        let Effect::Read { id, path } = effect else {
            continue;
        };
        let (status, mut body) = desk.hub.answer(&path);
        if path.ends_with("/settings") {
            let mut settings: serde_json::Value = serde_json::from_str(&body).unwrap();
            settings["agent_interval_seconds"] = u64::MAX.into();
            body = settings.to_string();
        }
        desk.reply(id, status, body);
    }
    assert_eq!(desk.connection(), Connection::Live);
}

#[test]
fn r2_a_read_lands_when_every_part_was_answered() {
    let mut desk = Desk::live();
    desk.answers = false;
    desk.did.clear();
    desk.hub.mark = 7;
    desk.publish(|hub| hub.publish("hub.status_changed", json!({})));
    desk.run(200);
    let asked = desk.did.iter().filter_map(|(_, effect)| match effect {
        Effect::Read { id, path } => Some((*id, path.clone())),
        _ => None,
    });
    let asked: Vec<_> = asked.collect();
    assert_eq!(asked.len(), 3);
    let (_, body) = desk.hub.answer(&asked[1].1);
    desk.reply(asked[1].0, 200, body);
    assert_eq!(desk.picture().data.as_ref().unwrap().hub.warnings, ["m0"]);
    desk.reply(asked[2].0, 500, "{}".into());
    assert_eq!(
        desk.picture().error.as_ref().unwrap().message,
        "The hub did not answer properly (HTTP 500)."
    );
    let (_, body) = desk.hub.answer(&asked[0].1);
    desk.reply(asked[0].0, 200, body);
    assert_eq!(desk.picture().data.as_ref().unwrap().hub.warnings, ["m7"]);
    desk.answers = true;
    desk.run(4_999);
    assert!(desk.picture().error.is_some());
    desk.run(1);
    assert_eq!(desk.picture().error, None);
}

#[test]
fn r7_everything_is_read_again_after_half_an_hour() {
    let mut desk = Desk::live();
    for _ in 0..120 {
        desk.run(15_000);
        desk.say(":keepalive\n\n");
    }
    assert_eq!((desk.reads("/me").len(), desk.opened()), (1, vec![]));
}

#[test]
fn r11_a_late_update_is_dropped_and_a_clock_set_back_is_believed() {
    let mut desk = Desk::live();
    desk.run(10_000);
    desk.publish(|hub| hub.update("hst_001", false, false, |one| one.status = "warn"));
    let shown = |desk: &Desk| {
        desk.picture()
            .data
            .as_ref()
            .unwrap()
            .host("hst_001")
            .unwrap()
            .status_reason
            .clone()
    };
    let sampled = desk.hub.servers["hst_001"].sampled;
    let late = |ms: i64, rev: &str| {
        let latest = json!({ "sampled_at": hub::stamp(sampled - ms) });
        let data = json!({ "host_id": "hst_001", "status": "ok", "status_reason": rev, "presence_state": "online", "latest": latest });
        move |hub: &mut Hub| hub.publish("host.updated", data)
    };
    desk.publish(late(60_000, "late"));
    assert_eq!(shown(&desk).as_deref(), Some("r2"));
    desk.publish(late(60_001, "back"));
    assert_eq!(shown(&desk).as_deref(), Some("back"));
}

#[test]
fn r15_the_newest_result_of_a_check_is_kept() {
    let mut desk = Desk::live();
    let told = |result: serde_json::Value| {
        move |hub: &mut Hub| {
            hub.publish(
                "check.updated",
                json!({ "check_id": "chk_1", "status": "ok", "last_result": result }),
            )
        }
    };
    desk.publish(told(hub::result(42)));
    let results = |desk: &Desk| desk.picture().data.as_ref().unwrap().results.clone();
    assert_eq!(results(&desk)["chk_1"].latency_ms, Some(42.0));
    desk.publish(told(json!(null)));
    assert!(results(&desk).is_empty());
}

#[test]
fn a_row_that_cannot_be_read_is_counted_and_the_rest_is_shown() {
    let mut desk = Desk::live();
    desk.answers = false;
    desk.did.clear();
    desk.publish(|hub| hub.publish("host.created", json!({ "host_id": "x" })));
    desk.run(200);
    for (_, effect) in desk.did.clone() {
        let Effect::Read { id, path } = effect else {
            continue;
        };
        let (status, body) = desk.hub.answer(&path);
        let mut body: serde_json::Value = serde_json::from_str(&body).unwrap();
        if path.contains("/hosts") {
            body["items"][1] = json!({ "id": "hst_broken" });
        }
        desk.reply(id, status, body.to_string());
    }
    let picture = desk.picture();
    assert_eq!(
        (
            picture.data.as_ref().unwrap().hosts.len(),
            picture.skipped_rows
        ),
        (2, 1)
    );
}

#[test]
fn what_did_not_change_keeps_its_address() {
    let mut desk = Desk::live();
    desk.show(Screen::Overview);
    desk.run(5_000);
    let before = desk.picture();
    desk.publish(|hub| hub.update("hst_002", true, false, |_| {}));
    desk.run(1_000);
    let (old, new) = (
        before.data.as_ref().unwrap(),
        desk.picture().data.clone().unwrap(),
    );
    assert!(
        Arc::ptr_eq(&old.hosts[0], &new.hosts[0]) && !Arc::ptr_eq(&old.hosts[1], &new.hosts[1])
    );
    assert!(Arc::ptr_eq(&old.open, &new.open) && Arc::ptr_eq(&old.settings, &new.settings));
    assert_eq!(old.hosts[1].status_reason.as_deref(), Some("r1"));
}

#[test]
fn u1_a_refusal_is_checked_with_me_before_the_session_counts_as_ended() {
    let mut desk = Desk::live();
    desk.cut(Some(401), None);
    assert_eq!(
        (desk.reads("/me").len(), desk.connection()),
        (1, Connection::Live)
    );
    desk.run(2_000);
    assert_eq!(
        (desk.opened(), desk.connection()),
        (vec![2_000], Connection::Live)
    );
    desk.hub.revoked = true;
    desk.cut(Some(401), None);
    assert_eq!(desk.connection(), Connection::SessionEnded);
    assert_eq!(desk.picture().data.as_ref().unwrap().hosts.len(), 3);
    desk.did.clear();
    desk.tell(Event::Act(Write::Resolve("inc_004".into())));
    assert!(matches!(&desk.outcomes()[..], [Outcome::Refused(why)] if why.code == "offline"));
    desk.run(600_000);
    assert_eq!(
        (desk.reads(""), desk.opened()),
        (vec![303_000, 603_000], vec![])
    );
    for again in [
        Event::Show(Some(Screen::Plain)),
        Event::Retry,
        Event::Woke,
        Event::SignedIn,
    ] {
        desk.hub.revoked = true;
        desk.cut(Some(401), None);
        assert_eq!(desk.connection(), Connection::SessionEnded);
        desk.hub.revoked = false;
        desk.tell(again);
        assert_eq!(desk.connection(), Connection::Live);
    }
}

#[test]
fn u1_a_write_that_finds_the_session_ended_is_refused_and_never_sent_again() {
    let mut desk = Desk::live();
    desk.tell(Event::Act(Write::Acknowledge("inc_004".into())));
    desk.hub.revoked = true;
    let (status, body) = desk.hub.answer("/api/v1/me");
    desk.reply(desk.writes()[0], status, body);
    assert!(
        matches!(&desk.outcomes()[..], [Outcome::Refused(why)] if why.message == "Your session ended before this was saved.")
    );
    desk.hub.revoked = false;
    desk.tell(Event::SignedIn);
    desk.run(60_000);
    assert_eq!(desk.writes().len(), 1);
}

#[test]
fn u2_a_hub_that_is_too_old_is_not_read_further() {
    for (version, connection) in [
        ("0.1.0", Connection::HubTooOld),
        ("0.0.9-rc.1", Connection::HubTooOld),
        ("0.1.1", Connection::Live),
        ("0.2.0", Connection::Live),
        ("1.0.0", Connection::Live),
        ("dev", Connection::Live),
    ] {
        let mut desk = Desk::signed_out();
        desk.hub.version = version;
        desk.tell(Event::SignedIn);
        desk.run(1_000);
        assert_eq!(desk.connection(), connection, "{version}");
        desk.hub.version = "0.1.1";
        desk.run(300_000);
        desk.say(":keepalive\n\n");
        assert!(
            [Connection::Live, connection].contains(&desk.connection())
                && desk.connection() != Connection::HubTooOld
        );
    }
}

#[test]
fn u3_another_role_reads_the_page_again() {
    let mut desk = Desk::live();
    desk.show(Screen::Overview);
    desk.run(1_000);
    desk.did.clear();
    desk.publish(|hub| {
        hub.role = "viewer";
        hub.publish("hub.status_changed", json!({}));
    });
    desk.run(1_000);
    assert_eq!(desk.reads("/sparklines").len(), 1);
}

#[test]
fn signing_out_empties_everything_and_takes_the_notifications_away() {
    let mut desk = Desk::live();
    ring(&mut desk, "inc_004");
    desk.tell(Event::SignedOut);
    assert_eq!(desk.notices(), ["inc_004 1", "-inc_004"]);
    assert_eq!(
        (desk.connection(), &desk.picture().data),
        (Connection::SignedOut, &None)
    );
    assert_eq!(desk.state.wake_at(), None);
}

#[test]
fn c_a_lost_stream_is_stale_after_3_s_and_polling_after_60() {
    let mut desk = Desk::live();
    desk.streams = false;
    desk.cut(None, None);
    desk.run(2_999);
    assert_eq!(desk.connection(), Connection::Live);
    desk.run(1);
    assert_eq!(desk.connection(), Connection::Stale);
    desk.run(56_999);
    assert_eq!(desk.connection(), Connection::Stale);
    desk.run(1);
    assert_eq!(desk.connection(), Connection::Polling);
    assert_eq!(desk.reads("/hosts").len(), 12);
    desk.answers = false;
    desk.run(15_000);
    assert_eq!(desk.connection(), Connection::Stale);
    desk.run(20_000);
    assert_eq!(desk.connection(), Connection::Offline);
}

#[test]
fn c6_a_silent_stream_is_stale_at_45_s() {
    let mut desk = Desk::live();
    desk.run(43_999);
    assert_eq!(desk.connection(), Connection::Live);
    desk.streams = false;
    desk.run(1);
    assert_eq!(desk.connection(), Connection::Stale);
}

#[test]
fn w1_a_write_without_an_answer_is_unknown_and_the_truth_is_read() {
    let write = || Write::Acknowledge("inc_004".into());
    for lost in [true, false] {
        let mut desk = Desk::live();
        desk.tell(Event::Act(write()));
        desk.tell(Event::Act(write()));
        assert_eq!(
            desk.picture().sending.iter().collect::<Vec<_>>(),
            [&write()]
        );
        let id = desk.writes()[0];
        assert!(desk.reads("").is_empty());
        if lost {
            desk.tell(Event::Answered {
                id,
                reply: Err(Lost::Network),
            });
        } else {
            desk.reply(id, 504, "<html>".into());
        }
        assert_eq!(
            (desk.outcomes(), desk.reads("/hosts").len()),
            (vec![Outcome::Unknown], 1)
        );
        desk.run(120_000);
        assert_eq!((desk.writes().len(), desk.picture().sending.len()), (1, 0));
    }
    let mut desk = Desk::live();
    desk.tell(Event::Act(write()));
    desk.run(30_000);
    assert_eq!(desk.outcomes(), [Outcome::Unknown]);
    desk.tell(Event::Act(write()));
    let (status, body) = desk.hub.write("/api/v1/incidents/inc_004/acknowledge");
    desk.reply(desk.writes()[1], status, body);
    assert!(
        matches!(&desk.outcomes()[1], Outcome::Done(Some(one)) if one.status == IncidentStatus::Ack)
    );
}

#[test]
fn w4_a_read_from_before_a_write_is_thrown_away() {
    let mut desk = Desk::live();
    desk.tell(Event::Act(Write::Acknowledge("inc_004".into())));
    desk.answers = false;
    desk.publish(|hub| {
        hub.publish(
            "incident.changed",
            json!({ "incident_id": "inc_005", "change": "updated" }),
        )
    });
    desk.run(200);
    let old = desk.did.iter().filter_map(|(_, effect)| match effect {
        Effect::Read { id, path } => Some((*id, desk.hub.answer(path))),
        _ => None,
    });
    let old: Vec<_> = old.collect();
    assert_eq!(old.len(), 3);
    let (status, body) = desk.hub.write("/api/v1/incidents/inc_004/acknowledge");
    desk.answers = true;
    desk.reply(desk.writes()[0], status, body);
    for (id, (status, body)) in old {
        desk.reply(id, status, body);
    }
    let data = desk.picture().data.clone().unwrap();
    assert_eq!(
        (data.open.items.len(), data.acknowledged.items.len()),
        (1, 1)
    );
}

#[test]
fn p2_pages_passed_in_a_hurry_ask_for_the_first_and_the_last() {
    let mut desk = Desk::live();
    for id in ["hst_001", "hst_002", "hst_003"] {
        desk.show(host(id, Range::Day));
        desk.run(50);
    }
    desk.run(1_000);
    let asked = |id: &str| desk.reads(&format!("/hosts/{id}/series")).len();
    assert_eq!(
        [asked("hst_001"), asked("hst_002"), asked("hst_003")],
        [1, 0, 1]
    );
}

#[test]
fn p3_and_p4_a_page_keeps_what_it_has_until_the_new_data_is_there() {
    let mut desk = Desk::live();
    desk.show(host("hst_001", Range::Day));
    desk.run(1_000);
    let day = desk.part(Part::Series).unwrap();
    desk.answers = false;
    desk.did.clear();
    desk.show(host("hst_001", Range::Week));
    desk.run(1_000);
    assert_eq!(desk.part(Part::Series), Some(day.clone()));
    assert_eq!(
        (desk.reads("range=7d").len(), desk.reads("/checks").len()),
        (1, 0)
    );
    desk.show(host("hst_002", Range::Day));
    desk.run(1_000);
    assert_eq!(desk.part(Part::Series), None);
    desk.did.clear();
    desk.show(host("hst_001", Range::Day));
    desk.run(1_000);
    assert_eq!(
        (desk.part(Part::Series), desk.reads("range=24h").len()),
        (Some(day), 1)
    );
}

#[test]
fn p5_a_page_that_cannot_be_read_keeps_what_it_had_and_asks_again() {
    let mut desk = Desk::live();
    desk.show(Screen::Overview);
    desk.run(299_000 - 45_000);
    let before = desk.part(Part::Sparklines);
    desk.hub.failing = Some("");
    desk.show(host("hst_001", Range::Hour));
    desk.show(Screen::Overview);
    desk.run(1_000);
    desk.did.clear();
    let error = |desk: &Desk| desk.picture().view.as_ref().unwrap().error.clone();
    assert_eq!(
        (desk.part(Part::Sparklines), error(&desk).unwrap().status),
        (before, 500)
    );
    desk.hub.failing = None;
    desk.run(5_000);
    assert_eq!((desk.reads("/sparklines").len(), error(&desk)), (1, None));
}

#[test]
fn p6_events_read_a_server_page_at_most_every_two_seconds() {
    let mut desk = Desk::live();
    desk.show(host("hst_001", Range::Day));
    desk.run(10_000);
    desk.did.clear();
    for n in 0..100 {
        let data = json!({ "check_id": "chk_new", "status": "ok", "last_result": null, "n": n });
        desk.publish(|hub| hub.publish("check.updated", data));
        desk.run(100);
    }
    assert!(
        (4..=6).contains(&desk.reads("/checks").len()),
        "{:?}",
        desk.reads("/checks")
    );
}

#[test]
fn p7_the_open_incidents_are_not_asked_twice() {
    let mut desk = Desk::live();
    desk.show(inbox(IncidentStatus::Open, None));
    desk.run(1_000);
    assert_eq!(
        (
            desk.reads("/incidents?").len(),
            desk.reads("/incidents/inc_004").len()
        ),
        (0, 1)
    );
    desk.show(inbox(IncidentStatus::Resolved, Some("inc_404")));
    desk.run(1_000);
    assert_eq!(desk.reads("status=resolved&limit=50").len(), 1);
    assert_eq!(desk.part(Part::Incident).as_deref(), Some(&Answer::Gone));
}

fn ring(desk: &mut Desk, id: &str) {
    desk.publish(|hub| {
        hub.alerts.get_mut(id).unwrap().count += 1;
        hub.tell_alert(id, "updated");
    });
    desk.run(200);
}

#[test]
fn n_one_notification_per_incident_until_it_is_no_longer_open() {
    let mut desk = Desk::signed_out();
    desk.hub.alerts.get_mut("inc_004").unwrap().count = 3;
    desk.tell(Event::SignedIn);
    desk.run(1_000);
    assert!(desk.notices().is_empty());
    ring(&mut desk, "inc_004");
    ring(&mut desk, "inc_005");
    ring(&mut desk, "inc_004");
    assert_eq!(desk.notices(), ["inc_004 4", "inc_005 1", "inc_004 5"]);
    desk.did.clear();
    desk.publish(|hub| assert!(hub.move_alert("inc_004", "ack")));
    desk.run(200);
    ring(&mut desk, "inc_004");
    desk.publish(|hub| assert!(hub.move_alert("inc_004", "open")));
    desk.run(200);
    assert_eq!(desk.notices(), ["-inc_004"]);
    desk.tell(Event::SignedIn);
    desk.run(1_000);
    ring(&mut desk, "inc_004");
    assert_eq!(desk.notices(), ["-inc_004", "inc_004 7"]);
}

#[test]
fn n5_an_incident_cut_off_from_a_long_list_keeps_its_notification() {
    let mut desk = Desk::live();
    ring(&mut desk, "inc_004");
    desk.answers = false;
    desk.publish(|hub| hub.tell_alert("inc_005", "updated"));
    desk.run(200);
    for (_, effect) in desk.did.clone() {
        let Effect::Read { id, path } = effect else {
            continue;
        };
        let (status, mut body) = desk.hub.answer(&path);
        if path.contains("status=open") {
            body = json!({ "items": [], "next_cursor": "more" }).to_string();
        }
        desk.reply(id, status, body);
    }
    assert!(desk.picture().data.as_ref().unwrap().open.more);
    assert_eq!(desk.notices(), ["inc_004 1"]);
}

#[test]
fn n6_after_a_long_break_there_is_one_summary() {
    let both = |hub: &mut Hub| hub.alerts.values_mut().for_each(|one| one.count += 1);
    let mut desk = Desk::live();
    both(&mut desk.hub);
    desk.sleep(119_000);
    desk.run(1_000);
    assert_eq!(desk.notices(), ["inc_004 1", "inc_005 1"]);
    desk.did.clear();
    both(&mut desk.hub);
    desk.sleep(120_000);
    desk.run(1_000);
    assert_eq!(desk.notices(), ["summary inc_004 inc_005"]);
    desk.did.clear();
    for id in ["inc_004", "inc_005"] {
        desk.publish(|hub| assert!(hub.move_alert(id, "resolved")));
        desk.run(1_000);
    }
    assert_eq!(desk.notices(), ["-inc_004", "-inc_005", "-summary"]);
}

#[test]
fn s10_a_good_stream_that_was_replaced_also_starts_the_pauses_again() {
    let mut desk = Desk::live();
    for _ in 0..4 {
        desk.cut(None, None);
        desk.run(9_000);
    }
    desk.run(11_000);
    desk.tell(Event::Retry);
    desk.did.clear();
    desk.cut(None, None);
    desk.run(1_000);
    assert_eq!(desk.opened().len(), 1);
}

#[test]
fn u1_nothing_else_is_asked_while_me_is() {
    let mut desk = Desk::live();
    desk.show(Screen::Overview);
    desk.run(1_000);
    desk.answers = false;
    desk.did.clear();
    desk.cut(Some(401), None);
    desk.publish(|hub| hub.create());
    desk.run(29_000);
    desk.sleep(600_000);
    desk.tell(Event::Retry);
    assert_eq!(
        (desk.reads("").len(), desk.reads("/me").len(), desk.opened()),
        (3, 3, vec![])
    );
    assert_eq!(desk.picture().retry_at, None);
    desk.answers = true;
    desk.tell(Event::Retry);
    desk.run(3_000);
    assert_eq!(desk.connection(), Connection::Live);
}

#[test]
fn u2_an_ended_session_on_an_old_hub_is_asked_for_once_in_a_while() {
    let mut desk = Desk::signed_out();
    desk.hub.version = "0.1.0";
    desk.tell(Event::SignedIn);
    desk.hub.revoked = true;
    desk.did.clear();
    desk.run(950_000);
    assert_eq!(desk.reads("").len(), 3);
    assert_eq!(desk.connection(), Connection::SessionEnded);
}

#[test]
fn s_lines_may_end_as_the_network_likes() {
    let mut desk = Desk::live();
    let data = json!({ "check_id": "chk_1", "last_result": hub::result(5) });
    desk.say("id: 7000\r\nevent: check.updated\r");
    desk.say(&format!("\ndata: {data}\r\n\r\n"));
    let results = desk.picture().data.as_ref().unwrap().results.clone();
    assert_eq!(results["chk_1"].latency_ms, Some(5.0));
}

#[test]
fn u1_one_refused_read_does_not_end_the_session() {
    let mut desk = Desk::live();
    desk.answers = false;
    desk.publish(|hub| hub.publish("hub.status_changed", json!({})));
    desk.run(200);
    let asked = desk.did.iter().rev().find_map(|(_, effect)| match effect {
        Effect::Read { id, path } if path.ends_with("/settings") => Some(*id),
        _ => None,
    });
    desk.answers = true;
    desk.reply(asked.unwrap(), 401, "{}".into());
    assert_eq!(desk.connection(), Connection::Live);
    desk.run(2_000);
    assert_eq!(desk.connection(), Connection::Live);
}

#[test]
fn u1_no_retry_is_promised_while_the_session_is_in_doubt() {
    let mut desk = Desk::live();
    desk.streams = false;
    desk.cut(None, Some(50));
    assert!(desk.picture().retry_at.is_some());
    desk.hub.revoked = true;
    desk.run(10_000);
    assert_eq!(
        (desk.connection(), desk.picture().retry_at),
        (Connection::SessionEnded, None)
    );
}

#[test]
fn r8_a_change_of_the_internet_of_the_hub_reads_servers_and_events() {
    let mut desk = Desk::live();
    desk.publish(|hub| {
        hub.offline = true;
        hub.publish("hub.status_changed", json!({}));
    });
    desk.run(1_000);
    assert_eq!(
        (desk.reads("/hosts").len(), desk.reads("/events").len()),
        (1, 1)
    );
}

fn told(status: &str, latest: serde_json::Value) -> impl FnOnce(&mut Hub) {
    let data = json!({ "host_id": "hst_001", "status": status, "presence_state": "online", "latest": latest });
    move |hub| hub.publish("host.updated", data)
}

fn first(desk: &Desk) -> Arc<hw_state::Host> {
    desk.picture().data.as_ref().unwrap().hosts[0].clone()
}

#[test]
fn r10_numbers_the_hub_took_back_are_gone() {
    let mut desk = Desk::live();
    desk.run(10_000);
    assert!(first(&desk).latest.is_some());
    desk.publish(told("ok", json!(null)));
    assert_eq!(first(&desk).latest, None);
}

#[test]
fn r11b_right_after_a_read_only_a_newer_sample_is_trusted() {
    let mut desk = Desk::live();
    let sampled = desk.hub.servers["hst_001"].sampled;
    desk.publish(told("crit", json!({ "sampled_at": hub::stamp(sampled) })));
    assert_eq!(first(&desk).status, hw_state::Status::Ok);
    desk.run(200);
    assert_eq!(desk.reads("/hosts").len(), 1);
    desk.publish(told(
        "crit",
        json!({ "sampled_at": hub::stamp(sampled + 1) }),
    ));
    assert_eq!(first(&desk).status, hw_state::Status::Crit);
}

#[test]
fn r12_an_event_that_cannot_be_read_reads_everything() {
    let mut desk = Desk::live();
    desk.publish(|hub| hub.publish("host.updated", json!({ "host_id": 7 })));
    desk.run(1_000);
    assert_eq!(
        (desk.reads("/hosts").len(), desk.reads("/settings").len()),
        (1, 1)
    );
}

#[test]
fn r13_what_is_muted_is_read_often_only_while_a_page_is_shown() {
    let mut desk = Desk::live();
    desk.hub.grouped = true;
    desk.run(40_000);
    assert!(desk.reads("/silences").is_empty());
    desk.show(Screen::Plain);
    desk.run(31_000);
    assert_eq!(
        (desk.reads("/silences").len(), desk.reads("/checks").len()),
        (3, 3)
    );
    desk.tell(Event::Show(None));
    desk.did.clear();
    desk.run(10_000);
    assert!(desk.reads("").is_empty());
}

#[test]
fn p1_a_page_is_read_again_when_it_is_old_or_an_event_concerns_it() {
    let mut desk = Desk::live();
    desk.show(Screen::Overview);
    desk.run(1_000);
    desk.publish(Hub::create);
    desk.run(1_000);
    assert_eq!(desk.reads("/sparklines"), [1_000, 2_200]);
    for _ in 0..30 {
        desk.run(10_000);
        desk.say(":keepalive\n\n");
    }
    assert_eq!(desk.reads("/sparklines"), [1_000, 2_200, 302_200]);
}

#[test]
fn p1b_a_server_page_follows_a_status_that_a_read_found_first() {
    let mut desk = Desk::live();
    desk.show(host("hst_001", Range::Day));
    desk.run(5_000);
    desk.did.clear();
    desk.hub.servers.get_mut("hst_001").unwrap().status = "crit";
    desk.publish(|hub| hub.tell_alert("inc_004", "opened"));
    desk.run(3_000);
    assert_eq!(desk.reads("/series").len(), 1);
}

#[test]
fn w5_a_write_forgets_what_other_pages_kept() {
    let mut desk = Desk::live();
    desk.show(Screen::Overview);
    desk.run(1_000);
    desk.show(Screen::Plain);
    desk.tell(Event::Act(Write::Resolve("inc_004".into())));
    desk.reply(desk.writes()[0], 200, "{}".into());
    desk.answers = false;
    desk.show(Screen::Overview);
    assert_eq!(desk.part(Part::Sparklines), None);
}

fn open(desk: &mut Desk, urgency: &'static str) -> String {
    desk.publish(|hub| {
        hub.open_alert();
        hub.alerts.last_entry().unwrap().get_mut().urgency = urgency;
    });
    desk.run(300);
    desk.hub.alerts.last_key_value().unwrap().0.clone()
}

#[test]
fn n7_an_incident_that_no_channel_told_rings_after_a_minute_and_once() {
    let mut desk = Desk::live();
    let id = open(&mut desk, "wake");
    desk.run(58_000);
    assert!(desk.notices().is_empty());
    desk.run(3_000);
    assert_eq!(desk.notices(), [format!("{id} 0")]);
    desk.run(600_000);
    ring(&mut desk, &id);
    assert_eq!(desk.notices(), [format!("{id} 0")]);
    ring(&mut desk, &id);
    assert_eq!(desk.notices(), [format!("{id} 0"), format!("{id} 2")]);
}

#[test]
fn n7_one_that_the_hub_counted_or_closed_in_time_does_not_ring_again() {
    let mut desk = Desk::live();
    let id = open(&mut desk, "wake");
    ring(&mut desk, &id);
    desk.run(120_000);
    assert_eq!(desk.notices(), [format!("{id} 1")]);
    desk.did.clear();
    for status in ["resolved", "ack"] {
        let id = open(&mut desk, "wake");
        desk.run(50_000);
        desk.publish(|hub| assert!(hub.move_alert(&id, status)));
        desk.run(120_000);
        assert!(desk.notices().is_empty(), "{status}: {:?}", desk.notices());
    }
}

#[test]
fn n7_what_was_acknowledged_and_opened_again_does_not_ring_twice() {
    let mut desk = Desk::live();
    let id = open(&mut desk, "wake");
    desk.run(61_000);
    for status in ["ack", "open"] {
        desk.publish(|hub| assert!(hub.move_alert(&id, status)));
        desk.run(70_000);
    }
    assert_eq!(desk.notices(), [format!("{id} 0"), format!("-{id}")]);
    for status in ["resolved", "open"] {
        desk.publish(|hub| assert!(hub.move_alert(&id, status)));
        desk.run(59_000);
    }
    assert_eq!(desk.notices().len(), 2);
    desk.run(2_000);
    assert_eq!(desk.notices()[2], format!("{id} 0"));
}

#[test]
fn n7_a_mute_and_a_maintenance_window_hold_it_back_until_they_end() {
    for window in [false, true] {
        let mut desk = Desk::live();
        let end = desk.hub.now + 300_000;
        if window {
            desk.hub.window_until = Some(end);
        } else {
            desk.hub.silent_until = end;
        }
        desk.tell(Event::Retry);
        let id = open(&mut desk, "wake");
        desk.run(290_000);
        assert!(desk.notices().is_empty(), "{window}: {:?}", desk.notices());
        desk.run(75_000);
        assert_eq!(desk.notices(), [format!("{id} 0")], "{window}");
    }
}

#[test]
fn n7_urgency_today_respects_quiet_hours_wake_does_not_and_log_never_rings() {
    for (quiet, rings_today) in [
        (None, true),
        (Some(["15:00", "16:20"]), true),
        (Some(["15:00", "17:00"]), false),
        (Some(["16:40", "15:00"]), true),
        (Some(["16:20", "15:00"]), false),
        (Some(["18:00", "17:00"]), false),
    ] {
        let mut desk = Desk::signed_out();
        desk.hub.quiet = quiet;
        desk.tell(Event::SignedIn);
        desk.run(1_000);
        let zone = hw_state::text::Zone::named("Asia/Jakarta");
        desk.sleep(30 * 60_000);
        desk.run(1_000);
        let clock = zone.clock(desk.hub.now);
        assert!(clock.starts_with("16:3"), "{clock}");
        let today = open(&mut desk, "today");
        open(&mut desk, "log");
        desk.run(61_000);
        let expected: Vec<String> = rings_today
            .then(|| format!("{today} 0"))
            .into_iter()
            .collect();
        assert_eq!(desk.notices(), expected, "{quiet:?}");
        desk.did.clear();
        let wake = open(&mut desk, "wake");
        desk.run(61_000);
        assert_eq!(desk.notices(), [format!("{wake} 0")], "{quiet:?}");
    }
}

#[test]
fn n7_what_becomes_due_together_is_one_notice_with_all_of_them() {
    let mut desk = Desk::live();
    desk.publish(|hub| (0..3).for_each(|_| hub.open_alert()));
    desk.run(61_000);
    assert_eq!(desk.notices(), ["summary inc_006 inc_007 inc_008"]);
    desk.did.clear();
    desk.publish(|hub| assert!(hub.move_alert("inc_007", "resolved")));
    desk.publish(|hub| (0..2).for_each(|_| hub.open_alert()));
    desk.run(61_000);
    assert_eq!(desk.notices(), ["summary inc_006 inc_008 inc_009 inc_010"]);
}

#[test]
fn n7_nothing_rings_for_what_was_open_at_the_start_or_after_hours_of_sleep() {
    let mut desk = Desk::signed_out();
    desk.tell(Event::SignedIn);
    desk.run(200_000);
    assert!(desk.notices().is_empty(), "{:?}", desk.notices());
    desk.hub.now += 1_800_000;
    desk.hub.open_alert();
    desk.sleep(7_200_000);
    desk.run(200_000);
    assert!(desk.notices().is_empty(), "{:?}", desk.notices());
    let id = open(&mut desk, "wake");
    desk.run(61_000);
    assert_eq!(desk.notices(), [format!("{id} 0")]);
}

#[test]
fn n7_what_opened_while_the_app_was_cut_off_rings_when_it_is_back() {
    let mut desk = Desk::live();
    let gone = open(&mut desk, "wake");
    desk.streams = false;
    desk.answers = false;
    desk.cut(None, None);
    desk.run(10_000);
    desk.hub.open_alert();
    assert!(desk.hub.move_alert(&gone, "resolved"));
    desk.run(3_000_000);
    assert!(desk.notices().is_empty(), "{:?}", desk.notices());
    desk.streams = true;
    desk.answers = true;
    desk.run(40_000);
    assert_eq!(desk.notices(), ["inc_007 0"]);
}

#[test]
fn n7_while_only_reads_get_through_what_was_just_read_rings() {
    let mut desk = Desk::live();
    desk.streams = false;
    desk.cut(None, None);
    desk.hub.open_alert();
    desk.run(10_000);
    desk.hub.alerts.get_mut("inc_006").unwrap().since = START - 60_000;
    desk.run(6_000);
    assert_eq!(desk.connection(), Connection::Stale);
    assert_eq!(desk.notices(), ["inc_006 0"]);
}

#[test]
fn t1_waits_are_counted_on_the_clock_that_never_goes_back() {
    let mut desk = Desk::live();
    desk.streams = false;
    desk.cut(None, None);
    desk.slept -= 4_000;
    desk.run(999);
    assert!(desk.opened().is_empty());
    desk.run(1);
    assert_eq!(desk.opened(), [2_000]);
}

#[test]
fn r2_a_part_that_fails_keeps_what_it_had_and_stops_no_other() {
    for part in ["/hosts", "/events", "/hub/settings", "/silences"] {
        let mut desk = Desk::live();
        desk.hub.failing = Some(part);
        desk.hub.mark = 7;
        desk.publish(|hub| {
            hub.publish("host.created", json!({ "host_id": "x" }));
            hub.publish("rule.state_changed", json!({}));
            hub.publish("hub.status_changed", json!({}));
        });
        ring(&mut desk, "inc_004");
        assert_eq!(desk.notices(), ["inc_004 1"], "{part}");
        let data = desk.picture().data.clone().unwrap();
        assert_eq!((data.hub.warnings[0].as_str(), data.hosts.len()), ("m7", 3));
        assert!(desk.picture().error.is_some() && data.silences.len() == 1);
    }
    let mut desk = Desk::signed_out();
    desk.hub.failing = Some("/silences");
    desk.tell(Event::SignedIn);
    assert_eq!(desk.picture().data.as_ref().unwrap().hosts.len(), 3);
}

#[test]
fn r2_a_first_read_that_misses_a_part_is_asked_again_after_five_seconds() {
    let mut desk = Desk::signed_out();
    desk.hub.failing = Some("/events");
    desk.tell(Event::SignedIn);
    desk.run(4_999);
    assert_eq!(
        (desk.reads("/hosts"), &desk.picture().data),
        (vec![0], &None)
    );
    desk.hub.failing = None;
    desk.run(1);
    assert_eq!(desk.connection(), Connection::Live);
}

#[test]
fn r3_changes_within_200_ms_are_read_together() {
    let mut desk = Desk::live();
    for _ in 0..4 {
        desk.publish(|hub| hub.publish("hub.status_changed", json!({})));
        desk.run(60);
    }
    assert_eq!(desk.reads("/hub/status"), [1_200]);
}

#[test]
fn r7b_a_deleted_server_is_gone_at_once_and_its_counts_and_events_follow() {
    let mut desk = Desk::live();
    desk.publish(|hub| hub.delete("hst_002"));
    let hosts = |desk: &Desk| desk.picture().data.as_ref().unwrap().hosts.len();
    assert_eq!((hosts(&desk), desk.reads("").len()), (2, 0));
    desk.run(200);
    assert_eq!(desk.picture().data.as_ref().unwrap().hub.counts.hosts, 2);
    assert_eq!(
        (desk.reads("/hosts").len(), desk.reads("/events").len()),
        (0, 1)
    );
}

#[test]
fn r9b_an_updated_incident_reads_the_active_ones_and_nothing_else() {
    let mut desk = Desk::live();
    desk.publish(|hub| hub.tell_alert("inc_004", "updated"));
    desk.run(200);
    assert_eq!(
        (desk.reads("/incidents").len(), desk.reads("").len()),
        (3, 3)
    );
}

#[test]
fn u4_what_one_hub_answers_late_is_not_shown_for_the_next() {
    let mut desk = Desk::live();
    desk.answers = false;
    desk.publish(|hub| hub.publish("hub.status_changed", json!({})));
    desk.run(200);
    let late = desk.did.iter().filter_map(|(_, effect)| match effect {
        Effect::Read { id, path } => Some((*id, desk.hub.answer(path))),
        _ => None,
    });
    let late: Vec<_> = late.collect();
    let (conn, mut next) = (desk.conn, Hub::new());
    next.page = 200;
    next.mark = 9;
    next.alerts.values_mut().for_each(|alert| alert.count = 5);
    desk.hub = next;
    desk.answers = true;
    desk.tell(Event::SignedOut);
    let empty = desk.picture();
    for (id, _) in &late {
        assert!(desk.did.contains(&(desk.now, Effect::Cancel { id: *id })));
    }
    for (id, (status, body)) in late.clone() {
        desk.reply(id, status, body);
    }
    assert_eq!(desk.picture(), empty);
    desk.answers = false;
    desk.did.clear();
    desk.tell(Event::SignedIn);
    let asked = desk.did.clone();
    for (id, (status, body)) in late {
        desk.reply(id, status, body);
    }
    for (_, effect) in asked {
        if let Effect::Read { id, path } = effect {
            let (status, body) = desk.hub.answer(&path);
            desk.reply(id, status, body);
        }
    }
    let gone = b"id: 9000\nevent: host.deleted\ndata: {\"host_id\":\"hst_001\"}\n\n";
    desk.tell(Event::Bytes {
        conn,
        bytes: gone.to_vec(),
    });
    let data = desk.picture().data.clone().unwrap();
    assert_eq!((data.hub.warnings[0].as_str(), data.hosts.len()), ("m9", 3));
    assert!(desk.notices().is_empty());
}

#[test]
fn u5_an_ended_session_is_told_once_and_taken_back_when_it_lives() {
    let told = |desk: &Desk| {
        let told = desk.did.iter().filter_map(|(_, effect)| match effect {
            Effect::Notify(Notice::SessionEnded) => Some("ended"),
            Effect::Withdraw(Subject::SessionEnded) => Some("back"),
            _ => None,
        });
        told.collect::<Vec<_>>()
    };
    let mut desk = Desk::live();
    desk.hub.revoked = true;
    desk.cut(Some(401), None);
    desk.run(1_000_000);
    assert_eq!(told(&desk), ["ended"]);
    desk.hub.revoked = false;
    desk.run(300_000);
    assert_eq!(told(&desk), ["ended", "back"]);
    assert_eq!(desk.connection(), Connection::Live);
    desk.hub.revoked = true;
    desk.cut(Some(401), None);
    desk.tell(Event::SignedOut);
    assert_eq!(told(&desk), ["ended", "back", "ended", "back"]);
}

#[test]
fn c1_data_without_a_greeted_stream_is_not_live() {
    let mut desk = Desk::signed_out();
    desk.streams = false;
    desk.tell(Event::SignedIn);
    desk.run(2_900);
    assert!(desk.picture().data.is_some());
    assert_eq!(desk.connection(), Connection::Loading);
}

#[test]
fn c5_data_that_could_not_be_read_again_is_old_after_ten_seconds() {
    let mut desk = Desk::live();
    let read_at = desk.picture().fresh_at;
    desk.hub.failing = Some("/hosts");
    desk.publish(|hub| hub.forget());
    desk.cut(None, None);
    desk.run(10_999);
    assert_eq!(desk.connection(), Connection::Live);
    for _ in 0..10 {
        desk.run(10_000);
        desk.say("id: 9000\nevent: something.new\ndata: {}\n\n");
        assert_eq!(desk.connection(), Connection::Stale);
    }
    assert!(desk.picture().fresh_at.0 - read_at.0 < 2_000);
    desk.hub.failing = None;
    desk.run(5_000);
    assert_eq!(desk.connection(), Connection::Live);
}

#[test]
fn c5_after_a_long_absence_the_app_is_live_only_once_it_read_again() {
    for asleep in [true, false] {
        let mut desk = Desk::live();
        desk.answers = false;
        if asleep {
            desk.sleep(3_600_000);
        } else {
            desk.streams = false;
            desk.cut(None, None);
            desk.run(50_000);
            desk.streams = true;
            desk.tell(Event::Retry);
        }
        assert_eq!(desk.connection(), Connection::Stale);
        desk.answers = true;
        desk.tell(Event::Retry);
        assert_eq!(desk.connection(), Connection::Live);
    }
}

#[test]
fn n3_a_new_count_before_the_old_notification_is_gone_is_one_more_of_the_same() {
    let mut desk = Desk::live();
    ring(&mut desk, "inc_004");
    ring(&mut desk, "inc_004");
    desk.publish(|hub| hub.tell_alert("inc_004", "updated"));
    desk.run(200);
    desk.tell(Event::Retry);
    desk.publish(|hub| assert!(hub.move_alert("inc_004", "resolved")));
    desk.run(200);
    assert_eq!(desk.notices(), ["inc_004 1", "inc_004 2", "-inc_004"]);
}

#[test]
fn n5_an_incident_that_cannot_be_read_keeps_its_notification() {
    let mut desk = Desk::live();
    ring(&mut desk, "inc_004");
    desk.answers = false;
    desk.did.clear();
    desk.publish(|hub| hub.tell_alert("inc_005", "updated"));
    desk.run(200);
    for (_, effect) in desk.did.clone() {
        let Effect::Read { id, path } = effect else {
            continue;
        };
        let (status, body) = desk.hub.answer(&path);
        desk.reply(id, status, body.replace("\"id\":\"inc_004\"", "\"id\":4"));
    }
    let open = desk.picture().data.as_ref().unwrap().open.clone();
    assert!(open.more && open.items.len() == 1);
    assert!(desk.notices().is_empty());
}

#[test]
fn c5_a_session_that_lives_again_is_live_only_once_the_app_read_again() {
    let mut desk = Desk::live();
    desk.hub.revoked = true;
    desk.cut(Some(401), None);
    desk.run(200_000);
    desk.hub.revoked = false;
    desk.answers = false;
    desk.did.clear();
    desk.tell(Event::Retry);
    let me = desk.did.iter().find_map(|(_, effect)| match effect {
        Effect::Read { id, path } => Some((*id, path.clone())),
        _ => None,
    });
    let (id, path) = me.unwrap();
    let (status, body) = desk.hub.answer(&path);
    desk.reply(id, status, body);
    assert_eq!(desk.connection(), Connection::Stale);
    desk.answers = true;
    desk.tell(Event::Retry);
    assert_eq!(desk.connection(), Connection::Live);
}

#[test]
fn c5_a_read_that_hangs_makes_the_app_stale_on_time() {
    let mut desk = Desk::live();
    desk.run(4_000);
    desk.answers = false;
    desk.publish(|hub| hub.publish("hub.status_changed", json!({})));
    desk.run(200);
    assert_eq!(desk.state.wake_at(), Some(15_200));
    desk.run(9_999);
    assert_eq!(desk.connection(), Connection::Live);
    desk.run(1);
    assert_eq!(desk.connection(), Connection::Stale);
}

#[test]
fn n6_an_ended_session_counts_as_a_break() {
    let mut desk = Desk::live();
    desk.hub.revoked = true;
    desk.cut(Some(401), None);
    desk.run(200_000);
    desk.hub.revoked = false;
    desk.hub.alerts.values_mut().for_each(|one| one.count += 1);
    desk.tell(Event::SignedIn);
    assert_eq!(desk.notices(), ["summary inc_004 inc_005"]);
}

#[test]
fn w3_a_write_needs_its_own_data_and_not_every_part_of_the_hub() {
    let alerts = || Write::DiskAlerts {
        host: "hst_001".into(),
        mount: "/".into(),
        alerts: false,
    };
    let acknowledge = || Write::Acknowledge("inc_004".into());
    for (broken, may_acknowledge, may_set_alerts) in [
        ("/silences", true, true),
        ("/hosts", true, false),
        ("/incidents", false, true),
    ] {
        let mut desk = Desk::live();
        desk.hub.failing = Some(broken);
        desk.tell(Event::Woke);
        desk.run(20_000);
        assert_eq!(desk.connection(), Connection::Stale, "{broken}");
        for (write, allowed) in [(acknowledge(), may_acknowledge), (alerts(), may_set_alerts)] {
            assert_eq!(desk.picture().can_write(&write), allowed, "{broken}");
            desk.did.clear();
            desk.tell(Event::Act(write));
            assert_eq!(desk.writes().len(), usize::from(allowed), "{broken}");
        }
    }
}

#[test]
fn w3_without_a_stream_a_write_needs_what_was_read_just_now() {
    let mut desk = Desk::live();
    desk.streams = false;
    desk.cut(None, None);
    desk.run(8_500);
    let acknowledge = Write::Acknowledge("inc_004".into());
    assert!(desk.picture().can_write(&acknowledge));
    desk.hub.failing = Some("/incidents");
    desk.run(21_000);
    assert!(!desk.picture().can_write(&acknowledge));
}

#[test]
fn n7_rings_while_another_part_of_the_hub_stays_broken() {
    let mut desk = Desk::live();
    desk.hub.failing = Some("/silences");
    desk.tell(Event::Woke);
    let id = open(&mut desk, "wake");
    desk.run(62_000);
    assert_eq!(desk.connection(), Connection::Stale);
    assert_eq!(desk.notices(), [format!("{id} 0")]);
}

#[test]
fn c5_who_you_are_that_cannot_be_read_is_old_after_ten_seconds_too() {
    let mut desk = Desk::live();
    desk.hub.failing = Some("");
    desk.cut(Some(401), None);
    desk.run(9_000);
    assert_eq!(desk.connection(), Connection::Live);
    desk.run(1_000);
    assert_eq!(desk.connection(), Connection::Stale);
}
