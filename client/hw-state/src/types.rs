use alloc::{collections::BTreeMap, string::String, vec::Vec};

use jiff::Timestamp;
use serde::{Deserialize, Deserializer, Serialize, de::DeserializeOwned};
use serde_json::Value;

#[derive(Clone, Copy, Debug, Default, PartialEq, Eq, PartialOrd, Ord, Serialize)]
#[serde(transparent)]
pub struct Time(pub i64);

impl<'de> Deserialize<'de> for Time {
    fn deserialize<D: Deserializer<'de>>(from: D) -> Result<Self, D::Error> {
        let text = String::deserialize(from)?;
        let at: Timestamp = text.parse().map_err(serde::de::Error::custom)?;
        Ok(Self(at.as_millisecond()))
    }
}

pub(crate) fn readable<T: DeserializeOwned>(rows: Vec<Value>) -> Vec<T> {
    let read = rows.into_iter().map(serde_json::from_value);
    read.filter_map(Result::ok).collect()
}

fn rows<'de, D: Deserializer<'de>, T: DeserializeOwned>(from: D) -> Result<Vec<T>, D::Error> {
    Ok(readable(
        Option::<Vec<Value>>::deserialize(from)?.unwrap_or_default(),
    ))
}

macro_rules! words {
    ($($name:ident { $($word:ident),+ })+) => {$(
        #[derive(Clone, Debug, PartialEq, Eq, PartialOrd, Ord, Serialize, Deserialize)]
        #[serde(rename_all = "snake_case")]
        pub enum $name {
            $($word,)+
            #[serde(untagged)]
            Unknown(String),
        }
    )+};
}

words! {
    Status { Ok, Warn, Crit, Pending, Paused }
    Severity { Crit, Warn }
    Role { Admin, Viewer }
    PresenceState { Online, Offline, NeverSeen }
    Level { Info, Warn, Crit, Ok }
    IncidentStatus { Open, Ack, Resolved }
    Urgency { Wake, Today, Log }
    RuleKind { HostOffline, CheckFailing, MetricThreshold, DiskForecast, CertExpiry, HostRebooted, BackupStale }
    SecretsState { Ok, Missing, Mismatch }
    Change { Opened, Acknowledged, Resolved, Reopened, Muted, Updated }
    WindowKind { Once, Weekly }
    Weekday { Mon, Tue, Wed, Thu, Fri, Sat, Sun }
    DayMark { Ok, Partial, Down, NoData }
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Named {
    pub id: String,
    pub name: String,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Person {
    pub id: String,
    pub display_name: String,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct User {
    pub id: String,
    pub email: String,
    pub display_name: String,
    pub role: Role,
    pub onboarding_dismissed_at: Option<Time>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Permissions {
    pub role: Role,
    pub can_write: bool,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Me {
    pub user: User,
    pub permissions: Permissions,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct HubStatus {
    pub now: Time,
    pub version: String,
    pub started_at: Time,
    pub public_url: String,
    pub https: bool,
    pub restored_at: Option<Time>,
    pub restore_grace_until: Option<Time>,
    pub restored_backup_at: Option<Time>,
    pub startup_grace_until: Option<Time>,
    pub offline_since: Option<Time>,
    pub dns_failing_since: Option<Time>,
    pub secrets: Secrets,
    pub heartbeat: Heartbeat,
    pub backup: Backup,
    pub counts: HubCounts,
    pub onboarding: Onboarding,
    #[serde(default, deserialize_with = "rows")]
    pub warnings: Vec<String>,
    pub latest_agent_version: String,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Secrets {
    pub state: SecretsState,
    #[serde(default, deserialize_with = "rows")]
    pub needs_reentry: Vec<SecretToEnter>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct SecretToEnter {
    pub kind: String,
    pub id: Option<String>,
    pub label: String,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Heartbeat {
    pub configured: bool,
    pub skipped_reason: Option<String>,
    pub last_ok_at: Option<Time>,
    pub last_error: Option<String>,
    pub last_error_at: Option<Time>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Backup {
    pub last_run_at: Option<Time>,
    pub last_success_at: Option<Time>,
    pub last_status: Option<String>,
    pub stale: bool,
    pub stale_after_hours: i64,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct HubCounts {
    pub hosts: i64,
    pub checks: i64,
    pub rules_enabled: i64,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Onboarding {
    pub host_added: bool,
    pub channel_tested: bool,
    pub heartbeat_configured: bool,
    pub s3_configured: bool,
    pub backup_succeeded: bool,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct HubSettings {
    pub public_url: Option<String>,
    pub timezone: String,
    pub on_call_label: Option<String>,
    pub agent_interval_seconds: Option<u64>,
    pub allow_private_targets: Option<bool>,
    pub quiet_enabled: bool,
    pub quiet_start: String,
    pub quiet_end: String,
    pub digest_time: String,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Host {
    pub id: String,
    pub name: String,
    pub role: Option<String>,
    pub provider: Option<String>,
    pub region: Option<String>,
    pub group: Named,
    #[serde(default, deserialize_with = "rows")]
    pub tags: Vec<Named>,
    pub address: Option<String>,
    pub os: Option<String>,
    pub cores: Option<i64>,
    pub ram_total_bytes: Option<f64>,
    pub agent_version: Option<String>,
    #[serde(default)]
    pub agent_outdated: bool,
    pub notes: Option<String>,
    pub status: Status,
    pub status_reason: Option<String>,
    pub paused: bool,
    pub paused_at: Option<Time>,
    pub presence: Presence,
    pub latest: Option<Latest>,
    #[serde(default, deserialize_with = "rows")]
    pub alerts_off_mounts: Vec<String>,
    pub open_incident_count: i64,
    pub created_at: Time,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Presence {
    pub state: PresenceState,
    pub last_seen_at: Option<Time>,
    pub offline_since: Option<Time>,
    pub reported_interval_seconds: Option<i64>,
    pub clock_skew_ms: Option<i64>,
    #[serde(default)]
    pub clock_skewed: bool,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Latest {
    pub sampled_at: Time,
    pub cpu_pct: Option<f64>,
    pub mem_used_pct: Option<f64>,
    pub mem_avail_pct: Option<f64>,
    pub mem_total_bytes: Option<f64>,
    pub mem_available_bytes: Option<f64>,
    pub swap_total_bytes: Option<f64>,
    pub swap_used_bytes: Option<f64>,
    pub load1: Option<f64>,
    pub load5: Option<f64>,
    pub load15: Option<f64>,
    pub net_rx_bps: Option<f64>,
    pub net_tx_bps: Option<f64>,
    pub disk_used_pct: Option<f64>,
    pub disk_used_bytes: Option<f64>,
    pub disk_total_bytes: Option<f64>,
    pub disk_worst_mount: Option<String>,
    #[serde(default, deserialize_with = "rows")]
    pub disks: Vec<Disk>,
    pub uptime_seconds: Option<f64>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Disk {
    pub mount: String,
    pub total_bytes: f64,
    pub used_bytes: f64,
    pub used_pct: f64,
    pub full_in_seconds: Option<f64>,
    #[serde(default)]
    pub file_manager: bool,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct HubEvent {
    pub id: i64,
    pub ts: Time,
    pub kind: String,
    pub level: Level,
    pub host: Option<Named>,
    pub check_id: Option<String>,
    pub incident_id: Option<String>,
    pub text: String,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct IncidentCounts {
    pub open: i64,
    pub ack: i64,
    pub resolved: i64,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Incident {
    pub id: String,
    pub rule: RuleRef,
    pub urgency: Urgency,
    pub severity: Severity,
    pub status: IncidentStatus,
    pub host: Option<Named>,
    pub check: Option<Named>,
    pub title: String,
    pub lede: String,
    pub metric_key: Option<String>,
    pub metric_label: Option<String>,
    pub threshold: Option<f64>,
    pub observed_value: Option<f64>,
    pub note: Option<String>,
    #[serde(default)]
    pub in_maintenance: bool,
    pub opened_at: Time,
    pub reopened_at: Option<Time>,
    pub acked_at: Option<Time>,
    pub acked_by: Option<Person>,
    pub resolved_at: Option<Time>,
    pub resolved_by: Option<Person>,
    pub resolve_reason: Option<String>,
    pub muted_until: Option<Time>,
    #[serde(default)]
    pub suppressed_count: i64,
    #[serde(default)]
    pub notify_count: i64,
    pub mount: Option<String>,
    pub current_value: Option<f64>,
    pub current_at: Option<Time>,
    pub clear_threshold: Option<f64>,
    pub clear_for_seconds: Option<i64>,
    pub clear_count: Option<i64>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct RuleRef {
    pub id: Option<String>,
    pub name: String,
    pub kind: RuleKind,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct IncidentDetail {
    pub incident: Incident,
    pub runbook: String,
    #[serde(default, deserialize_with = "rows")]
    pub runbook_steps: Vec<String>,
    #[serde(default, deserialize_with = "rows")]
    pub checked_steps: Vec<u32>,
    #[serde(default, deserialize_with = "rows")]
    pub timeline: Vec<IncidentEvent>,
    pub timeline_truncated: bool,
    #[serde(default, deserialize_with = "rows")]
    pub suppressed: Vec<Suppressed>,
    pub chart: Option<IncidentChart>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Suppressed {
    pub rule_id: String,
    pub rule_name: String,
    pub host: Named,
    pub check: Option<Named>,
    pub reason: String,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct IncidentEvent {
    pub id: String,
    pub ts: Time,
    #[serde(rename = "type")]
    pub kind: String,
    pub text: String,
    #[serde(default)]
    pub hot: bool,
    pub actor: Option<Person>,
    pub actor_label: Option<String>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct IncidentChart {
    pub metric_label: Option<String>,
    pub note: Option<String>,
    pub threshold: Option<f64>,
    pub from: Time,
    pub to: Time,
    pub step_seconds: i64,
    pub values: Vec<Option<f64>>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Series {
    pub host_id: String,
    pub from: Time,
    pub to: Time,
    pub step_seconds: i64,
    pub buckets: Vec<Time>,
    #[serde(default, deserialize_with = "rows")]
    pub series: Vec<MetricSeries>,
    pub no_data_since: Option<Time>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct MetricSeries {
    pub metric: String,
    pub unit: String,
    pub avg: Vec<Option<f64>>,
    pub max: Vec<Option<f64>>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Sparklines {
    pub from: Time,
    pub to: Time,
    pub step_seconds: i64,
    pub hosts: BTreeMap<String, Vec<Option<f64>>>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct CheckResult {
    pub ts: Time,
    pub ok: bool,
    #[serde(default)]
    pub slow: bool,
    pub latency_ms: Option<f64>,
    pub status_code: Option<i64>,
    pub error: Option<String>,
    pub tls_days_left: Option<i64>,
    #[serde(default)]
    pub in_maintenance: bool,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Uptime {
    pub pct_24h: Option<f64>,
    pub pct_7d: Option<f64>,
    pub pct_90d: Option<f64>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Day {
    pub day: String,
    pub state: DayMark,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Check {
    pub id: String,
    pub name: String,
    #[serde(rename = "type")]
    pub kind: String,
    pub target: String,
    pub host: Option<Named>,
    pub group: Named,
    pub interval_seconds: i64,
    pub timeout_seconds: i64,
    pub slow_ms: Option<i64>,
    pub status: Status,
    pub config_error: Option<String>,
    pub paused: bool,
    pub state_since: Option<Time>,
    pub last_checked_at: Option<Time>,
    pub last_result: Option<CheckResult>,
    pub uptime: Uptime,
    pub tls_days_left: Option<i64>,
    pub created_at: Time,
    #[serde(default, deserialize_with = "rows")]
    pub history_90d: Vec<Day>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Silence {
    pub id: String,
    pub rule: Option<Named>,
    pub host: Option<Named>,
    pub incident_id: Option<String>,
    pub starts_at: Time,
    pub ends_at: Time,
    pub reason: Option<String>,
    pub created_by: Option<Person>,
    pub active: bool,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Window {
    pub id: String,
    pub name: String,
    pub kind: WindowKind,
    pub starts_at: Option<Time>,
    pub ends_at: Option<Time>,
    #[serde(default, deserialize_with = "rows")]
    pub weekdays: Vec<Weekday>,
    pub start_time: Option<String>,
    pub duration_minutes: Option<i64>,
    pub affects: Affects,
    pub enabled: bool,
    pub active_now: bool,
    #[serde(default, deserialize_with = "rows")]
    pub next_runs: Vec<Run>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Affects {
    pub rules: Covered,
    pub hosts: Covered,
    #[serde(default, deserialize_with = "rows")]
    pub groups: Vec<String>,
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
#[serde(untagged)]
pub enum Covered {
    Only(Vec<String>),
    All(String),
}

impl Covered {
    pub fn has(&self, id: Option<&str>) -> bool {
        match self {
            Self::All(word) => word == "*",
            Self::Only(ids) => ids.iter().any(|one| Some(one.as_str()) == id),
        }
    }
}

#[derive(Clone, Debug, PartialEq, Deserialize)]
pub struct Run {
    pub starts_at: Time,
    pub ends_at: Time,
}
