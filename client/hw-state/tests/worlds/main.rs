mod hub;

use std::{
    collections::{BTreeMap, BTreeSet, VecDeque},
    env, mem,
    sync::Arc,
};

use hub::{Hub, START, result};
use hw_state::{
    Clock, Connection, Effect, Event, Filter, Incident, IncidentStatus, Lost, Notice, Picture,
    Range, Reply, Screen, State, Subject, Write, step,
};
use serde_json::json;

const LATENESS: u64 = 30;
const EVERY_PAGE: [&str; 9] = [
    "/me",
    "/hub/status",
    "/hub/settings",
    "/hosts?limit=200",
    "/events?limit=6",
    "?status=open&limit=200",
    "?status=ack&limit=200",
    "/silences?limit=200",
    "/maintenance-windows?limit=200",
];

struct Dice(u64);

impl Dice {
    fn next(&mut self) -> u64 {
        self.0 = self.0.wrapping_add(0x9e37_79b9_7f4a_7c15);
        let mixed = (self.0 ^ (self.0 >> 30)).wrapping_mul(0xbf58_476d_1ce4_e5b9);
        let mixed = (mixed ^ (mixed >> 27)).wrapping_mul(0x94d0_49bb_1331_11eb);
        mixed ^ (mixed >> 31)
    }

    fn below(&mut self, end: u64) -> u64 {
        self.next() % end
    }

    fn chance(&mut self, percent: u64) -> bool {
        self.below(100) < percent
    }

    fn pick<T: Clone>(&mut self, of: &[T]) -> T {
        of[self.below(of.len() as u64) as usize].clone()
    }
}

#[derive(Clone, Copy, PartialEq)]
enum Network {
    Fine,
    Refusing,
    Silent,
}

enum Due {
    Hub { id: u32, path: String, writes: bool },
    Stream { conn: u32, seen: Option<u64> },
    App(Event),
    Beat,
}

fn time_of(incident: &Incident) -> (String, i64) {
    (incident.id.clone(), incident.reopened_at.unwrap().0)
}

struct Listener {
    conn: u32,
    cursor: u64,
    last_at: u64,
}

struct World {
    dice: Dice,
    now: u64,
    slept: u64,
    wall: i64,
    slowest: u64,
    network: Network,
    hub: Hub,
    state: State,
    queue: BTreeMap<(u64, u64), Due>,
    queued: u64,
    newest: u32,
    listeners: Vec<Listener>,
    heard: u64,
    contact: u64,
    openings: VecDeque<u64>,
    log: Vec<String>,
    revisions: BTreeMap<String, u64>,
    counts: Option<BTreeMap<String, i64>>,
    rang: BTreeSet<String>,
    uncounted: BTreeSet<(String, i64)>,
    passed_over: BTreeSet<(String, i64)>,
    woke: i64,
    long_break: bool,
    cancelled: BTreeSet<u32>,
    asked: BTreeMap<u32, String>,
    missed: BTreeMap<String, u64>,
    shown: BTreeSet<String>,
    summed: BTreeSet<String>,
    refused: bool,
    told_the_end: bool,
    kept: Vec<(Arc<Picture>, String)>,
    seed: u64,
}

impl World {
    fn new(seed: u64) -> Self {
        let mut dice = Dice(seed.wrapping_mul(0x2545_f491_4f6c_dd1d));
        let slowest = dice.pick(&[20, 150, 600, 2_500]);
        let mut world = Self {
            dice,
            now: 0,
            slept: 0,
            wall: 0,
            slowest,
            network: Network::Fine,
            hub: Hub::new(),
            state: State::default(),
            queue: BTreeMap::new(),
            queued: 0,
            newest: 0,
            listeners: vec![],
            heard: 0,
            contact: 0,
            openings: VecDeque::new(),
            log: vec![],
            revisions: BTreeMap::new(),
            counts: None,
            rang: BTreeSet::new(),
            uncounted: BTreeSet::new(),
            passed_over: BTreeSet::new(),
            woke: 0,
            long_break: false,
            cancelled: BTreeSet::new(),
            asked: BTreeMap::new(),
            missed: BTreeMap::new(),
            shown: BTreeSet::new(),
            summed: BTreeSet::new(),
            refused: false,
            told_the_end: false,
            kept: vec![],
            seed,
        };
        world.later(15_000, Due::Beat);
        world
    }

    fn told(&self, what: &str) -> String {
        let log = self.log.join("\n");
        format!("WORLD_SEED={} at {}: {what}\n{log}", self.seed, self.now)
    }

    fn note(&mut self, what: impl AsRef<str>) {
        let connection = self.state.picture().connection;
        self.log
            .push(format!("{} {connection:?} {}", self.now, what.as_ref()));
    }

    fn later(&mut self, ms: u64, due: Due) {
        self.at(self.now + ms, due);
    }

    fn at(&mut self, at: u64, due: Due) {
        self.queued += 1;
        self.queue.insert((at, self.queued), due);
    }

    fn way(&mut self) -> u64 {
        1 + self.dice.below(self.slowest)
    }

    fn app(&mut self, event: Event) {
        let acted = matches!(event, Event::Act(_));
        match &event {
            Event::Bytes { conn, .. } if *conn == self.newest => {
                self.heard = self.now;
                self.long_break |= self.now - self.contact >= 120_000;
                self.contact = self.now;
            }
            Event::Answered {
                id,
                reply: Ok(reply),
            } if !self.cancelled.contains(id) => {
                self.long_break |= self.now - self.contact >= 120_000;
                self.contact = self.now;
                self.refused |= reply.status == 401;
                if let Some(path) = self.asked.remove(id) {
                    if reply.status == 200 {
                        self.missed.remove(&path);
                    } else {
                        self.missed.entry(path).or_insert(self.now);
                    }
                }
            }
            _ => {}
        }
        let before = self.state.picture();
        let clock = Clock {
            mono_ms: self.now - self.slept,
            wall_ms: START + self.now as i64 + self.wall,
        };
        if env::var("WORLD_TRACE").is_ok() {
            let text = match &event {
                Event::Bytes { conn, bytes } => {
                    format!("{conn} {:?}", String::from_utf8_lossy(bytes))
                }
                other => format!("{other:?}"),
            };
            eprintln!("{} {text:.300}", self.now);
        }
        let effects = step(&mut self.state, event, clock);
        let written = effects
            .iter()
            .filter(|one| matches!(one, Effect::Write { .. }))
            .count();
        assert!(
            written <= usize::from(acted),
            "{}",
            self.told("C: a write nobody asked for")
        );
        let changed = effects.contains(&Effect::Changed);
        assert!(
            changed || before == self.state.picture(),
            "{}",
            self.told("a change was not told")
        );
        self.rang.clear();
        for effect in effects {
            self.effect(effect);
        }
        self.check();
    }

    fn effect(&mut self, effect: Effect) {
        match effect {
            Effect::OpenStream {
                conn,
                last_event_id,
            } => {
                self.openings.retain(|at| self.now - at < 60_000);
                self.openings.push_back(self.now);
                assert!(
                    self.openings.len() <= 20,
                    "{}",
                    self.told("E: too many streams")
                );
                self.listeners.clear();
                self.newest = conn;
                let seen = last_event_id.map(|id| id.parse().unwrap());
                let way = self.way();
                self.later(way, Due::Stream { conn, seen });
            }
            Effect::CloseStream => {
                self.listeners.clear();
                self.newest = 0;
            }
            Effect::Read { id, path } => {
                if !path.contains("host_id=") && EVERY_PAGE.iter().any(|one| path.ends_with(one)) {
                    self.asked.insert(id, path.clone());
                }
                self.send(id, path, false);
            }
            Effect::Write { id, path, .. } => self.send(id, path, true),
            Effect::Notify(Notice::Incident(incident)) => {
                self.ring(&incident, false);
                self.shown.insert(incident.id.clone());
            }
            Effect::Notify(Notice::Summary { incidents }) => {
                assert!(incidents.len() > 1, "{}", self.told("F: a summary of one"));
                for incident in &incidents {
                    self.ring(incident, true);
                }
                self.summed
                    .extend(incidents.iter().map(|one| one.id.clone()));
            }
            Effect::Withdraw(Subject::Incident(id)) => {
                assert!(
                    self.shown.remove(&id),
                    "{}",
                    self.told("F: withdrew what was not shown")
                );
            }
            Effect::Withdraw(Subject::Summary) => self.summed.clear(),
            Effect::Notify(Notice::SessionEnded) => {
                assert!(
                    !mem::replace(&mut self.told_the_end, true),
                    "{}",
                    self.told("I: told twice that the session ended")
                );
            }
            Effect::Withdraw(Subject::SessionEnded) => {
                assert!(
                    mem::take(&mut self.told_the_end),
                    "{}",
                    self.told("I: took back what was not told")
                );
            }
            Effect::Cancel { id } => {
                self.cancelled.insert(id);
            }
            Effect::DropConnections | Effect::Acted { .. } | Effect::Changed => {}
        }
    }

    fn ring(&mut self, incident: &Incident, summed: bool) {
        let (id, count) = (&incident.id, incident.notify_count);
        let Some(counts) = &self.counts else {
            panic!("{}", self.told("F: rang for what was there at the start"))
        };
        let known = counts.get(id).copied().unwrap_or(0);
        let open_for = self.shown_now() - incident.reopened_at.unwrap().0;
        let time = time_of(incident);
        let higher = count > known.max(self.uncounted.contains(&time).into());
        let uncounted = count == 0 && open_for >= 60_000 && !self.uncounted.contains(&time);
        assert!(
            higher || uncounted || summed && self.summed.contains(id),
            "{}",
            self.told(&format!("F: {id} rang for nothing"))
        );
        assert!(
            count <= self.hub.alerts[id].count,
            "{}",
            self.told("F: a count the hub never had")
        );
        assert!(
            !summed || !higher || self.long_break,
            "{}",
            self.told("F: a summary without a break")
        );
        if uncounted {
            self.uncounted.insert(time);
        }
        self.rang.insert(id.clone());
    }

    fn shown_now(&self) -> i64 {
        START + self.now as i64 + self.wall + self.state.picture().hub_ahead_ms
    }

    fn send(&mut self, id: u32, path: String, writes: bool) {
        let way = self.way();
        match self.network {
            Network::Fine => self.later(way, Due::Hub { id, path, writes }),
            Network::Refusing => self.later(
                way,
                Due::App(Event::Answered {
                    id,
                    reply: Err(Lost::Network),
                }),
            ),
            Network::Silent => {}
        }
    }

    fn check(&mut self) {
        let picture = self.state.picture();
        if picture.connection == Connection::Live {
            let silent = self.now - self.heard;
            assert!(
                silent < 45_000 + LATENESS,
                "{}",
                self.told("B: Live without data")
            );
            let missed = self
                .missed
                .iter()
                .find(|(_, at)| self.now - **at > 10_000 + LATENESS);
            assert!(
                missed.is_none(),
                "{}",
                self.told(&format!("H: Live without an answer for {missed:?}"))
            );
        }
        assert!(
            picture.connection != Connection::SignedOut,
            "{}",
            self.told("G: signed out")
        );
        let ended = picture.connection == Connection::SessionEnded;
        assert_eq!(
            ended,
            self.told_the_end,
            "{}",
            self.told("I: nobody was told that the session ended")
        );
        assert!(
            !ended || self.refused,
            "{}",
            self.told("G: the session ended by itself")
        );
        let Some(data) = &picture.data else { return };
        for host in data.hosts.iter() {
            let shown: u64 = host.status_reason.as_ref().unwrap()[1..].parse().unwrap();
            let newest = self.revisions.entry(host.id.clone()).or_default();
            let clock_was_back = self.hub.clocks_back.contains(&host.id);
            if shown < *newest && !clock_was_back {
                let what = format!("D: {} went from r{newest} to r{shown}", host.id);
                panic!("{}", self.told(&what));
            }
            *newest = shown;
        }
        if let Some(known) = &self.counts {
            let before = |id: &String| known.get(id).copied().unwrap_or(0);
            let open = data.open.items.iter();
            let told =
                |one: &Incident| before(&one.id).max(self.uncounted.contains(&time_of(one)).into());
            let mut higher = open.filter(|one| one.notify_count > told(one));
            assert!(
                higher.all(|one| self.rang.contains(&one.id)),
                "{}",
                self.told("F: a higher count did not ring")
            );
        } else {
            let open = data.open.items.iter();
            self.passed_over = open.map(|one| time_of(one)).collect();
        }
        let goes_on = |time: &(String, i64)| {
            let mut all = data.open.items.iter().chain(&data.acknowledged.items);
            all.any(|one| time_of(one) == *time)
        };
        self.uncounted.retain(goes_on);
        self.passed_over.retain(goes_on);
        let mut counts = BTreeMap::new();
        for one in data.open.items.iter().chain(&data.acknowledged.items) {
            let count = counts.entry(one.id.clone()).or_insert(one.notify_count);
            *count = one.notify_count.max(*count);
        }
        self.counts.get_or_insert_default().extend(counts);
        if self.dice.chance(1) && self.kept.len() < 3 {
            let text = format!("{picture:?}");
            self.kept.push((picture, text));
        }
    }

    fn say(&mut self) {
        for at in 0..self.listeners.len() {
            let Listener {
                conn,
                cursor,
                last_at,
            } = self.listeners[at];
            for (id, text) in self.hub.after(cursor) {
                self.listeners[at].cursor = id;
                let last_at = self.listeners[at].last_at.max(last_at);
                self.listeners[at].last_at = self.speak(conn, last_at, &text);
            }
        }
    }

    fn speak(&mut self, conn: u32, last_at: u64, text: &str) -> u64 {
        let way = self.way();
        let at = last_at.max(self.now + way);
        let cut = self.dice.below(text.len() as u64) as usize;
        for bytes in [&text.as_bytes()[..cut], &text.as_bytes()[cut..]] {
            if !bytes.is_empty() {
                self.at(
                    at,
                    Due::App(Event::Bytes {
                        conn,
                        bytes: bytes.to_vec(),
                    }),
                );
            }
        }
        at
    }

    fn end_streams(&mut self) {
        for listener in mem::take(&mut self.listeners) {
            let ended = Event::StreamEnded {
                conn: listener.conn,
                status: None,
                retry_after_seconds: None,
            };
            self.at(listener.last_at.max(self.now + 1), Due::App(ended));
        }
    }

    fn deliver(&mut self, due: Due) {
        self.hub.now = START + self.now as i64;
        match due {
            Due::App(event) => self.app(event),
            Due::Beat => {
                for at in 0..self.listeners.len() {
                    let Listener { conn, last_at, .. } = self.listeners[at];
                    self.listeners[at].last_at = self.speak(conn, last_at, ":keepalive\n\n");
                }
                self.later(15_000, Due::Beat);
            }
            Due::Hub { id, path, writes } => {
                let reply = match self.hub.up {
                    true if writes => self.hub.write(&path),
                    true => self.hub.answer(&path),
                    false => (502, "<html>".into()),
                };
                self.say();
                let (way, (status, body)) = (self.way(), reply);
                match self.network {
                    Network::Silent => {}
                    Network::Refusing => self.later(
                        way,
                        Due::App(Event::Answered {
                            id,
                            reply: Err(Lost::Network),
                        }),
                    ),
                    Network::Fine => {
                        let reply = Ok(Reply {
                            status,
                            retry_after_seconds: None,
                            body,
                        });
                        self.later(way, Due::App(Event::Answered { id, reply }));
                    }
                }
            }
            Due::Stream { conn, .. } if conn != self.newest => {}
            Due::Stream { conn, seen } => {
                let status = match (self.network, self.hub.up) {
                    (Network::Silent, _) => return,
                    (Network::Refusing, _) => Some(None),
                    (_, false) => Some(Some(502)),
                    _ if self.hub.refuses || self.hub.revoked => Some(Some(401)),
                    _ => None,
                };
                if let Some(status) = status {
                    let ended = Event::StreamEnded {
                        conn,
                        status,
                        retry_after_seconds: Some(7),
                    };
                    return self.later(1, Due::App(ended));
                }
                let (text, cursor) = self.hub.greet(seen);
                let last_at = self.speak(conn, 0, &text);
                self.listeners = vec![Listener {
                    conn,
                    cursor,
                    last_at,
                }];
                self.say();
            }
        }
    }

    fn run(&mut self, ms: u64) {
        let end = self.now + ms;
        loop {
            let wake = self
                .state
                .wake_at()
                .map(|at| (at + self.slept).max(self.now));
            let wake = wake.map(|at| at + self.dice.below(LATENESS));
            let next = self.queue.first_key_value().map(|((at, _), _)| *at);
            let first = wake.into_iter().chain(next).min().unwrap_or(end);
            if first > end {
                self.now = end;
                return;
            }
            self.now = self.now.max(first);
            if next == Some(first) {
                let (_, due) = self.queue.pop_first().unwrap();
                self.deliver(due);
            } else {
                self.app(Event::Tick);
            }
        }
    }

    fn sleep(&mut self, ms: u64) {
        let (end, lost) = (self.now + ms, self.dice.chance(50));
        while let Some(entry) = self
            .queue
            .first_entry()
            .filter(|entry| entry.key().0 <= end)
        {
            let ((at, _), due) = entry.remove_entry();
            self.now = self.now.max(at);
            match due {
                Due::App(_) if lost => {}
                Due::App(event) => self.at(end + 1, Due::App(event)),
                due => self.deliver(due),
            }
        }
        if lost {
            self.listeners.clear();
        }
        self.now = end;
        self.slept += ms;
    }

    fn change(&mut self) {
        self.hub.now = START + self.now as i64;
        let servers: Vec<String> = self.hub.servers.keys().cloned().collect();
        let alerts: Vec<String> = self.hub.alerts.keys().cloned().collect();
        let (server, alert) = (self.dice.pick(&servers), self.dice.pick(&alerts));
        let status = self.dice.pick(&["ok", "warn", "crit"]);
        match self.dice.below(15) {
            0..=2 => {
                let clock_back = self.dice.chance(5);
                self.hub
                    .update(&server, false, clock_back, |one| one.status = status)
            }
            3 => self
                .hub
                .update(&server, false, false, |one| one.online = !one.online),
            4 => self.hub.update(&server, true, false, |one| one.name += "x"),
            5 => self.hub.create(),
            6 if servers.len() > 1 => self.hub.delete(&server),
            7 => self.hub.open_alert(),
            8 | 9 => {
                let one = self.hub.alerts.get_mut(&alert).unwrap();
                if one.status == "open" {
                    one.count += 1;
                    self.hub.tell_alert(&alert, "updated");
                }
            }
            10 => {
                let status = self.dice.pick(&["open", "ack", "resolved"]);
                self.hub.move_alert(&alert, status);
            }
            11 => {
                self.hub.mark += 1;
                self.hub.role = self.dice.pick(&["admin", "viewer"]);
                self.hub.offline = self.dice.chance(50);
                self.hub.publish("hub.status_changed", json!({}));
            }
            12 => {
                self.hub.muted += 1;
                self.hub.grouped = self.dice.chance(50);
                self.hub.publish(
                    "rule.state_changed",
                    json!({ "rule_id": "rul_1", "state": "muted" }),
                );
            }
            13 => {
                let id = format!("chk_{}", self.dice.below(5));
                let n = self
                    .hub
                    .results
                    .contains_key(&id)
                    .then(|| self.dice.below(1_000));
                self.hub.results.insert(id.clone(), n);
                let result = n.map(result);
                let data = json!({ "check_id": id, "status": "ok", "last_result": result });
                self.hub.publish("check.updated", data);
            }
            _ => self.hub.publish("something.new", json!([1])),
        }
        self.say();
    }

    fn screen(&mut self) -> Option<Screen> {
        let id = format!("hst_{:03}", 1 + self.dice.below(5));
        let open = self
            .dice
            .chance(40)
            .then(|| format!("inc_{:03}", 4 + self.dice.below(4)));
        let status = self
            .dice
            .pick(&[IncidentStatus::Open, IncidentStatus::Resolved]);
        let list = Filter {
            status,
            group: None,
            search: String::new(),
            want: 50,
        };
        match self.dice.below(6) {
            0 => None,
            1 => Some(Screen::Plain),
            2 => Some(Screen::Overview),
            3 => Some(Screen::Host {
                id,
                range: self.dice.pick(&[Range::Hour, Range::Week]),
                mount: None,
            }),
            _ => Some(Screen::Incidents { list, open }),
        }
    }

    fn act(&mut self) {
        let what = self.dice.below(24);
        self.note(format!("act {what}"));
        match what {
            0..=6 => self.change(),
            7 | 8 => (0..4).for_each(|_| self.change()),
            9 => self.end_streams(),
            10 => self.network = self.dice.pick(&[Network::Refusing, Network::Silent]),
            11 => self.network = Network::Fine,
            12 => {
                self.hub.up = false;
                self.end_streams();
                let forward = self.dice.chance(70);
                self.hub.restart(forward);
            }
            13 => self.hub.up = true,
            14 => self.hub.forget(),
            15 => {
                self.hub.failing = self.dice.pick(&[
                    None,
                    None,
                    Some(""),
                    Some("/hosts"),
                    Some("/silences"),
                    Some("/events"),
                ])
            }
            16 => {
                self.hub.refuses = !self.hub.refuses;
                let off = self.dice.pick(&[0, 90_000_000]);
                self.woke += (off - self.hub.clock_off).max(0);
                self.hub.clock_off = off;
                self.end_streams();
            }
            17 => {
                let ms = self.dice.pick(&[800, 4_000, 20_000, 200_000, 9_000_000]);
                self.note(format!("sleep {ms}"));
                self.sleep(ms);
                if ms > 3_600_000 {
                    self.woke = START + self.now as i64 + self.hub.clock_off;
                }
                let woken = self.dice.chance(30);
                self.app(if woken { Event::Woke } else { Event::Tick });
            }
            18 => {
                let set = self.dice.pick(&[-7_200_000, -3_000, 3_000, 7_200_000]);
                self.wall += set;
                if set > 3_600_000 {
                    self.woke = START + self.now as i64 + self.hub.clock_off;
                }
                self.long_break = true;
                self.app(Event::Tick);
            }
            19 => {
                let screen = self.screen();
                self.app(Event::Show(screen));
            }
            20 => {
                for _ in 0..self.dice.pick(&[1, 3, 40]) {
                    self.app(Event::Retry);
                    self.run(100);
                }
            }
            21 => {
                let id = format!("inc_{:03}", 4 + self.dice.below(3));
                let write = self
                    .dice
                    .pick(&[Write::Acknowledge, Write::Resolve, Write::Reopen])(
                    id
                );
                self.app(Event::Act(write.clone()));
                self.app(Event::Act(write));
            }
            22 => {
                for at in 0..self.listeners.len() {
                    let Listener { conn, last_at, .. } = self.listeners[at];
                    self.speak(conn, last_at, "id: 1\nevent: bye\ndata: {}\n\n");
                }
                self.listeners.clear();
            }
            _ if self.dice.chance(20) => self.hub.revoked = true,
            _ => {}
        }
    }

    fn compare(&mut self) {
        let picture = self.state.picture();
        let Some(data) = &picture.data else {
            panic!("{}", self.told("A: nothing is shown"))
        };
        self.hub.page = usize::MAX;
        let truth = |path: &str| self.hub.answer(path).1;
        let hosts: hw_state::HostPage =
            serde_json::from_str(&truth("/api/v1/hosts?limit=200")).unwrap();
        let brief = |host: &hw_state::Host| {
            let sampled = host.latest.as_ref().map(|latest| latest.sampled_at);
            (
                host.id.clone(),
                host.name.clone(),
                host.status_reason.clone(),
                sampled,
                host.presence.state.clone(),
                host.presence.offline_since,
            )
        };
        let shown: Vec<_> = data.hosts.iter().map(|host| brief(host)).collect();
        let there: Vec<_> = hosts.items.iter().map(brief).collect();
        assert_eq!(shown, there, "{}", self.told("A: the servers"));
        let state: hw_state::HubStatus =
            serde_json::from_str(&truth("/api/v1/hub/status")).unwrap();
        let hub = hw_state::HubStatus {
            now: data.hub.now,
            ..state
        };
        assert_eq!(*data.hub, hub, "{}", self.told("A: the hub"));
        assert_eq!(
            *data.me,
            serde_json::from_str(&truth("/api/v1/me")).unwrap(),
            "{}",
            self.told("A: me")
        );
        let settings = serde_json::from_str(&truth("/api/v1/hub/settings")).unwrap();
        assert_eq!(*data.settings, settings, "{}", self.told("A: the settings"));
        assert_eq!(
            data.events[0].text,
            format!("{} {}", self.hub.ever.len(), self.hub.alerts.len()),
            "{}",
            self.told("A: the events")
        );
        for (incidents, status) in [(&data.open, "open"), (&data.acknowledged, "ack")] {
            let shown: Vec<_> = incidents
                .items
                .iter()
                .map(|one| (&one.id, one.notify_count))
                .collect();
            let there = self
                .hub
                .alerts
                .iter()
                .filter(|(_, one)| one.status == status);
            let there: Vec<_> = there.map(|(id, one)| (id, one.count)).collect();
            assert_eq!(shown, there, "{}", self.told("A: the incidents"));
        }
        assert_eq!(
            data.counts.open as usize,
            data.open.items.len(),
            "{}",
            self.told("A: the counts")
        );
        for (id, one) in &self.hub.alerts {
            let time = (id.clone(), one.since);
            let old = self.passed_over.contains(&time)
                || one.since <= self.woke + 2 * self.slowest as i64 + 3_000;
            let open_for = START + self.now as i64 + self.hub.clock_off - one.since;
            let quiet = one.status == "open" && one.count == 0 && !old && open_for > 70_000;
            assert!(
                !quiet || self.uncounted.contains(&time),
                "{}",
                self.told(&format!("F: {id} never rang"))
            );
        }
        let muted = format!("m{}", self.hub.muted);
        assert_eq!(
            data.silences[0].reason.as_ref(),
            Some(&muted),
            "{}",
            self.told("A: the silences")
        );
        assert_eq!(
            data.windows[0].name,
            muted,
            "{}",
            self.told("A: the windows")
        );
        if self.hub.grouped {
            let checks = data.checks.iter().map(|check| &check.id);
            assert!(
                checks.eq(self.hub.results.keys()) || data.checks.len() < self.hub.results.len(),
                "{}",
                self.told("A: the checks")
            );
        }
        let hub_now = START + self.now as i64 + self.hub.clock_off;
        let shown_now = START + self.now as i64 + self.wall + picture.hub_ahead_ms;
        let off = hub_now.abs_diff(shown_now);
        assert!(
            off <= 2 * self.slowest + 3_000,
            "{}",
            self.told(&format!("A: the hub clock is {off} ms off"))
        );
        if let Some(view) = &picture.view {
            for (read, answer) in view.parts.values() {
                let (status, body) = self.hub.answer(&read.path(None));
                if status == 200 {
                    assert_eq!(
                        **answer,
                        read.decode(&body).unwrap(),
                        "{}",
                        self.told("A: the page")
                    );
                }
            }
        }
    }

    fn end(&mut self) {
        self.note("everything works again");
        self.network = Network::Fine;
        self.hub.up = true;
        self.hub.failing = None;
        self.hub.refuses = false;
        if self.hub.revoked {
            self.hub.revoked = false;
            self.app(Event::SignedIn);
        }
        self.run(10_000);
        if self.state.picture().connection == Connection::SessionEnded {
            if self.dice.chance(50) {
                self.app(Event::Retry);
            } else {
                self.run(300_000);
            }
        }
        for _ in 0..self.dice.below(3) {
            self.change();
        }
        let waits_for_its_turn = self.openings.len() >= 20;
        self.run(if waits_for_its_turn { 65_000 } else { 60_000 });
        self.compare();
        for id in &self.shown {
            assert_eq!(
                self.hub.alerts[id].status,
                "open",
                "{}",
                self.told("F: a closed incident is still shown")
            );
        }
        self.run(40_000);
        assert_eq!(
            self.state.picture().connection,
            Connection::Live,
            "{}",
            self.told("not Live")
        );
        self.compare();
        for (picture, text) in &self.kept {
            assert_eq!(
                format!("{picture:?}"),
                *text,
                "{}",
                self.told("a published picture changed")
            );
        }
    }
}

fn play(seed: u64) {
    let mut world = World::new(seed);
    if world.dice.chance(70) {
        let screen = world.screen();
        world.app_before_sign_in(screen);
    }
    world.app(Event::SignedIn);
    for _ in 0..4 + world.dice.below(20) {
        let wait = world
            .dice
            .pick(&[0, 10, 150, 1_000, 4_000, 15_000, 50_000, 130_000]);
        world.run(wait);
        world.act();
    }
    world.end();
}

impl World {
    fn app_before_sign_in(&mut self, screen: Option<Screen>) {
        let clock = Clock {
            mono_ms: 0,
            wall_ms: START,
        };
        assert!(
            step(&mut self.state, Event::Show(screen), clock)
                .iter()
                .all(|one| *one == Effect::Changed)
        );
    }
}

#[test]
fn random_worlds_keep_every_property() {
    let number = |name: &str| {
        env::var(name)
            .ok()
            .map(|value| value.parse::<u64>().unwrap())
    };
    if let Some(seed) = number("WORLD_SEED") {
        return play(seed);
    }
    let runs = number("WORLD_RUNS").unwrap_or(10_000);
    let threads = std::thread::available_parallelism().map_or(1, |n| n.get() as u64);
    std::thread::scope(|scope| {
        for thread in 0..threads {
            scope.spawn(move || (thread..runs).step_by(threads as usize).for_each(play));
        }
    });
}
