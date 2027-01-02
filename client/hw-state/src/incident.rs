use alloc::{
    format,
    string::{String, ToString},
    vec,
    vec::Vec,
};

use serde::Serialize;

use crate::{
    picture::Data,
    text::{Zone, ago, fixed, lasted, plural, short_mount},
    types::*,
};

const NO_NEWS_MS: i64 = 180_000;
const DAY_MINUTES: i64 = 1_440;

#[derive(Clone, Debug, PartialEq, Serialize)]
pub struct Now(pub &'static str, pub String, pub String);

#[derive(Clone, Debug, PartialEq)]
pub enum Held {
    Until(i64),
    NoEnd,
}

#[derive(Clone, Debug, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct IncidentRow {
    pub id: String,
    pub status: IncidentStatus,
    #[serde(rename = "sev")]
    pub severity: Severity,
    pub title: String,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub host: Option<String>,
    pub subject: String,
    pub is_host: bool,
    #[serde(skip)]
    pub held: Option<Held>,
    pub city: String,
    pub ago: String,
    pub opened: Option<String>,
    pub said: Option<Now>,
    pub short: Option<String>,
}

#[derive(Clone, Copy)]
struct Reading {
    value: Option<f64>,
    at: Option<i64>,
}

fn is_about_server(kind: &RuleKind) -> bool {
    matches!(kind, RuleKind::MetricThreshold | RuleKind::DiskForecast)
}

fn reading(incident: &Incident, host: Option<&Host>, result: Option<&CheckResult>) -> Reading {
    let read = Reading {
        value: incident.current_value,
        at: incident.current_at.map(|at| at.0),
    };
    let newer = |at: Time| read.at.is_none_or(|read| at.0 > read).then_some(at.0);
    let fresh = match &incident.rule.kind {
        kind if is_about_server(kind) => {
            host.and_then(|host| host.latest.as_ref())
                .and_then(|latest| {
                    let value = match (&incident.mount, incident.metric_key.as_deref()) {
                        (Some(mount), _) => latest
                            .disks
                            .iter()
                            .find(|disk| disk.mount == *mount)
                            .map(|disk| disk.used_pct),
                        (None, Some("cpu")) => latest.cpu_pct,
                        (None, Some("mem_available")) => latest.mem_avail_pct,
                        _ => None,
                    };
                    Some(Reading {
                        value: Some(value?),
                        at: Some(newer(latest.sampled_at)?),
                    })
                })
        }
        RuleKind::HostOffline => host
            .and_then(|host| newer(host.presence.last_seen_at?))
            .map(|at| Reading {
                value: None,
                at: Some(at),
            }),
        kind => result.and_then(|result| {
            let value = if *kind == RuleKind::CertExpiry {
                result.tls_days_left.map(|days| days as f64).or(read.value)
            } else {
                result.latency_ms.filter(|_| result.ok)
            };
            Some(Reading {
                value,
                at: Some(newer(result.ts)?),
            })
        }),
    };
    fresh.unwrap_or(read)
}

fn percent(value: f64, levels: [Option<f64>; 2]) -> String {
    let is_level = |value: f64| levels.contains(&Some(value));
    let mut places = 1;
    while places < 4 && !is_level(value) && is_level(fixed(value, places)) {
        places += 1;
    }
    format!("{}%", fixed(value, places))
}

fn is_reporting(incident: &Incident, host: Option<&Host>) -> bool {
    incident.rule.kind == RuleKind::HostOffline
        && host.is_some_and(|host| host.presence.state == PresenceState::Online)
}

fn has_no_news(host: Option<&Host>, read: Reading, now: i64) -> bool {
    host.is_some_and(|host| host.presence.state == PresenceState::Offline)
        || now - read.at.unwrap_or(0) > NO_NEWS_MS
}

fn said_now(incident: &Incident, host: Option<&Host>, read: Reading, now: i64) -> Option<Now> {
    let levels = [incident.threshold, incident.clear_threshold];
    match &incident.rule.kind {
        kind if is_about_server(kind) => {
            let value = percent(read.value?, levels);
            let said = if has_no_news(host, read, now) {
                "last read"
            } else {
                "now"
            };
            Some(if *kind == RuleKind::DiskForecast {
                Now(",", format!("{said} "), format!("{value} used"))
            } else {
                Now("", format!("when it opened, {said} "), value)
            })
        }
        RuleKind::HostOffline if is_reporting(incident, host) => {
            Some(Now(",", "now ".into(), "reporting again".into()))
        }
        RuleKind::HostOffline => Some(Now(",", "silent for ".into(), lasted(now - read.at?))),
        RuleKind::CheckFailing => read
            .value
            .map(|_| Now(",", "now ".into(), "passing again".into())),
        RuleKind::CertExpiry => {
            let days = read.value?;
            let has_expired = days < 0.0;
            let says_so = incident.title.contains(" certificate expired")
                || incident.title.contains(" certificate has expired");
            let value = if has_expired {
                "expired".into()
            } else {
                format!("{} left", plural(days as i64, "day"))
            };
            (!(has_expired && says_so)).then(|| Now(",", String::new(), value))
        }
        _ => None,
    }
}

fn said_short(incident: &Incident, host: Option<&Host>, read: Reading, now: i64) -> Option<String> {
    if is_about_server(&incident.rule.kind) {
        let name = match (incident.metric_key.as_deref()?, incident.mount.as_deref()) {
            ("disk", None | Some("/" | "")) => "disk".into(),
            ("disk", Some(mount)) => format!("disk {}", short_mount(mount)),
            ("cpu", _) => "CPU".into(),
            ("mem_available", _) => "memory".to_string(),
            _ => return None,
        };
        let Some(value) = read.value else {
            return Some(format!("no {name} reading"));
        };
        let value = percent(value, [incident.threshold, incident.clear_threshold]);
        let said = if has_no_news(host, read, now) {
            "last read "
        } else {
            ""
        };
        return Some(if name == "memory" {
            format!("{said}{value} memory available")
        } else {
            format!("{name} {said}{value}")
        });
    }
    if is_reporting(incident, host) {
        return Some("reporting again".into());
    }
    let passing = incident.rule.kind == RuleKind::CheckFailing && read.value.is_some();
    passing.then(|| Some(format!("{} passing again", incident.check.as_ref()?.name)))?
}

impl IncidentRow {
    pub fn new(incident: &Incident, data: &Data, hub_now: i64) -> Self {
        let host = incident
            .host
            .as_ref()
            .and_then(|host| data.host(&host.id))
            .map(|host| &**host);
        let result = incident
            .check
            .as_ref()
            .and_then(|check| data.results.get(&check.id));
        let active = incident.status != IncidentStatus::Resolved;
        let read = reading(incident, host, result);
        let named = incident
            .check
            .as_ref()
            .map(|check| &check.name)
            .filter(|name| !name.is_empty());
        let subject = named.or(incident.host.as_ref().map(|host| &host.name));
        let last = incident
            .resolved_at
            .or(incident.reopened_at)
            .unwrap_or(incident.opened_at);
        Self {
            id: incident.id.clone(),
            status: incident.status.clone(),
            severity: incident.severity.clone(),
            title: incident.title.clone(),
            host: incident.host.as_ref().map(|host| host.id.clone()),
            subject: subject.cloned().unwrap_or("This hub".into()),
            is_host: incident.check.is_none() && incident.host.is_some(),
            held: if active {
                Held::of(incident, data, hub_now)
            } else {
                None
            },
            city: host
                .and_then(|host| host.region.clone())
                .unwrap_or_default(),
            ago: ago(last.0, hub_now),
            opened: incident
                .resolved_at
                .map(|_| ago(incident.opened_at.0, hub_now)),
            said: if active {
                said_now(incident, host, read, hub_now)
            } else {
                None
            },
            short: if active {
                said_short(incident, host, read, hub_now)
            } else {
                None
            },
        }
    }
}

fn number(day: &Weekday) -> Option<i64> {
    Some(match day {
        Weekday::Mon => 0,
        Weekday::Tue => 1,
        Weekday::Wed => 2,
        Weekday::Thu => 3,
        Weekday::Fri => 4,
        Weekday::Sat => 5,
        Weekday::Sun => 6,
        Weekday::Unknown(_) => return None,
    })
}

fn days_until_next(day: i64, days: &[i64]) -> Option<i64> {
    (1..=7).find(|ahead| days.contains(&((day + ahead) % 7)))
}

fn spans(window: &Window, zone: &Zone) -> Vec<(i64, i64)> {
    let runs = window
        .next_runs
        .iter()
        .map(|run| (run.starts_at.0, run.ends_at.0));
    let mut spans: Vec<_> = runs.collect();
    let days: Vec<i64> = window.weekdays.iter().filter_map(number).collect();
    let (WindowKind::Weekly, Some(lasts), Some(time)) =
        (&window.kind, window.duration_minutes, &window.start_time)
    else {
        return spans;
    };
    let touches =
        |day: &i64| days_until_next(*day, &days).is_some_and(|gap| gap * DAY_MINUTES <= lasts);
    if days.iter().all(touches) {
        return vec![(0, i64::MAX)];
    }
    while let Some(&(from, _)) = spans.last() {
        let day = i64::from(zone.weekday(from).to_monday_zero_offset());
        let next = days_until_next(day, &days).filter(|gap| gap * DAY_MINUTES <= lasts);
        let Some(next) = next.and_then(|gap| zone.days_later(from, gap, time)) else {
            break;
        };
        spans.push((next, next.saturating_add(lasts.saturating_mul(60_000))));
    }
    spans
}

impl Held {
    pub(crate) fn of(incident: &Incident, data: &Data, now: i64) -> Option<Self> {
        let host = incident.host.as_ref().map(|host| host.id.as_str());
        let rule = incident.rule.id.as_deref();
        let group = match &incident.check {
            Some(check) => data
                .checks
                .iter()
                .find(|one| one.id == check.id)
                .map(|one| &one.group.id),
            None => host.and_then(|id| data.host(id)).map(|host| &host.group.id),
        };
        let only = |wanted: Option<&str>, found: Option<&str>| wanted.is_none() || wanted == found;
        let silences = data.silences.iter().filter(|silence| {
            only(silence.rule.as_ref().map(|rule| rule.id.as_str()), rule)
                && only(silence.host.as_ref().map(|host| host.id.as_str()), host)
                && only(silence.incident_id.as_deref(), Some(&incident.id))
        });
        let windows = data.windows.iter().filter(|window| {
            let Affects {
                rules,
                hosts,
                groups,
            } = &window.affects;
            let in_group = group.is_some_and(|group| groups.contains(group));
            window.enabled && rules.has(rule) && (hosts.has(host) || in_group)
        });
        let zone = Zone::named(&data.settings.timezone);
        let mut held: Vec<_> = silences.map(|silence| (0, silence.ends_at.0)).collect();
        held.extend(windows.flat_map(|window| spans(window, &zone)));
        held.sort_by_key(|(from, _)| *from);
        let until = held.into_iter().fold(
            now,
            |end, (from, to)| if from <= end { end.max(to) } else { end },
        );
        match until {
            i64::MAX => Some(Self::NoEnd),
            until => (until > now).then_some(Self::Until(until)),
        }
    }
}
