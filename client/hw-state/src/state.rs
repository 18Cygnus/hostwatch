use alloc::{
    collections::{BTreeMap, BTreeSet, VecDeque},
    string::String,
    sync::Arc,
    vec,
    vec::Vec,
};
use core::{iter, mem};

use serde::Deserialize;
use serde_json::Value;

use crate::{
    notices::{Bell, Notice, Subject},
    picture::{Connection, Data, Fresh, Picture, View, kept},
    screen::{Part, Screen, part},
    sse::{Parser, Said},
    types::*,
    wire::{Answer, Failure, Happened, HostUpdated, Lost, Page, Read, Reply, Write},
};

const GRACE: u64 = 3_000;
const POLLING_AFTER: u64 = 60_000;
const POLL: u64 = 5_000;
const ASK_AGAIN: u64 = 300_000;
const RENEW: u64 = 30 * 60_000;
const GATHER: u64 = 200;
const GREETING: u64 = 100;
const CATCH_UP: u64 = 10_000;
const GIVE_UP: u64 = 30_000;
const NO_FIRST_BYTE: u64 = 10_000;
const IDLE: u64 = 45_000;
const STEADY: u64 = 10_000;
const LONGEST_PAUSE: u64 = 30_000;
const LONGEST_ASKED_PAUSE: u64 = 60_000;
const MINUTE: u64 = 60_000;
const STREAMS_A_MINUTE: usize = 20;
const MUTES: u64 = 15_000;
const LATE: i64 = 60_000;
const SETTLING: u64 = 5_000;
const CLOCK_JUMP: i64 = 5_000;
const LONG_BREAK: u64 = 120_000;
const LONG_SLEEP: i64 = 3_600_000;
const JUST_READ: u64 = 15_000;
const SEEN: usize = 20;
const OLDEST_HUB: [u32; 3] = [0, 1, 1];

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Clock {
    pub mono_ms: u64,
    pub wall_ms: i64,
}

#[derive(Clone, Debug)]
pub enum Event {
    SignedIn,
    SignedOut,
    Show(Option<Screen>),
    Act(Write),
    Retry,
    Woke,
    Tick,
    Bytes {
        conn: u32,
        bytes: Vec<u8>,
    },
    StreamEnded {
        conn: u32,
        status: Option<u16>,
        retry_after_seconds: Option<u64>,
    },
    Answered {
        id: u32,
        reply: Result<Reply, Lost>,
    },
}

#[derive(Clone, Debug, PartialEq)]
pub enum Effect {
    OpenStream {
        conn: u32,
        last_event_id: Option<String>,
    },
    CloseStream,
    Read {
        id: u32,
        path: String,
    },
    Write {
        id: u32,
        method: &'static str,
        path: String,
        body: String,
    },
    Cancel {
        id: u32,
    },
    DropConnections,
    Acted {
        write: Write,
        outcome: Outcome,
    },
    Notify(Notice),
    Withdraw(Subject),
    Changed,
}

#[derive(Clone, Debug, PartialEq)]
pub enum Outcome {
    Done(Option<Arc<Incident>>),
    Refused(Failure),
    Unknown,
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
enum Phase {
    #[default]
    SignedOut,
    In,
    SessionEnded,
    HubTooOld,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
enum Owner {
    Round,
    View,
    Doubt,
}

struct Fetch {
    owner: Owner,
    read: Read,
    items: Vec<Value>,
    sent_at: u64,
}

struct Sending {
    write: Write,
    sent_at: u64,
}

#[derive(Default)]
struct Stream {
    conn: u32,
    parser: Parser,
    open: bool,
    greeted_at: Option<u64>,
    openings: VecDeque<u64>,
    last_id: Option<String>,
    pause: u64,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
enum Timer {
    Greeting,
    Gather,
    Poll,
    Renew,
    Reconnect,
    Silent,
    Look,
    Mutes,
    Bell,
    Pull,
    Old,
}

#[derive(Default)]
pub struct State {
    picture: Arc<Picture>,
    clock: Option<Clock>,
    now: u64,
    drift: i64,
    phase: Phase,
    stream: Stream,
    was_greeted: bool,
    reachable: bool,
    down: Option<u64>,
    heard: Option<u64>,
    contact: u64,
    fresh: u64,
    old_at: Option<u64>,
    missed: bool,
    unread: BTreeSet<Read>,
    landed: BTreeMap<Read, u64>,
    wanted: BTreeSet<Read>,
    round: Option<BTreeMap<Read, Answer>>,
    held: Vec<(Option<u64>, Happened)>,
    applied: u64,
    skipped: BTreeMap<Read, usize>,
    next_id: u32,
    fetches: BTreeMap<u32, Fetch>,
    writes: BTreeMap<u32, Sending>,
    due: BTreeSet<Read>,
    seen: VecDeque<(Read, Arc<Answer>)>,
    shown_at: Option<u64>,
    pulled_at: u64,
    hosts_read_at: u64,
    bell: Bell,
    timers: BTreeMap<Timer, u64>,
    changed: bool,
    out: Vec<Effect>,
}

fn everything() -> impl Iterator<Item = Read> {
    [
        Read::Me,
        Read::Hub,
        Read::Settings,
        Read::Hosts,
        Read::Events,
        Read::Silences,
        Read::Windows,
    ]
    .into_iter()
    .chain(incidents())
}

fn belongs_to_every_page(read: &Read) -> bool {
    *read == Read::Checks { host: None } || everything().any(|one| one == *read)
}

fn incidents() -> impl Iterator<Item = Read> {
    [
        Read::Counts { group: None },
        Read::Active(IncidentStatus::Open),
        Read::Active(IncidentStatus::Ack),
    ]
    .into_iter()
}

fn too_old(version: &str) -> bool {
    let mut numbers = version
        .split(['.', '-', '+'])
        .map_while(|part| part.parse::<u32>().ok());
    let found = [(); 3].map(|()| numbers.next());
    matches!(found, [Some(a), Some(b), Some(c)] if [a, b, c] < OLDEST_HUB)
}

pub fn step(state: &mut State, event: Event, clock: Clock) -> Vec<Effect> {
    state.tell_time(clock);
    match event {
        Event::SignedIn => state.sign_in(),
        Event::SignedOut => state.sign_out(),
        Event::Show(screen) => state.show(screen),
        Event::Act(write) => state.act(write),
        Event::Retry => state.retry(),
        Event::Woke => state.jumped(),
        Event::Tick => {}
        Event::Bytes { conn, bytes } => state.bytes(conn, &bytes),
        Event::StreamEnded {
            conn,
            status,
            retry_after_seconds,
        } => state.stream_ended(conn, status, retry_after_seconds),
        Event::Answered { id, reply } => state.answered(id, reply),
    }
    state.ring_timers();
    state.look();
    if mem::take(&mut state.changed) {
        state.out.push(Effect::Changed);
    }
    mem::take(&mut state.out)
}

impl State {
    pub fn picture(&self) -> Arc<Picture> {
        self.picture.clone()
    }

    pub fn wake_at(&self) -> Option<u64> {
        let clock = self.clock?;
        let fetches = self.fetches.values().map(|fetch| fetch.sent_at);
        let given_up = fetches.chain(self.writes.values().map(|sending| sending.sent_at));
        let next = self
            .timers
            .values()
            .copied()
            .chain(given_up.map(|at| at + GIVE_UP))
            .min()?;
        Some(clock.mono_ms + next.saturating_sub(self.now))
    }

    fn wall(&self) -> i64 {
        self.clock.unwrap_or_default().wall_ms
    }

    fn edit(&mut self) -> &mut Picture {
        self.changed = true;
        Arc::make_mut(&mut self.picture)
    }

    fn after(&mut self, timer: Timer, ms: u64) {
        self.timers.insert(timer, self.now + ms);
    }

    fn tell_time(&mut self, clock: Clock) {
        let before = self.clock.replace(clock).unwrap_or(clock);
        let passed = clock.mono_ms.saturating_sub(before.mono_ms);
        let apart = clock
            .wall_ms
            .saturating_sub(before.wall_ms)
            .saturating_sub(passed as i64);
        self.now += passed;
        if apart.saturating_abs() <= CLOCK_JUMP {
            self.now += apart.max(0) as u64;
            self.drift += apart.abs();
            if self.drift > CLOCK_JUMP {
                self.drift = 0;
                self.want_soon([Read::Hub]);
            }
            return;
        }
        self.bell.long_break |= apart >= LONG_BREAK as i64;
        if apart >= LONG_SLEEP {
            self.bell.woke = Some(self.now as i64);
        } else if let Some(woke) = &mut self.bell.woke {
            *woke -= apart.max(0);
        }
        self.jumped();
    }

    fn jumped(&mut self) {
        if self.phase == Phase::SignedOut {
            return;
        }
        self.out.push(Effect::DropConnections);
        self.heard = None;
        self.old_at = Some(self.now);
        self.unread.extend(everything());
        self.retry();
    }

    fn sign_in(&mut self) {
        let bell = mem::take(&mut self.bell);
        self.forget();
        self.bell = bell;
        self.enter();
    }

    fn sign_out(&mut self) {
        let notices = self.bell.silence();
        self.forget();
        self.out.extend(notices);
    }

    fn forget(&mut self) {
        self.take_back_the_end();
        self.drop_reads(|_| true);
        for id in mem::take(&mut self.writes).into_keys() {
            self.out.push(Effect::Cancel { id });
        }
        self.close_stream();
        let view = self.picture.view.as_ref().map(|view| View {
            screen: view.screen.clone(),
            parts: BTreeMap::new(),
            error: None,
        });
        *self = Self {
            picture: Arc::new(Picture {
                view,
                ..Picture::default()
            }),
            clock: self.clock,
            now: self.now,
            contact: self.contact,
            next_id: self.next_id,
            stream: Stream {
                conn: self.stream.conn,
                openings: mem::take(&mut self.stream.openings),
                ..Stream::default()
            },
            changed: true,
            out: mem::take(&mut self.out),
            ..Self::default()
        };
    }

    fn take_back_the_end(&mut self) {
        if self.phase == Phase::SessionEnded {
            self.out.push(Effect::Withdraw(Subject::SessionEnded));
        }
    }

    fn enter(&mut self) {
        self.take_back_the_end();
        self.phase = Phase::In;
        self.old_at = Some(self.now);
        self.unread.extend(everything());
        self.reachable = true;
        self.was_greeted = false;
        self.down = None;
        self.timers.remove(&Timer::Poll);
        self.wanted.extend(everything());
        self.after(Timer::Greeting, GREETING);
        self.open_stream();
    }

    fn end(&mut self, phase: Phase) {
        if phase == Phase::SessionEnded && self.phase != phase {
            self.out.push(Effect::Notify(Notice::SessionEnded));
        }
        self.phase = phase;
        self.drop_reads(|_| true);
        self.close_stream();
        self.stream.last_id = None;
        self.applied = 0;
        self.down = None;
        self.round = None;
        self.held.clear();
        self.wanted.clear();
        self.seen.clear();
        self.timers.clear();
        self.after(Timer::Poll, ASK_AGAIN);
    }

    fn is_doubting(&self) -> bool {
        self.fetches
            .values()
            .any(|fetch| fetch.owner == Owner::Doubt)
    }

    fn doubt(&mut self) {
        if self.is_doubting() {
            return;
        }
        self.drop_reads(|_| true);
        self.close_stream();
        self.round = None;
        self.wanted.extend(everything());
        self.timers
            .retain(|timer, _| matches!(timer, Timer::Renew | Timer::Mutes));
        if self.phase == Phase::In {
            self.down.get_or_insert(self.now);
        }
        let read = if self.phase == Phase::HubTooOld {
            Read::Hub
        } else {
            Read::Me
        };
        self.ask(Owner::Doubt, read);
    }

    fn doubt_answered(&mut self, answer: Answer) {
        match (self.phase, answer) {
            (Phase::HubTooOld, Answer::Hub(hub)) if too_old(&hub.version) => {
                self.after(Timer::Poll, ASK_AGAIN)
            }
            (Phase::In, _) => {
                self.after(Timer::Poll, POLL);
                self.reconnect_later(None);
            }
            _ => self.enter(),
        }
    }

    fn retry(&mut self) {
        match self.phase {
            Phase::SignedOut => {}
            Phase::In if !self.is_doubting() => {
                self.open_stream();
                self.start_over();
            }
            _ => {
                self.drop_reads(|owner| owner == Owner::Doubt);
                self.doubt();
            }
        }
    }

    fn start_over(&mut self) {
        self.seen.clear();
        self.restart_round();
        self.read_view_again();
    }

    fn restart_round(&mut self) {
        self.drop_reads(|owner| owner == Owner::Round);
        self.round = None;
        self.wanted.extend(everything());
        self.timers.remove(&Timer::Greeting);
        self.begin();
    }

    fn want_soon(&mut self, parts: impl IntoIterator<Item = Read>) {
        if self.phase != Phase::In {
            return;
        }
        self.wanted.extend(parts);
        if !self.wanted.is_empty() {
            self.timers
                .entry(Timer::Gather)
                .or_insert(self.now + GATHER);
        }
    }

    fn begin(&mut self) {
        if self.phase != Phase::In
            || self.is_doubting()
            || self.round.is_some()
            || self.wanted.is_empty()
        {
            return;
        }
        self.timers.remove(&Timer::Gather);
        let parts = mem::take(&mut self.wanted);
        if everything().all(|part| parts.contains(&part)) {
            self.after(Timer::Renew, RENEW);
        }
        self.round = Some(BTreeMap::new());
        self.missed = false;
        self.old_at.get_or_insert(self.now + CATCH_UP);
        self.unread.extend(parts.iter().cloned());
        for part in parts {
            self.ask(Owner::Round, part);
        }
    }

    fn ask(&mut self, owner: Owner, read: Read) {
        self.send(
            Fetch {
                owner,
                read,
                items: vec![],
                sent_at: self.now,
            },
            None,
        );
    }

    fn send(&mut self, fetch: Fetch, cursor: Option<&str>) {
        self.next_id += 1;
        let (id, path) = (self.next_id, fetch.read.path(cursor));
        self.fetches.insert(
            id,
            Fetch {
                sent_at: self.now,
                ..fetch
            },
        );
        self.out.push(Effect::Read { id, path });
    }

    fn drop_reads(&mut self, of: impl Fn(Owner) -> bool) {
        let gone = self.fetches.extract_if(.., |_, fetch| of(fetch.owner));
        self.out.extend(gone.map(|(id, _)| Effect::Cancel { id }));
    }

    fn answered(&mut self, id: u32, reply: Result<Reply, Lost>) {
        if let Some(sending) = self.writes.remove(&id) {
            return self.wrote(sending.write, reply);
        }
        let Some(mut fetch) = self.fetches.remove(&id) else {
            return;
        };
        let reply = match reply {
            Ok(reply) => reply,
            Err(lost) => return self.failed(fetch, lost.into()),
        };
        self.contacted();
        match reply.status {
            401 if fetch.read == Read::Me || fetch.owner == Owner::Doubt => {
                return self.end(Phase::SessionEnded);
            }
            401 => return self.doubt(),
            404 if matches!(fetch.read, Read::Incident(_)) => return self.got(fetch, Answer::Gone),
            200..=299 => {}
            _ => return self.failed(fetch, Failure::of(&reply, false)),
        }
        let Some(wanted) = fetch.read.wanted() else {
            return match fetch.read.one(&reply.body) {
                Some(answer) => self.got(fetch, answer),
                None => self.failed(fetch, Failure::unread(reply.status)),
            };
        };
        let Ok(page) = serde_json::from_str::<Page>(&reply.body) else {
            return self.failed(fetch, Failure::unread(reply.status));
        };
        fetch.items.extend(page.items);
        match page.next_cursor {
            Some(cursor) if fetch.items.len() < wanted => self.send(fetch, Some(&cursor)),
            cursor => {
                let items = mem::take(&mut fetch.items);
                let (answer, skipped) = fetch.read.list(items, cursor.is_some());
                self.skipped.insert(fetch.read.clone(), skipped);
                let skipped_rows = self.skipped.values().sum();
                self.edit().skipped_rows = skipped_rows;
                self.got(fetch, answer);
            }
        }
    }

    fn got(&mut self, fetch: Fetch, answer: Answer) {
        match fetch.owner {
            Owner::Doubt => self.doubt_answered(answer),
            Owner::View => self.view_got(fetch.read, answer),
            Owner::Round => {
                if let Answer::Hub(hub) = &answer {
                    if too_old(&hub.version) {
                        return self.end(Phase::HubTooOld);
                    }
                    let on_the_way = (self.now - fetch.sent_at) / 2;
                    self.set_hub_time(hub.now.0 + on_the_way as i64);
                }
                let round = self.round.get_or_insert_default();
                round.insert(fetch.read, answer);
                self.land();
            }
        }
    }

    fn failed(&mut self, fetch: Fetch, failure: Failure) {
        match fetch.owner {
            Owner::Doubt => {
                self.after(Timer::Poll, POLL);
                if self.phase == Phase::In {
                    self.old_at.get_or_insert(self.now + CATCH_UP);
                    self.unread.insert(fetch.read);
                    self.reconnect_later(None);
                }
            }
            Owner::View => {
                self.due.insert(fetch.read);
                if let Some(view) = &mut self.edit().view {
                    view.error = Some(failure);
                }
                self.after(Timer::Old, POLL);
            }
            Owner::Round => {
                self.missed = true;
                self.wanted.insert(fetch.read);
                self.reachable = !failure.unreachable();
                if !self.reachable {
                    let rest = self
                        .fetches
                        .values()
                        .filter(|other| other.owner == Owner::Round);
                    self.wanted.extend(rest.map(|other| other.read.clone()));
                    self.drop_reads(|owner| owner == Owner::Round);
                }
                self.edit().error = Some(failure);
                self.after(Timer::Poll, POLL);
                self.land();
            }
        }
    }

    fn land(&mut self) {
        if self
            .fetches
            .values()
            .any(|fetch| fetch.owner == Owner::Round)
        {
            return;
        }
        let mut got = self.round.take().unwrap_or_default();
        self.unread.retain(|read| !got.contains_key(read));
        self.landed
            .extend(got.keys().map(|read| (read.clone(), self.now)));
        let old = self.picture.data.clone();
        let (read_windows, read_incidents) = (
            got.contains_key(&Read::Windows),
            got.contains_key(&Read::Active(IncidentStatus::Open)),
        );
        if got.contains_key(&Read::Hosts) {
            self.hosts_read_at = self.now;
        }
        let with_checks = got.contains_key(&Read::Checks { host: None });
        let Some(data) = Data::merged(old.as_ref(), &mut got) else {
            if self.missed {
                self.wanted.extend(everything());
                return self.release();
            }
            return self.restart_round();
        };
        if read_incidents {
            let hub_now = self.hub_now();
            self.out
                .extend(self.bell.hear(&data, hub_now, self.now as i64));
        }
        self.after(Timer::Bell, 0);
        let grouped = data
            .windows
            .iter()
            .any(|window| window.enabled && !window.affects.groups.is_empty());
        if read_windows && grouped && !with_checks {
            self.wanted.insert(Read::Checks { host: None });
        }
        if read_windows && self.picture.view.is_some() {
            self.after(Timer::Mutes, MUTES);
        }
        let internet = |data: &Data| (data.hub.offline_since, data.hub.dns_failing_since);
        let role = |data: &Data| data.me.user.role.clone();
        let changed_role = old.as_ref().is_some_and(|old| role(old) != role(&data));
        let changed_internet = old
            .as_ref()
            .is_some_and(|old| internet(old) != internet(&data));
        let status = |data: &Data| match self.view().map(|view| &view.screen) {
            Some(Screen::Host { id, .. }) => data.host(id).map(|host| host.status.clone()),
            _ => None,
        };
        let moved = old.as_ref().is_some_and(|old| status(old) != status(&data));
        self.edit().data = Some(data);
        let had_failed = self.picture.error.is_some();
        if !self.missed {
            self.edit().error = None;
            self.reachable = true;
            self.old_at = None;
            self.freshen();
        }
        if had_failed && !self.missed && self.timers.contains_key(&Timer::Reconnect) {
            self.open_stream();
        }
        self.release();
        if changed_role {
            self.seen.clear();
        }
        if changed_role || old.is_none() {
            self.read_view_again();
        } else {
            self.fill_view();
        }
        if moved {
            self.due_soon(self.view_reads().into_iter());
        }
        if changed_internet {
            self.want_soon([Read::Events, Read::Hosts]);
        }
        if !self.missed && !self.timers.contains_key(&Timer::Gather) {
            self.begin();
        }
    }

    fn release(&mut self) {
        for (id, happened) in mem::take(&mut self.held) {
            self.apply(id, happened);
        }
    }

    fn freshen(&mut self) {
        self.fresh = self.now;
        let wall = self.wall();
        self.edit().fresh_at = Time(wall);
    }

    fn set_hub_time(&mut self, hub: i64) {
        let wall = self.wall();
        self.edit().hub_ahead_ms = hub - wall;
    }

    fn contacted(&mut self) {
        self.bell.long_break |= self.now - self.contact >= LONG_BREAK;
        self.contact = self.now;
    }

    fn open_stream(&mut self) {
        let mono = self.clock.unwrap_or_default().mono_ms;
        self.stream.openings.retain(|at| mono - at <= MINUTE);
        self.down.get_or_insert(self.now);
        if self.stream.openings.len() >= STREAMS_A_MINUTE {
            self.close_stream();
            let wait = self.stream.openings[0] + MINUTE + 1 - mono;
            return self.reconnect_at(self.now + wait);
        }
        self.timers.remove(&Timer::Reconnect);
        self.edit().retry_at = None;
        self.count_attempts();
        self.stream.openings.push_back(mono);
        self.stream.conn += 1;
        self.stream.parser = Parser::default();
        self.stream.open = true;
        self.after(Timer::Silent, NO_FIRST_BYTE);
        self.out.push(Effect::OpenStream {
            conn: self.stream.conn,
            last_event_id: self.stream.last_id.clone(),
        });
    }

    fn close_stream(&mut self) {
        self.timers.remove(&Timer::Silent);
        self.edit().retry_at = None;
        if mem::take(&mut self.stream.open) {
            self.out.push(Effect::CloseStream);
        }
    }

    fn stream_ended(&mut self, conn: u32, status: Option<u16>, retry_after_seconds: Option<u64>) {
        if !self.stream.open || conn != self.stream.conn {
            return;
        }
        if status == Some(401) {
            return self.doubt();
        }
        self.reconnect_later(retry_after_seconds);
    }

    fn reconnect_later(&mut self, retry_after_seconds: Option<u64>) {
        self.count_attempts();
        self.close_stream();
        self.edit().attempt += 1;
        let attempt = self.picture.attempt;
        let pause = self.stream.pause.max(1_000) << (attempt - 1).min(5);
        let asked = retry_after_seconds
            .unwrap_or(0)
            .saturating_mul(1_000)
            .min(LONGEST_ASKED_PAUSE);
        self.reconnect_at(self.now + pause.min(LONGEST_PAUSE).max(asked));
        self.down.get_or_insert(self.now);
        if self.timers.remove(&Timer::Greeting).is_some() {
            self.begin();
        }
    }

    fn count_attempts(&mut self) {
        let greeted_at = self.stream.greeted_at.take();
        if greeted_at.is_some_and(|at| self.now - at >= STEADY) {
            self.edit().attempt = 0;
        }
    }

    fn reconnect_at(&mut self, at: u64) {
        self.timers.insert(Timer::Reconnect, at);
        let wall = self.wall();
        self.edit().retry_at = Some(Time(wall + (at - self.now) as i64));
    }

    fn bytes(&mut self, conn: u32, bytes: &[u8]) {
        if !self.stream.open || conn != self.stream.conn {
            return;
        }
        self.contacted();
        self.heard = Some(self.now);
        self.after(Timer::Silent, IDLE);
        let mut greeted = false;
        for said in self.stream.parser.feed(bytes) {
            let Said::Frame { event, data, id } = said else {
                if let Said::Retry(ms) = said {
                    self.stream.pause = ms.min(LONGEST_PAUSE);
                }
                continue;
            };
            self.down = None;
            self.reachable = true;
            self.stream.last_id = Some(id.clone()).filter(|id| !id.is_empty());
            match event.as_str() {
                "bye" => {
                    self.open_stream();
                    break;
                }
                "hello" | "resync" => {
                    if event == "resync" {
                        self.release();
                        self.applied = 0;
                    }
                    self.greet(&data);
                    greeted = true;
                }
                _ => {
                    if self.old_at.is_none() {
                        self.freshen();
                    }
                    let (id, happened) = (id.parse().ok(), Happened::read(&event, &data));
                    if self.round.is_some() {
                        self.held.push((id, happened));
                    } else {
                        self.apply(id, happened);
                    }
                }
            }
        }
        if greeted {
            self.catch_up();
        }
    }

    fn greet(&mut self, data: &str) {
        #[derive(Deserialize)]
        struct Hello {
            server_time: Time,
        }
        self.stream.greeted_at = Some(self.now);
        self.was_greeted = true;
        if let Ok(hello) = serde_json::from_str::<Hello>(data) {
            self.set_hub_time(hello.server_time.0);
        }
    }

    fn catch_up(&mut self) {
        if self.picture.data.is_some() {
            self.restart_round();
            self.read_view_again();
        } else {
            self.wanted.extend(everything());
            self.timers.remove(&Timer::Greeting);
            self.begin();
        }
    }

    fn apply(&mut self, id: Option<u64>, happened: Happened) {
        if id.is_some_and(|id| id <= self.applied) {
            return;
        }
        self.applied = id.unwrap_or(self.applied);
        let picture = self.picture.clone();
        let Some(data) = &picture.data else {
            return;
        };
        if let Some(View { screen, parts, .. }) = &picture.view {
            let touched = screen.touched_by(&happened, data, parts);
            let hub_now = self.hub_now();
            let reads = screen.reads(data, parts, hub_now);
            self.due_soon(
                reads
                    .into_iter()
                    .filter(|read| touched.contains(&part(read))),
            );
        }
        match happened {
            Happened::HostUpdated(update) => self.update_host(data, *update),
            Happened::HostCreated => self.want_soon([Read::Hub, Read::Hosts, Read::Events]),
            Happened::HostDeleted(id) => {
                self.want_soon([Read::Hub, Read::Events]);
                let left = data
                    .hosts
                    .iter()
                    .filter(|host| host.id != id)
                    .cloned()
                    .collect();
                self.edit_data(|data| data.hosts = Arc::new(left));
            }
            Happened::IncidentChanged(changed) => {
                self.want_soon(incidents());
                match changed.change {
                    Change::Updated | Change::Acknowledged => {}
                    Change::Muted => self.want_soon([Read::Silences]),
                    _ => self.want_soon([Read::Hub, Read::Hosts, Read::Events]),
                }
            }
            Happened::CheckUpdated(update) => self.edit_data(|data| {
                let results = Arc::make_mut(&mut data.results);
                match update.last_result {
                    Some(result) => results.insert(update.check_id, result),
                    None => results.remove(&update.check_id),
                };
            }),
            Happened::RuleChanged => self.want_soon([Read::Hub, Read::Silences, Read::Windows]),
            Happened::HubChanged => self.want_soon([Read::Me, Read::Hub, Read::Settings]),
            Happened::Unreadable => self.want_soon(everything()),
            Happened::Unheard => {}
        }
    }

    fn edit_data(&mut self, change: impl FnOnce(&mut Data)) {
        if let Some(data) = &mut self.edit().data {
            change(data);
        }
    }

    fn update_host(&mut self, data: &Data, update: HostUpdated) {
        let Some(at) = data.hosts.iter().position(|host| host.id == update.host_id) else {
            return self.want_soon([Read::Hosts]);
        };
        let old = &data.hosts[at];
        let sampled = |latest: &Latest| latest.sampled_at.0;
        let new = update
            .latest
            .as_ref()
            .and_then(|latest| latest.as_ref())
            .map(sampled);
        let ahead = old
            .latest
            .as_ref()
            .map(sampled)
            .zip(new)
            .map(|(old, new)| old - new);
        if ahead.is_some_and(|ahead| (1..=LATE).contains(&ahead)) {
            return;
        }
        let settled_at = self.stream.greeted_at.unwrap_or(0).max(self.hosts_read_at) + SETTLING;
        if self.now < settled_at && ahead.is_none_or(|ahead| ahead >= 0) {
            return self.want_soon([Read::Hosts, Read::Events]);
        }
        let moved = old.presence.state != update.presence_state;
        let changed = moved || old.status != update.status;
        let mut host = Host::clone(old);
        host.status = update.status;
        host.status_reason = update.status_reason;
        host.presence.state = update.presence_state;
        host.presence.last_seen_at = new.map(Time).or(host.presence.last_seen_at);
        host.latest = update.latest.unwrap_or(host.latest);
        let host = kept(Some(old), host);
        self.edit_data(|data| Arc::make_mut(&mut data.hosts)[at] = host);
        if update.edited {
            self.want_soon([Read::Hosts, Read::Events]);
            self.want_soon(incidents());
        } else if changed {
            self.want_soon(iter::once(Read::Events).chain(moved.then_some(Read::Hosts)));
        }
    }

    fn act(&mut self, write: Write) {
        if self.writes.values().any(|sending| sending.write == write) {
            return;
        }
        self.look_at_freshness();
        if !self.picture.can_write(&write) {
            let outcome = Outcome::Refused(Failure::offline());
            return self.out.push(Effect::Acted { write, outcome });
        }
        self.next_id += 1;
        let (id, (method, path, body)) = (self.next_id, write.request());
        self.out.push(Effect::Write {
            id,
            method,
            path,
            body,
        });
        self.writes.insert(
            id,
            Sending {
                write,
                sent_at: self.now,
            },
        );
        self.show_sending();
    }

    fn show_sending(&mut self) {
        let sending = self
            .writes
            .values()
            .map(|sending| sending.write.clone())
            .collect();
        self.edit().sending = Arc::new(sending);
    }

    fn wrote(&mut self, write: Write, reply: Result<Reply, Lost>) {
        self.show_sending();
        let refused = matches!(&reply, Ok(reply) if reply.status == 401);
        let outcome = match reply {
            Ok(reply) if (200..=299).contains(&reply.status) => {
                Outcome::Done(serde_json::from_str(&reply.body).ok().map(Arc::new))
            }
            Ok(reply) => match Failure::of(&reply, true) {
                failure if failure.unreachable() => Outcome::Unknown,
                failure => Outcome::Refused(failure),
            },
            Err(_) => Outcome::Unknown,
        };
        self.out.push(Effect::Acted { write, outcome });
        match self.phase {
            Phase::In if refused => self.doubt(),
            Phase::In => self.start_over(),
            _ => {}
        }
    }

    fn show(&mut self, screen: Option<Screen>) {
        let old = self.picture.view.as_ref();
        if old.map(|view| &view.screen) == screen.as_ref() {
            return;
        }
        let opened = old.is_none();
        let waiting = self
            .fetches
            .values()
            .filter(|fetch| fetch.owner == Owner::View);
        let waiting: Vec<_> = waiting.map(|fetch| fetch.read.clone()).collect();
        self.due.extend(waiting);
        self.drop_reads(|owner| owner == Owner::View);
        self.timers.remove(&Timer::Pull);
        self.timers.remove(&Timer::Old);
        let old = self.edit().view.take();
        let Some(screen) = screen else {
            self.timers.remove(&Timer::Mutes);
            return self.due.clear();
        };
        let mut parts = match old {
            Some(old) if old.screen.subject() == screen.subject() => old.parts,
            _ => {
                self.due.clear();
                self.skipped.retain(|read, _| belongs_to_every_page(read));
                BTreeMap::new()
            }
        };
        if let Some(data) = &self.picture.data {
            for read in screen.reads(data, &parts, self.hub_now()) {
                let seen = self.seen.iter().find(|(of, _)| *of == read);
                if let Some(seen) = seen
                    && parts.get(&part(&read)).is_none_or(|(of, _)| *of != read)
                {
                    parts.insert(part(&read), seen.clone());
                    self.due.insert(read);
                }
            }
        }
        self.edit().view = Some(View {
            screen,
            parts,
            error: None,
        });
        self.fill_view();
        let hurried = self
            .shown_at
            .replace(self.now)
            .is_some_and(|at| self.now - at < GATHER);
        self.after(Timer::Pull, if hurried { GATHER } else { 0 });
        if opened {
            self.timers.entry(Timer::Mutes).or_insert(self.now);
            if matches!(self.phase, Phase::SessionEnded | Phase::HubTooOld) {
                self.doubt();
            }
        }
    }

    fn view(&self) -> Option<&View> {
        self.picture.view.as_ref()
    }

    fn hub_now(&self) -> i64 {
        self.wall() + self.picture.hub_ahead_ms
    }

    fn view_reads(&self) -> Vec<Read> {
        match (&self.picture.data, &self.picture.view) {
            (Some(data), Some(view)) => view.screen.reads(data, &view.parts, self.hub_now()),
            _ => vec![],
        }
    }

    fn holds(&self, read: &Read) -> bool {
        let parts = self.picture.view.as_ref().map(|view| &view.parts);
        parts
            .and_then(|parts| parts.get(&part(read)))
            .is_some_and(|(of, _)| of == read)
    }

    fn is_asking(&self, read: &Read) -> bool {
        self.fetches
            .values()
            .any(|fetch| fetch.owner == Owner::View && fetch.read == *read)
    }

    fn due_soon(&mut self, reads: impl Iterator<Item = Read>) {
        let before = self.due.len();
        self.due.extend(reads);
        if self.due.len() > before {
            self.pull_after_gap(GATHER);
        }
    }

    fn pull_after_gap(&mut self, least: u64) {
        let gap = self
            .picture
            .view
            .as_ref()
            .map_or(0, |view| view.screen.gap_ms());
        let at = (self.now + least).max(self.pulled_at + gap);
        self.timers.entry(Timer::Pull).or_insert(at);
    }

    fn read_view_again(&mut self) {
        self.drop_reads(|owner| owner == Owner::View);
        self.due.extend(self.view_reads());
        self.after(Timer::Pull, 0);
    }

    fn pull(&mut self) {
        let reads = self.view_reads();
        if reads.is_empty() || self.phase != Phase::In || self.is_doubting() {
            return;
        }
        self.pulled_at = self.now;
        let due = mem::take(&mut self.due);
        let wanted = |read: &Read| reads.contains(read) || self.holds(read);
        self.due = due.into_iter().filter(wanted).collect();
        for read in reads {
            if !self.is_asking(&read) && (self.due.remove(&read) || !self.holds(&read)) {
                self.ask(Owner::View, read);
            }
        }
        let every = self
            .picture
            .view
            .as_ref()
            .and_then(|view| view.screen.every_ms());
        if let Some(every) = every {
            self.after(Timer::Old, every);
        }
    }

    fn view_got(&mut self, read: Read, answer: Answer) {
        let Some(view) = &self.picture.view else {
            return;
        };
        let old = view.parts.get(&part(&read)).map(|(_, answer)| answer);
        let answer = kept(old, answer);
        self.seen.retain(|(of, _)| *of != read);
        self.seen.push_back((read.clone(), answer.clone()));
        if self.seen.len() > SEEN {
            self.seen.pop_front();
        }
        let settled = !self.view_reads().iter().any(|read| self.due.contains(read));
        if let Some(view) = &mut self.edit().view {
            view.parts.insert(part(&read), (read, answer));
            if settled {
                view.error = None;
            }
        }
        self.fill_view();
        let failing = self.view().is_some_and(|view| view.error.is_some());
        if !settled && !failing {
            self.pull_after_gap(0);
        }
    }

    fn fill_view(&mut self) {
        let reads = self.view_reads();
        let missing =
            |read: &Read| !self.holds(read) && !self.is_asking(read) && !self.due.contains(read);
        if reads.iter().any(missing) {
            self.after(Timer::Pull, 0);
        }
        let gone = |of: &Part| !reads.iter().any(|read| part(read) == *of);
        if self.view().is_some_and(|view| view.parts.keys().any(gone))
            && let Some(view) = &mut self.edit().view
        {
            view.parts.retain(|of, _| !gone(of));
        }
        if let Some(view) = &self.picture.view {
            let held = view.parts.values().map(|(read, _)| read);
            self.due
                .extend(held.filter(|read| !reads.contains(read)).cloned());
        }
    }

    fn ring_timers(&mut self) {
        loop {
            let late = |sent_at: u64| sent_at + GIVE_UP <= self.now;
            let read = self
                .fetches
                .iter()
                .find(|(_, fetch)| late(fetch.sent_at))
                .map(|(id, _)| *id);
            let written = self
                .writes
                .iter()
                .find(|(_, sending)| late(sending.sent_at))
                .map(|(id, _)| *id);
            if let Some(id) = read.or(written) {
                self.out.push(Effect::Cancel { id });
                self.answered(id, Err(Lost::Timeout));
                continue;
            }
            let Some((&timer, _)) = self.timers.iter().find(|(_, at)| **at <= self.now) else {
                return;
            };
            self.timers.remove(&timer);
            self.ring(timer);
        }
    }

    fn ring(&mut self, timer: Timer) {
        match timer {
            Timer::Greeting | Timer::Gather => self.begin(),
            Timer::Poll => self.poll(),
            Timer::Renew => {
                self.wanted.extend(everything());
                self.begin();
            }
            Timer::Reconnect => self.open_stream(),
            Timer::Silent => self.reconnect_later(None),
            Timer::Look => {}
            Timer::Mutes => self.want_soon([Read::Silences, Read::Windows]),
            Timer::Bell => self.ring_uncounted(),
            Timer::Pull => self.pull(),
            Timer::Old => self.view_is_old(),
        }
    }

    fn ring_uncounted(&mut self) {
        let open = Read::Active(IncidentStatus::Open);
        let changes = self.wanted.contains(&open) || self.unread.contains(&open);
        if !self.keeps_up(&open, 0) || changes || !self.held.is_empty() {
            return;
        }
        let (Some(data), hub_now) = (&self.picture.data, self.hub_now()) else {
            return;
        };
        let (rang, next) = self.bell.ring_uncounted(data, hub_now);
        self.out.extend(rang);
        if let Some(at) = next {
            self.after(Timer::Bell, (at - hub_now) as u64);
        }
    }

    fn view_is_old(&mut self) {
        let Some(view) = &self.picture.view else {
            return;
        };
        if view.error.is_none() {
            self.due.extend(self.view_reads());
        }
        if let (Screen::Host { id, .. }, Some(data)) = (&view.screen, &self.picture.data)
            && data.host(id).is_some_and(|host| host.presence.clock_skewed)
        {
            self.want_soon([Read::Hosts]);
        }
        self.pull();
    }

    fn poll(&mut self) {
        if self.phase != Phase::In {
            return self.doubt();
        }
        let away = self.down.is_some_and(|at| self.now - at >= GRACE);
        if !away && self.picture.error.is_none() {
            return;
        }
        self.after(Timer::Poll, POLL);
        if self.round.is_none() {
            self.wanted.extend(everything());
            self.begin();
        }
        if self.connection() == Connection::Polling {
            self.due.extend(self.view_reads());
            self.pull();
        }
    }

    fn connection(&self) -> Connection {
        match self.phase {
            Phase::SignedOut => return Connection::SignedOut,
            Phase::SessionEnded => return Connection::SessionEnded,
            Phase::HubTooOld => return Connection::HubTooOld,
            Phase::In => {}
        }
        let Some(data) = &self.picture.data else {
            return if self.reachable {
                Connection::Loading
            } else {
                Connection::Offline
            };
        };
        let away = self.down.map_or(0, |at| self.now - at);
        let aged = self.now > self.aged_at(data);
        let old = self.old_at.is_some_and(|at| at <= self.now);
        let silent = self.heard.is_none_or(|at| self.now - at >= IDLE);
        if !self.reachable && away >= GRACE || away >= POLLING_AFTER && aged {
            Connection::Offline
        } else if old {
            Connection::Stale
        } else if away >= POLLING_AFTER {
            Connection::Polling
        } else if away >= GRACE || self.down.is_some() && aged {
            Connection::Stale
        } else if !self.was_greeted {
            Connection::Loading
        } else if silent {
            Connection::Stale
        } else {
            Connection::Live
        }
    }

    fn keeps_up(&self, read: &Read, within: u64) -> bool {
        let heard = self.heard.is_some_and(|at| self.now - at < IDLE);
        let away = self.down.map_or(0, |at| self.now - at);
        let is_streamed = self.was_greeted && heard && away < GRACE;
        let was_read = self
            .landed
            .get(read)
            .is_some_and(|at| self.now - at <= within);
        let is_owed = self.old_at.is_some_and(|at| at <= self.now) && self.unread.contains(read);
        self.phase == Phase::In
            && self.picture.data.is_some()
            && !is_owed
            && (is_streamed || was_read)
    }

    fn look_at_freshness(&mut self) {
        let fresh = Fresh {
            incidents: self.keeps_up(&Read::Active(IncidentStatus::Open), JUST_READ),
            hosts: self.keeps_up(&Read::Hosts, JUST_READ),
        };
        if self.picture.fresh != fresh {
            self.edit().fresh = fresh;
        }
    }

    fn aged_at(&self, data: &Data) -> u64 {
        let interval = data
            .settings
            .agent_interval_seconds
            .unwrap_or(15)
            .min(3_600);
        self.fresh.max(self.heard.unwrap_or(0)) + 2 * 1_000 * interval
    }

    fn look(&mut self) {
        if let (Phase::In, Some(at)) = (self.phase, self.down) {
            self.timers
                .entry(Timer::Poll)
                .or_insert((at + GRACE).max(self.now));
        }
        let connection = self.connection();
        if self.picture.connection != connection {
            self.edit().connection = connection;
        }
        self.look_at_freshness();
        let data = self.picture.data.as_ref();
        let read_at = |read: Read| {
            self.down?;
            Some(self.landed.get(&read)? + JUST_READ + 1)
        };
        let edges = [
            read_at(Read::Active(IncidentStatus::Open)),
            read_at(Read::Hosts),
            self.down.map(|at| at + GRACE),
            self.down.map(|at| at + POLLING_AFTER),
            self.heard.map(|at| at + IDLE),
            self.old_at,
            data.map(|data| self.aged_at(data) + 1),
        ];
        match edges
            .into_iter()
            .flatten()
            .filter(|at| *at > self.now)
            .min()
        {
            Some(at) if self.phase == Phase::In => self.timers.insert(Timer::Look, at),
            _ => self.timers.remove(&Timer::Look),
        };
    }
}
