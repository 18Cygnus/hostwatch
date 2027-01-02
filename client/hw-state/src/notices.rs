use alloc::{
    collections::{BTreeMap, BTreeSet},
    string::String,
    sync::Arc,
    vec,
    vec::Vec,
};
use core::mem;

use crate::{
    incident::Held,
    picture::{Data, Incidents},
    state::Effect,
    text::Zone,
    types::*,
};

const UNCOUNTED_FOR: i64 = 60_000;
const ASK_AGAIN: i64 = 60_000;

#[derive(Clone, Debug, PartialEq)]
pub enum Notice {
    Incident(Arc<Incident>),
    Summary { incidents: Vec<Arc<Incident>> },
    SessionEnded,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Subject {
    Incident(String),
    Summary,
    SessionEnded,
}

#[derive(Default)]
pub(crate) struct Bell {
    counts: Option<BTreeMap<String, i64>>,
    uncounted: BTreeSet<(String, i64)>,
    passed_over: BTreeSet<(String, i64)>,
    shown: BTreeSet<String>,
    summed: BTreeSet<String>,
    pub long_break: bool,
    pub woke: Option<i64>,
}

fn since(incident: &Incident) -> i64 {
    incident.reopened_at.unwrap_or(incident.opened_at).0
}

fn time_of(incident: &Incident) -> (String, i64) {
    (incident.id.clone(), since(incident))
}

fn is_quiet(settings: &HubSettings, hub_now: i64) -> bool {
    let (start, end) = (settings.quiet_start.as_str(), settings.quiet_end.as_str());
    let clock = Zone::named(&settings.timezone).clock(hub_now);
    let after = |time: &str| clock.as_str() >= time;
    settings.quiet_enabled
        && if start <= end {
            after(start) && !after(end)
        } else {
            after(start) || !after(end)
        }
}

impl Bell {
    pub fn hear(&mut self, data: &Data, hub_now: i64, now: i64) -> Vec<Effect> {
        let (open, acknowledged) = (&data.open, &data.acknowledged);
        let after_break = mem::take(&mut self.long_break);
        let woke = mem::take(&mut self.woke).map(|at| hub_now - (now - at));
        let first = self.counts.is_none();
        let counts = self.counts.get_or_insert_default();
        if !open.more && !acknowledged.more {
            let all = || open.items.iter().chain(&acknowledged.items);
            let goes_on = |time: &(String, i64)| all().any(|incident| time_of(incident) == *time);
            self.uncounted.retain(goes_on);
            self.passed_over.retain(goes_on);
        }
        let mut rang = Vec::new();
        for incident in &open.items {
            let id = &incident.id;
            let before = counts.insert(id.clone(), incident.notify_count);
            let known = before
                .unwrap_or(0)
                .max(self.uncounted.contains(&time_of(incident)).into());
            if !first && incident.notify_count > known {
                rang.push(incident.clone());
            }
            if first || woke.is_some_and(|woke| since(incident) <= woke) {
                self.passed_over.insert(time_of(incident));
            }
        }
        for incident in &acknowledged.items {
            let both = open.items.iter().find(|one| one.id == incident.id);
            let count = both.map_or(0, |one| one.notify_count);
            counts.insert(incident.id.clone(), incident.notify_count.max(count));
        }
        let mut out = Vec::new();
        if !open.more {
            let is_open = |id: &String| open.items.iter().any(|incident| incident.id == *id);
            let closed = self.shown.extract_if(.., |id| !is_open(id));
            out.extend(closed.map(|id| Effect::Withdraw(Subject::Incident(id))));
            let had_summary = !self.summed.is_empty();
            self.summed.retain(is_open);
            if had_summary && self.summed.is_empty() {
                out.push(Effect::Withdraw(Subject::Summary));
            }
        }
        out.extend(self.ring(rang, after_break, open));
        out
    }

    pub fn ring_uncounted(&mut self, data: &Data, hub_now: i64) -> (Vec<Effect>, Option<i64>) {
        let (mut due, mut next) = (vec![], None);
        for incident in &data.open.items {
            match self.due_at(incident, data, hub_now) {
                Some(at) if at <= hub_now => due.push(incident.clone()),
                later => next = next.into_iter().chain(later).min(),
            }
        }
        self.uncounted
            .extend(due.iter().map(|incident| time_of(incident)));
        (self.ring(due, true, &data.open), next)
    }

    fn due_at(&self, incident: &Incident, data: &Data, hub_now: i64) -> Option<i64> {
        let time = time_of(incident);
        let is_settled = incident.notify_count > 0
            || self.uncounted.contains(&time)
            || self.passed_over.contains(&time)
            || !matches!(incident.urgency, Urgency::Wake | Urgency::Today);
        if is_settled {
            return None;
        }
        let due = since(incident).saturating_add(UNCOUNTED_FOR);
        let waits = incident.urgency == Urgency::Today && is_quiet(&data.settings, hub_now)
            || incident.muted_until.is_some_and(|until| until.0 > hub_now)
            || Held::of(incident, data, hub_now).is_some();
        Some(if waits {
            due.max(hub_now + ASK_AGAIN)
        } else {
            due
        })
    }

    fn ring(&mut self, rang: Vec<Arc<Incident>>, as_one: bool, open: &Incidents) -> Vec<Effect> {
        let ids = rang.iter().map(|incident| incident.id.clone());
        if as_one && rang.len() > 1 {
            self.summed.extend(ids);
            let summed = open.items.iter();
            let summed = summed.filter(|incident| self.summed.contains(&incident.id));
            return vec![Effect::Notify(Notice::Summary {
                incidents: summed.cloned().collect(),
            })];
        }
        self.shown.extend(ids);
        rang.into_iter()
            .map(|one| Effect::Notify(Notice::Incident(one)))
            .collect()
    }

    pub fn silence(&mut self) -> Vec<Effect> {
        let shown = mem::take(&mut self.shown)
            .into_iter()
            .map(Subject::Incident);
        let summary = (!mem::take(&mut self.summed).is_empty()).then_some(Subject::Summary);
        shown.chain(summary).map(Effect::Withdraw).collect()
    }
}
