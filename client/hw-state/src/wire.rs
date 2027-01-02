use alloc::{
    boxed::Box,
    format,
    string::{String, ToString},
    vec::Vec,
};

use serde::{Deserialize, Deserializer, de::DeserializeOwned};
use serde_json::{Value, json};

use crate::types::*;

#[derive(Clone, Copy, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Range {
    Hour,
    Day,
    Week,
}

#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub struct Filter {
    pub status: IncidentStatus,
    pub group: Option<String>,
    pub search: String,
    pub want: usize,
}

#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Read {
    Me,
    Hub,
    Settings,
    Hosts,
    Events,
    Counts {
        group: Option<String>,
    },
    Active(IncidentStatus),
    Silences,
    Windows,
    Checks {
        host: Option<String>,
    },
    Sparklines,
    Series {
        host: String,
        range: Range,
        mount: Option<String>,
    },
    HostEvents {
        host: String,
        since: Time,
    },
    Incidents(Filter),
    Incident(String),
}

#[expect(clippy::large_enum_variant)]
#[derive(Clone, Debug, PartialEq)]
pub enum Answer {
    Me(Me),
    Hub(HubStatus),
    Settings(HubSettings),
    Hosts(Vec<Host>),
    Events(Vec<HubEvent>),
    Counts(IncidentCounts),
    Incidents { items: Vec<Incident>, more: bool },
    Silences(Vec<Silence>),
    Windows(Vec<Window>),
    Checks(Vec<Check>),
    Sparklines(Sparklines),
    Series(Series),
    Incident(IncidentDetail),
    Gone,
}

#[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord)]
pub enum Write {
    Acknowledge(String),
    Resolve(String),
    Reopen(String),
    Step {
        incident: String,
        step: u32,
        checked: bool,
    },
    DiskAlerts {
        host: String,
        mount: String,
        alerts: bool,
    },
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Reply {
    pub status: u16,
    pub retry_after_seconds: Option<u64>,
    pub body: String,
}

#[derive(Clone, Copy, Debug, PartialEq, Eq)]
pub enum Lost {
    Timeout,
    Network,
    Certificate,
}

#[derive(Clone, Debug, PartialEq, Eq)]
pub struct Failure {
    pub status: u16,
    pub code: String,
    pub message: String,
    pub retry_after_seconds: Option<u64>,
}

#[derive(Deserialize)]
pub(crate) struct Page {
    pub items: Vec<Value>,
    pub next_cursor: Option<String>,
}

#[derive(Default, Deserialize)]
#[serde(default)]
struct Problem {
    code: Option<String>,
    title: Option<String>,
    detail: Option<String>,
    request_id: Option<String>,
    retry_after_seconds: Option<u64>,
}

fn escaped(text: &str) -> String {
    let mut out = String::new();
    for byte in text.bytes() {
        match byte {
            b'A'..=b'Z' | b'a'..=b'z' | b'0'..=b'9' | b'-' | b'_' | b'.' | b'~' => {
                out.push(byte as char)
            }
            _ => out += &format!("%{byte:02X}"),
        }
    }
    out
}

impl Range {
    pub fn word(self) -> &'static str {
        match self {
            Self::Hour => "1h",
            Self::Day => "24h",
            Self::Week => "7d",
        }
    }
}

fn word(status: &IncidentStatus) -> &str {
    match status {
        IncidentStatus::Open => "open",
        IncidentStatus::Ack => "ack",
        IncidentStatus::Resolved => "resolved",
        IncidentStatus::Unknown(word) => word,
    }
}

impl Read {
    pub fn path(&self, cursor: Option<&str>) -> String {
        let after = cursor.map_or(String::new(), |at| format!("&cursor={}", escaped(at)));
        let list = |name: &str| format!("/api/v1/{name}?limit=200{after}");
        match self {
            Self::Me => "/api/v1/me".into(),
            Self::Hub => "/api/v1/hub/status".into(),
            Self::Settings => "/api/v1/hub/settings".into(),
            Self::Hosts => list("hosts"),
            Self::Events => "/api/v1/events?limit=6".into(),
            Self::Counts { group: None } => "/api/v1/incidents/summary".into(),
            Self::Counts { group: Some(group) } => {
                format!("/api/v1/incidents/summary?group_id={}", escaped(group))
            }
            Self::Active(status) => format!("/api/v1/incidents?status={}&limit=200", word(status)),
            Self::Silences => list("silences"),
            Self::Windows => list("maintenance-windows"),
            Self::Checks { host: None } => list("checks"),
            Self::Checks { host: Some(host) } => {
                format!("/api/v1/checks?host_id={}&limit=200{after}", escaped(host))
            }
            Self::Sparklines => {
                "/api/v1/metrics/sparklines?metric=cpu_pct&range=24h&points=40".into()
            }
            Self::Series { host, range, mount } => {
                let mount = mount.as_deref().map(escaped);
                format!(
                    "/api/v1/hosts/{}/series?metric=cpu_pct,mem_used_pct,disk_used_pct,net_rx_bps,net_tx_bps&range={}{}",
                    escaped(host),
                    range.word(),
                    mount.map_or(String::new(), |mount| format!("&mount={mount}"))
                )
            }
            Self::HostEvents { host, since } => format!(
                "/api/v1/events?host_id={}&since={}&limit=50",
                escaped(host),
                escaped(
                    &jiff::Timestamp::from_millisecond(since.0)
                        .unwrap_or_default()
                        .to_string()
                )
            ),
            Self::Incidents(Filter {
                status,
                group,
                search,
                want,
            }) => {
                let mut path = format!(
                    "/api/v1/incidents?status={}&limit={}",
                    word(status),
                    (*want).min(200)
                );
                if let Some(group) = group {
                    path += &format!("&group_id={}", escaped(group));
                }
                if !search.is_empty() {
                    path += &format!("&q={}", escaped(search));
                }
                path + &after
            }
            Self::Incident(id) => format!("/api/v1/incidents/{}", escaped(id)),
        }
    }

    pub(crate) fn wanted(&self) -> Option<usize> {
        match self {
            Self::Hosts | Self::Silences | Self::Windows | Self::Checks { .. } => Some(usize::MAX),
            Self::Events | Self::HostEvents { .. } | Self::Active(_) => Some(0),
            Self::Incidents(filter) => Some(filter.want),
            _ => None,
        }
    }

    pub(crate) fn one(&self, body: &str) -> Option<Answer> {
        fn read<T: DeserializeOwned>(body: &str) -> Option<T> {
            serde_json::from_str(body).ok()
        }
        match self {
            Self::Me => read(body).map(Answer::Me),
            Self::Hub => read(body).map(Answer::Hub),
            Self::Settings => read(body).map(Answer::Settings),
            Self::Counts { .. } => read(body).map(Answer::Counts),
            Self::Sparklines => read(body).map(Answer::Sparklines),
            Self::Series { .. } => read(body).map(Answer::Series),
            Self::Incident(_) => read(body).map(Answer::Incident),
            _ => None,
        }
    }

    pub(crate) fn list(&self, items: Vec<Value>, more: bool) -> (Answer, usize) {
        let sent = items.len();
        let mut answer = match self {
            Self::Hosts => Answer::Hosts(readable(items)),
            Self::Silences => Answer::Silences(readable(items)),
            Self::Windows => Answer::Windows(readable(items)),
            Self::Checks { .. } => Answer::Checks(readable(items)),
            Self::Events | Self::HostEvents { .. } => Answer::Events(readable(items)),
            _ => Answer::Incidents {
                items: readable(items),
                more,
            },
        };
        let skipped = sent - answer.rows();
        if let Answer::Incidents { more, .. } = &mut answer {
            *more |= skipped > 0;
        }
        (answer, skipped)
    }

    pub fn decode(&self, body: &str) -> Option<Answer> {
        if self.wanted().is_none() {
            return self.one(body);
        }
        let page: Page = serde_json::from_str(body).ok()?;
        Some(self.list(page.items, page.next_cursor.is_some()).0)
    }
}

impl Answer {
    pub fn rows(&self) -> usize {
        match self {
            Self::Hosts(rows) => rows.len(),
            Self::Silences(rows) => rows.len(),
            Self::Windows(rows) => rows.len(),
            Self::Checks(rows) => rows.len(),
            Self::Events(rows) => rows.len(),
            Self::Incidents { items, .. } => items.len(),
            _ => 0,
        }
    }
}

impl Write {
    pub fn request(&self) -> (&'static str, String, String) {
        let incident = |id: &str, verb: &str| {
            (
                "POST",
                format!("/api/v1/incidents/{}/{verb}", escaped(id)),
                "{}".into(),
            )
        };
        match self {
            Self::Acknowledge(id) => incident(id, "acknowledge"),
            Self::Resolve(id) => incident(id, "resolve"),
            Self::Reopen(id) => incident(id, "reopen"),
            Self::Step {
                incident,
                step,
                checked,
            } => (
                "PUT",
                format!("/api/v1/incidents/{}/runbook/{step}", escaped(incident)),
                json!({ "checked": checked }).to_string(),
            ),
            Self::DiskAlerts {
                host,
                mount,
                alerts,
            } => (
                "PUT",
                format!("/api/v1/hosts/{}/disk-alerts", escaped(host)),
                json!({ "mount": mount, "alerts": alerts }).to_string(),
            ),
        }
    }
}

impl Failure {
    pub fn unreachable(&self) -> bool {
        self.status == 0 || self.code == "bad_response" && self.status >= 502
    }

    pub(crate) fn new(status: u16, code: &str, message: impl Into<String>) -> Self {
        Self {
            status,
            code: code.into(),
            message: message.into(),
            retry_after_seconds: None,
        }
    }

    pub(crate) fn unread(status: u16) -> Self {
        let message = format!("The hub did not answer properly (HTTP {status}).");
        Self::new(status, "bad_response", message)
    }

    pub(crate) fn offline() -> Self {
        Self::new(0, "offline", "Needs a connection. Reconnect first.")
    }

    pub fn of(reply: &Reply, writing: bool) -> Self {
        let status = reply.status;
        let problem: Problem = serde_json::from_str(&reply.body).unwrap_or_default();
        let wait = reply.retry_after_seconds.or(problem.retry_after_seconds);
        let code = problem
            .code
            .as_deref()
            .filter(|_| problem.request_id.is_some());
        let detail = problem.detail.filter(|text| !text.is_empty());
        let message = match (status, problem.request_id) {
            (429, _) => match wait.unwrap_or(0) {
                0 => "Too many requests. Try again in 60 s.".into(),
                wait @ ..=90 => format!("Too many requests. Try again in {wait} s."),
                wait => format!("Too many requests. Try again in {} min.", wait.div_ceil(60)),
            },
            (_, None) => {
                return Self {
                    retry_after_seconds: wait,
                    ..Self::unread(status)
                };
            }
            (503, _) => detail.unwrap_or("The hub is busy. Try again in a moment.".into()),
            (500.., Some(id)) => format!("The hub could not complete that (request {id})."),
            (401, _) if writing => "Your session ended before this was saved.".into(),
            (401, _) => "Your session ended.".into(),
            (403, _) => "You do not have permission to do that.".into(),
            _ => detail
                .or(problem.title)
                .unwrap_or(format!("The hub refused that (HTTP {status}).")),
        };
        let code = code.unwrap_or("bad_response").into();
        Self {
            status,
            code,
            message,
            retry_after_seconds: wait,
        }
    }
}

impl From<Lost> for Failure {
    fn from(lost: Lost) -> Self {
        match lost {
            Lost::Timeout => Self::new(0, "timeout", "The hub took too long to answer."),
            Lost::Network => Self::new(
                0,
                "network",
                "Could not reach the hub. Check the connection and try again.",
            ),
            Lost::Certificate => Self::new(
                0,
                "certificate",
                "The certificate of the hub cannot be trusted, so nothing is sent to it.",
            ),
        }
    }
}

fn present<'de, D: Deserializer<'de>, T: Deserialize<'de>>(from: D) -> Result<Option<T>, D::Error> {
    T::deserialize(from).map(Some)
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub(crate) struct HostUpdated {
    pub host_id: String,
    pub status: Status,
    pub status_reason: Option<String>,
    pub presence_state: PresenceState,
    #[serde(default, deserialize_with = "present")]
    pub latest: Option<Option<Latest>>,
    #[serde(default)]
    pub edited: bool,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub(crate) struct IncidentChanged {
    pub incident_id: String,
    pub change: Change,
    pub check_id: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub(crate) struct CheckUpdated {
    pub check_id: String,
    pub last_result: Option<CheckResult>,
}

#[derive(Clone, Debug, PartialEq)]
pub(crate) enum Happened {
    HostUpdated(Box<HostUpdated>),
    HostCreated,
    HostDeleted(String),
    IncidentChanged(IncidentChanged),
    CheckUpdated(CheckUpdated),
    RuleChanged,
    HubChanged,
    Unreadable,
    Unheard,
}

impl Happened {
    pub(crate) fn read(name: &str, data: &str) -> Self {
        #[derive(Deserialize)]
        struct Deleted {
            host_id: String,
        }
        fn with<T: DeserializeOwned>(data: &str, make: impl FnOnce(T) -> Happened) -> Happened {
            serde_json::from_str(data).map_or(Happened::Unreadable, make)
        }
        match name {
            "host.updated" => with(data, |update| Self::HostUpdated(Box::new(update))),
            "host.created" => Self::HostCreated,
            "host.deleted" => with(data, |gone: Deleted| Self::HostDeleted(gone.host_id)),
            "incident.changed" => with(data, Self::IncidentChanged),
            "check.updated" => with(data, Self::CheckUpdated),
            "rule.state_changed" => Self::RuleChanged,
            "hub.status_changed" => Self::HubChanged,
            _ => Self::Unheard,
        }
    }
}
