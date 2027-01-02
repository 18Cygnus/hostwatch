use alloc::{
    collections::BTreeMap,
    format,
    string::{String, ToString},
    vec,
    vec::Vec,
};

use serde::Serialize;

use crate::{
    text::{
        self, Zone, disk_percent, duration, gigabytes, megabits, rate, short_mount, time_left,
        used_of,
    },
    types::*,
};

const DISK_LIMIT: f64 = 85.0;
const BOOT_MOUNTS: [&str; 2] = ["/boot", "/boot/efi"];
const FORECAST_DAYS: f64 = 30.0;
const REFUSED_SKEW_MS: i64 = 600_000;

#[derive(Clone, Debug, PartialEq, Serialize)]
pub struct DiskRow {
    pub mount: String,
    pub total: f64,
    pub name: String,
    pub pct: f64,
    pub quiet: bool,
    pub off: bool,
    pub over: bool,
    pub size: String,
    pub full: String,
}

#[derive(Clone, Debug, PartialEq, Serialize)]
pub struct Skew {
    pub ahead: bool,
    pub by: String,
    pub refused: bool,
}

#[derive(Clone, Debug, PartialEq, Serialize)]
#[serde(rename_all = "camelCase")]
pub struct HostRow {
    pub id: String,
    pub name: String,
    pub interval: Option<i64>,
    pub paused: bool,
    pub created_at: Time,
    pub group: String,
    pub role: String,
    pub region: String,
    pub city: String,
    pub ip: String,
    pub os: String,
    pub cores: Option<i64>,
    pub ram: Option<f64>,
    pub cpu: Option<f64>,
    pub mem: Option<f64>,
    pub mem_used: Option<f64>,
    pub disk: Option<f64>,
    pub load: Option<f64>,
    pub net: Option<f64>,
    pub egress: Option<f64>,
    pub net_hint: String,
    pub disk_hint: String,
    pub disks: Vec<DiskRow>,
    pub all_disks: Vec<DiskRow>,
    pub unwatched: Vec<String>,
    pub uptime: String,
    pub status: Status,
    #[serde(skip_serializing_if = "Option::is_none")]
    pub alert: Option<String>,
    pub no_data: bool,
    pub note: String,
    pub silent_for: String,
    pub last_report: String,
    pub skew: Option<Skew>,
}

#[derive(Clone, Debug, PartialEq, Serialize)]
pub struct EventRow(pub String, pub String, pub String, pub String, pub String);

#[derive(Clone, Debug, PartialEq, Serialize)]
pub struct PersonRow {
    pub name: String,
    pub role: Role,
    pub initials: String,
}

fn filling(latest: Option<&Latest>, shown: &str, unwatched: &[String]) -> String {
    let counts = |disk: &&Disk| {
        disk.mount == shown || !disk.file_manager && !unwatched.contains(&disk.mount)
    };
    let disks = latest
        .map_or(&[][..], |latest| &latest.disks)
        .iter()
        .filter(counts);
    let soon = disks
        .filter_map(|disk| Some((disk, disk.full_in_seconds?)))
        .filter(|(_, seconds)| *seconds <= FORECAST_DAYS * 86_400.0)
        .reduce(|first, next| if next.1 < first.1 { next } else { first });
    let Some((disk, seconds)) = soon else {
        return String::new();
    };
    let left = if seconds == 0.0 {
        "almost no space left".into()
    } else {
        format!("full in {}", time_left(seconds))
    };
    if disk.mount == shown {
        left
    } else {
        format!("{} {left}", short_mount(&disk.mount))
    }
}

fn all_disks(latest: Option<&Latest>, unwatched: &[String]) -> Vec<DiskRow> {
    let row = |disk: &Disk| {
        let (quiet, pct) = (disk.file_manager, disk_percent(disk.used_pct));
        let off = !quiet && unwatched.contains(&disk.mount);
        let last = disk.mount.rsplit('/').next().unwrap_or_default();
        DiskRow {
            mount: disk.mount.clone(),
            total: disk.total_bytes,
            name: short_mount(if quiet { last } else { &disk.mount }),
            pct,
            quiet,
            off,
            over: !quiet && !off && pct >= DISK_LIMIT,
            size: used_of(disk.used_bytes, disk.total_bytes),
            full: filling(latest, &disk.mount, unwatched),
        }
    };
    latest
        .map_or(&[][..], |latest| &latest.disks)
        .iter()
        .map(row)
        .collect()
}

fn listed_disks(all: &[DiskRow], worst: &str) -> Vec<DiskRow> {
    let is_boot = |mount: &str| BOOT_MOUNTS.contains(&mount);
    let counted = || {
        all.iter()
            .filter(|disk| disk.over || !is_boot(&disk.mount))
            .cloned()
    };
    if counted().count() > 1 {
        all.to_vec()
    } else if is_boot(worst) || all.iter().any(|disk| disk.off) {
        counted().collect()
    } else {
        vec![]
    }
}

impl HostRow {
    pub fn new(host: &Host, hub_now: i64, zone: &Zone) -> Self {
        let presence = &host.presence;
        let offline = presence.state == PresenceState::Offline;
        let unjudged = offline && host.status == Status::Pending;
        let waiting = if host.paused {
            "Paused"
        } else if presence.state == PresenceState::NeverSeen {
            "Waiting for first heartbeat"
        } else if unjudged {
            host.status_reason.as_deref().unwrap_or_default()
        } else {
            ""
        };
        let latest = host
            .latest
            .as_ref()
            .filter(|_| waiting.is_empty() && !offline);
        let online = presence.state == PresenceState::Online;
        let note = if waiting.is_empty() && online && latest.is_none() {
            "No data"
        } else {
            waiting
        };
        let of = |value: fn(&Latest) -> Option<f64>| latest.and_then(value);
        let (received, sent) = (
            of(|latest| latest.net_rx_bps),
            of(|latest| latest.net_tx_bps),
        );
        let network = received
            .or(sent)
            .map(|_| (received.unwrap_or(0.0), sent.unwrap_or(0.0)));
        let unwatched = host.alerts_off_mounts.clone();
        let every = all_disks(host.latest.as_ref(), &unwatched);
        let worst = host
            .latest
            .as_ref()
            .and_then(|latest| latest.disk_worst_mount.as_deref());
        let disks = listed_disks(&every, worst.unwrap_or_default());
        let mount = latest
            .and_then(|latest| latest.disk_worst_mount.as_deref())
            .unwrap_or("Disk");
        let then = |full: &str| {
            if full.is_empty() {
                String::new()
            } else {
                format!(" · {full}")
            }
        };
        let total = of(|latest| latest.disk_total_bytes).filter(|total| *total != 0.0);
        let disk_hint = match (&disks[..], of(|latest| latest.disk_used_bytes), total) {
            ([disk], ..) => format!("{} · {}{}", disk.name, disk.size, then(&disk.full)),
            (_, Some(used), Some(total)) => format!(
                "{} · {} of {} GB{}",
                short_mount(mount),
                gigabytes(used),
                gigabytes(total),
                then(&filling(latest, mount, &unwatched))
            ),
            _ => String::new(),
        };
        let seen = presence.last_seen_at.map(|seen| seen.0);
        let place: Vec<&str> = [&host.region, &host.provider]
            .into_iter()
            .filter_map(|part| part.as_deref().filter(|part| !part.is_empty()))
            .collect();
        let skew = presence
            .clock_skew_ms
            .filter(|ms| presence.clock_skewed && *ms != 0);
        let memory = |latest: &Latest| {
            Some((latest.mem_total_bytes? - latest.mem_available_bytes?) / text::GIB)
        };
        Self {
            id: host.id.clone(),
            name: host.name.clone(),
            interval: presence.reported_interval_seconds,
            paused: host.paused,
            created_at: host.created_at,
            group: host.group.name.clone(),
            role: host.role.clone().unwrap_or_default(),
            region: place.join(" · "),
            city: host.region.clone().unwrap_or_default(),
            ip: host.address.clone().unwrap_or_default(),
            os: host.os.clone().unwrap_or_default(),
            cores: host.cores,
            ram: host
                .ram_total_bytes
                .filter(|bytes| *bytes != 0.0)
                .map(gigabytes),
            cpu: of(|latest| latest.cpu_pct),
            mem: of(|latest| latest.mem_used_pct),
            mem_used: latest.and_then(memory),
            disk: of(|latest| latest.disk_used_pct).map(disk_percent),
            load: of(|latest| latest.load15),
            net: network.map(|(received, sent)| megabits(received + sent)),
            egress: sent.map(megabits),
            net_hint: network.map_or(String::new(), |(received, sent)| {
                format!("in {} · out {}", rate(received), rate(sent))
            }),
            disk_hint,
            disks,
            all_disks: every,
            unwatched,
            uptime: text::uptime(of(|latest| latest.uptime_seconds)),
            status: host.status.clone(),
            alert: host
                .status_reason
                .clone()
                .filter(|reason| !unjudged || reason.is_empty()),
            no_data: latest.is_none(),
            note: note.into(),
            silent_for: seen.map_or(String::new(), |seen| duration(hub_now - seen)),
            last_report: seen.map_or(String::new(), |seen| last_report(seen, hub_now, zone)),
            skew: skew.map(|ms| Skew {
                ahead: ms > 0,
                by: duration(ms.abs()),
                refused: ms > REFUSED_SKEW_MS,
            }),
        }
    }
}

fn last_report(seen: i64, now: i64, zone: &Zone) -> String {
    let clock = zone.clock(seen);
    if text::is_within_a_day(now - seen) {
        clock
    } else if text::is_over_a_year(now - seen) {
        format!("{} {clock}", zone.day_and_year(seen))
    } else {
        format!("{} {clock}", zone.day(seen))
    }
}

impl EventRow {
    pub fn new(event: &HubEvent, zone: &Zone) -> Self {
        let level = match &event.level {
            Level::Info => "INFO".into(),
            Level::Warn => "WARN".into(),
            Level::Crit => "CRIT".into(),
            Level::Ok => "OK".into(),
            Level::Unknown(word) => word.to_uppercase(),
        };
        let (id, name) = match &event.host {
            Some(host) => (host.id.clone(), host.name.clone()),
            None => Default::default(),
        };
        Self(zone.clock(event.ts.0), level, id, event.text.clone(), name)
    }
}

impl PersonRow {
    pub fn new(user: &User) -> Self {
        let first = user
            .display_name
            .split_whitespace()
            .take(2)
            .filter_map(|word| word.chars().next());
        Self {
            name: user.display_name.clone(),
            role: user.role.clone(),
            initials: first.collect::<String>().to_uppercase(),
        }
    }
}

const TICKS: [(&str, &str); 2] = [
    ("runbook_checked", "checked"),
    ("runbook_unchecked", "unchecked"),
];

fn step_of(event: &IncidentEvent) -> u64 {
    let digits = event
        .text
        .trim_start_matches(|letter: char| !letter.is_ascii_digit());
    let end = digits
        .find(|letter: char| !letter.is_ascii_digit())
        .unwrap_or(digits.len());
    digits[..end].parse().unwrap_or(0)
}

fn ticked(run: &[IncidentEvent]) -> Option<IncidentEvent> {
    let [newest, rest @ ..] = run else {
        return None;
    };
    if rest.is_empty() {
        return Some(newest.clone());
    }
    let mut steps: BTreeMap<u64, (&str, &str)> = BTreeMap::new();
    for event in run {
        steps.entry(step_of(event)).or_insert((&event.kind, "")).1 = &event.kind;
    }
    let said = TICKS.iter().filter_map(|(kind, word)| {
        let moved = steps.iter().filter(|(_, ends)| **ends == (*kind, *kind));
        let moved: Vec<String> = moved.map(|(step, _)| step.to_string()).collect();
        let plural = if moved.len() > 1 { "s" } else { "" };
        (!moved.is_empty()).then(|| format!("step{plural} {} {word}", moved.join(", ")))
    });
    let said = said.collect::<Vec<_>>().join(", ");
    let rest = said.strip_prefix('s')?;
    let by = newest.actor_label.as_deref().unwrap_or("null");
    Some(IncidentEvent {
        text: format!("S{rest} by {by}"),
        ..newest.clone()
    })
}

pub fn timeline(events: &[IncidentEvent]) -> Vec<IncidentEvent> {
    let who = |event: &IncidentEvent| {
        let actor = event.actor.as_ref().map(|actor| actor.id.clone());
        let is_tick = TICKS.iter().any(|(kind, _)| *kind == event.kind);
        is_tick.then(|| (actor, event.actor_label.clone()))
    };
    let runs = events.chunk_by(|a, b| who(a).is_some() && who(a) == who(b));
    runs.filter_map(ticked).collect()
}
