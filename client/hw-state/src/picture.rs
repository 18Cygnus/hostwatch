use alloc::{
    collections::{BTreeMap, BTreeSet},
    string::String,
    sync::Arc,
    vec::Vec,
};

use crate::{
    screen::{Parts, Screen},
    types::*,
    wire::{Answer, Failure, Read, Write},
};

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub enum Connection {
    #[default]
    SignedOut,
    Loading,
    Live,
    Polling,
    Stale,
    Offline,
    SessionEnded,
    HubTooOld,
}

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq)]
pub struct Fresh {
    pub incidents: bool,
    pub hosts: bool,
}

#[derive(Clone, Debug, Default, PartialEq)]
pub struct Picture {
    pub connection: Connection,
    pub fresh: Fresh,
    pub data: Option<Data>,
    pub view: Option<View>,
    pub sending: Arc<BTreeSet<Write>>,
    pub error: Option<Failure>,
    pub skipped_rows: usize,
    pub hub_ahead_ms: i64,
    pub fresh_at: Time,
    pub retry_at: Option<Time>,
    pub attempt: u32,
}

impl Picture {
    pub fn can_write(&self, write: &Write) -> bool {
        let page_is_read = || self.view.as_ref().is_none_or(|view| view.error.is_none());
        match write {
            Write::Acknowledge(_) | Write::Resolve(_) => self.fresh.incidents,
            Write::Reopen(_) | Write::Step { .. } => self.fresh.incidents && page_is_read(),
            Write::DiskAlerts { .. } => self.fresh.hosts,
        }
    }
}

#[derive(Clone, Debug, PartialEq)]
pub struct Data {
    pub me: Arc<Me>,
    pub hub: Arc<HubStatus>,
    pub settings: Arc<HubSettings>,
    pub hosts: Arc<Vec<Arc<Host>>>,
    pub events: Arc<Vec<HubEvent>>,
    pub counts: Arc<IncidentCounts>,
    pub open: Arc<Incidents>,
    pub acknowledged: Arc<Incidents>,
    pub silences: Arc<Vec<Silence>>,
    pub windows: Arc<Vec<Window>>,
    pub checks: Arc<Vec<Check>>,
    pub results: Arc<BTreeMap<String, CheckResult>>,
}

#[derive(Clone, Debug, PartialEq)]
pub struct Incidents {
    pub items: Vec<Arc<Incident>>,
    pub more: bool,
}

#[derive(Clone, Debug, PartialEq)]
pub struct View {
    pub screen: Screen,
    pub parts: Parts,
    pub error: Option<Failure>,
}

impl Data {
    pub fn host(&self, id: &str) -> Option<&Arc<Host>> {
        self.hosts.iter().find(|host| host.id == id)
    }

    pub(crate) fn merged(old: Option<&Self>, got: &mut BTreeMap<Read, Answer>) -> Option<Self> {
        macro_rules! part {
            ($read:expr, $kind:ident, $field:ident) => {
                match got.remove(&$read) {
                    Some(Answer::$kind(new)) => kept(old.map(|old| &old.$field), new),
                    _ => old?.$field.clone(),
                }
            };
            ($read:expr, $kind:ident, $field:ident, or_empty) => {
                match got.remove(&$read) {
                    Some(Answer::$kind(new)) => kept(old.map(|old| &old.$field), new),
                    _ => old.map(|old| old.$field.clone()).unwrap_or_default(),
                }
            };
        }
        let mut active =
            |status, old: Option<&Arc<Incidents>>| match got.remove(&Read::Active(status)) {
                Some(Answer::Incidents { items, more }) => {
                    let before = old.map_or(&[][..], |old| &old.items);
                    let items = kept_rows(before, items, |incident| &incident.id);
                    Some(kept(old, Incidents { items, more }))
                }
                _ => old.cloned(),
            };
        let open = active(IncidentStatus::Open, old.map(|old| &old.open))?;
        let acknowledged = active(IncidentStatus::Ack, old.map(|old| &old.acknowledged))?;
        let hosts = match got.remove(&Read::Hosts) {
            Some(Answer::Hosts(new)) => {
                let before = old.map_or(&[][..], |old| &old.hosts);
                kept(
                    old.map(|old| &old.hosts),
                    kept_rows(before, new, |host| &host.id),
                )
            }
            _ => old?.hosts.clone(),
        };
        Some(Self {
            me: part!(Read::Me, Me, me),
            hub: part!(Read::Hub, Hub, hub),
            settings: part!(Read::Settings, Settings, settings),
            hosts,
            events: part!(Read::Events, Events, events),
            counts: part!(Read::Counts { group: None }, Counts, counts),
            open,
            acknowledged,
            silences: part!(Read::Silences, Silences, silences, or_empty),
            windows: part!(Read::Windows, Windows, windows, or_empty),
            checks: part!(Read::Checks { host: None }, Checks, checks, or_empty),
            results: old.map(|old| old.results.clone()).unwrap_or_default(),
        })
    }
}

pub(crate) fn kept<T: PartialEq>(old: Option<&Arc<T>>, new: T) -> Arc<T> {
    match old {
        Some(old) if **old == new => old.clone(),
        _ => Arc::new(new),
    }
}

fn kept_rows<T: PartialEq>(old: &[Arc<T>], new: Vec<T>, id: fn(&T) -> &str) -> Vec<Arc<T>> {
    let old: BTreeMap<&str, &Arc<T>> = old.iter().map(|row| (id(row), row)).collect();
    let keep = |row: T| {
        let known = old.get(id(&row)).copied();
        kept(known, row)
    };
    new.into_iter().map(keep).collect()
}
