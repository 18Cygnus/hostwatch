use alloc::{
    collections::{BTreeMap, BTreeSet},
    string::String,
    sync::Arc,
    vec::Vec,
};
use core::mem;

use crate::{picture::Incidents, state::Effect, types::Incident};

#[derive(Clone, Debug, PartialEq)]
pub enum Notice {
    Incident(Arc<Incident>),
    Summary { incidents: usize },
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
    shown: BTreeSet<String>,
    summed: BTreeSet<String>,
    pub long_break: bool,
}

impl Bell {
    pub fn hear(&mut self, open: &Incidents, acknowledged: &Incidents) -> Vec<Effect> {
        let after_break = mem::take(&mut self.long_break);
        let first = self.counts.is_none();
        let counts = self.counts.get_or_insert_default();
        let mut rang = Vec::new();
        for incident in &open.items {
            let before = counts.insert(incident.id.clone(), incident.notify_count);
            if !first && incident.notify_count > before.unwrap_or(0) {
                rang.push(incident.clone());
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
        if after_break && rang.len() > 1 {
            self.summed
                .extend(rang.iter().map(|incident| incident.id.clone()));
            out.push(Effect::Notify(Notice::Summary {
                incidents: rang.len(),
            }));
        } else {
            self.shown
                .extend(rang.iter().map(|incident| incident.id.clone()));
            out.extend(
                rang.into_iter()
                    .map(|one| Effect::Notify(Notice::Incident(one))),
            );
        }
        out
    }

    pub fn silence(&mut self) -> Vec<Effect> {
        let shown = mem::take(&mut self.shown)
            .into_iter()
            .map(Subject::Incident);
        let summary = (!mem::take(&mut self.summed).is_empty()).then_some(Subject::Summary);
        shown.chain(summary).map(Effect::Withdraw).collect()
    }
}
