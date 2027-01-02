use alloc::{collections::BTreeMap, string::String, sync::Arc, vec, vec::Vec};

use crate::{
    picture::Data,
    text::Zone,
    types::*,
    wire::{Answer, CheckUpdated, Filter, Happened, Range, Read},
};

#[derive(Clone, Debug, PartialEq, Eq)]
pub enum Screen {
    Plain,
    Overview,
    Host {
        id: String,
        range: Range,
        mount: Option<String>,
    },
    Incidents {
        list: Filter,
        open: Option<String>,
    },
}

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Part {
    Sparklines,
    Series,
    Events,
    Checks,
    List,
    Counts,
    Incident,
}

pub type Parts = BTreeMap<Part, (Read, Arc<Answer>)>;

pub(crate) fn part(read: &Read) -> Part {
    match read {
        Read::Sparklines => Part::Sparklines,
        Read::Series { .. } => Part::Series,
        Read::HostEvents { .. } => Part::Events,
        Read::Checks { .. } => Part::Checks,
        Read::Counts { .. } => Part::Counts,
        Read::Incident(_) => Part::Incident,
        _ => Part::List,
    }
}

impl Filter {
    fn is_shared(&self) -> bool {
        self.status == IncidentStatus::Open
            && self.group.is_none()
            && self.search.is_empty()
            && self.want <= 200
    }
}

impl Screen {
    pub(crate) fn subject(&self) -> &str {
        match self {
            Self::Plain => "",
            Self::Overview => "overview",
            Self::Host { id, .. } => id,
            Self::Incidents { .. } => "incidents",
        }
    }

    pub(crate) fn every_ms(&self) -> Option<u64> {
        match self {
            Self::Plain => None,
            Self::Overview => Some(300_000),
            Self::Host {
                range: Range::Hour, ..
            } => Some(30_000),
            _ => Some(60_000),
        }
    }

    pub(crate) fn gap_ms(&self) -> u64 {
        if matches!(self, Self::Host { .. }) {
            2_000
        } else {
            0
        }
    }

    pub(crate) fn reads(&self, data: &Data, parts: &Parts, hub_now: i64) -> Vec<Read> {
        match self {
            Self::Plain => vec![],
            Self::Overview => vec![Read::Sparklines],
            Self::Host { id, range, mount } => {
                let (host, since) = (
                    id.clone(),
                    Zone::named(&data.settings.timezone).midnight(hub_now),
                );
                vec![
                    Read::Series {
                        host: id.clone(),
                        range: *range,
                        mount: mount.clone(),
                    },
                    Read::Checks {
                        host: Some(id.clone()),
                    },
                    Read::HostEvents {
                        host,
                        since: Time(since),
                    },
                ]
            }
            Self::Incidents { list, open } => {
                let read = Read::Incidents(list.clone());
                let first = if list.is_shared() {
                    data.open.items.first().map(|first| first.id.clone())
                } else {
                    match parts.get(&Part::List) {
                        Some((of, answer)) if *of == read => match &**answer {
                            Answer::Incidents { items, .. } => {
                                items.first().map(|first| first.id.clone())
                            }
                            _ => None,
                        },
                        _ => None,
                    }
                };
                let mut reads = vec![];
                if !list.is_shared() {
                    reads.extend([
                        read,
                        Read::Counts {
                            group: list.group.clone(),
                        },
                    ]);
                }
                reads.extend(open.clone().or(first).map(Read::Incident));
                reads
            }
        }
    }

    pub(crate) fn touched_by(&self, happened: &Happened, data: &Data, parts: &Parts) -> Vec<Part> {
        const LIST: [Part; 2] = [Part::List, Part::Counts];
        match (self, happened) {
            (Self::Overview, Happened::HostCreated) => vec![Part::Sparklines],
            (
                Self::Host { .. },
                Happened::CheckUpdated(CheckUpdated {
                    check_id,
                    last_result,
                }),
            ) => {
                let known = match parts.get(&Part::Checks).map(|(_, answer)| &**answer) {
                    Some(Answer::Checks(checks)) => {
                        checks.iter().any(|check| check.id == *check_id)
                    }
                    _ => false,
                };
                if known || last_result.is_none() {
                    vec![Part::Checks]
                } else {
                    vec![]
                }
            }
            (Self::Host { id, .. }, Happened::HostUpdated(update)) if update.host_id == *id => {
                let moved = data
                    .host(id)
                    .is_some_and(|host| host.status != update.status);
                if moved {
                    vec![Part::Series, Part::Checks, Part::Events]
                } else {
                    vec![]
                }
            }
            (Self::Incidents { open, .. }, Happened::IncidentChanged(changed)) => {
                let shown = match (open, parts.get(&Part::Incident)) {
                    (Some(open), _) => *open == changed.incident_id,
                    (None, Some((Read::Incident(id), _))) => *id == changed.incident_id,
                    _ => false,
                };
                let listed = changed.change != Change::Updated || changed.check_id.is_some();
                let list = LIST.into_iter().filter(|_| listed);
                list.chain(shown.then_some(Part::Incident)).collect()
            }
            (Self::Incidents { .. }, Happened::HostUpdated(update)) if update.edited => {
                LIST.into_iter().chain([Part::Incident]).collect()
            }
            _ => vec![],
        }
    }
}
