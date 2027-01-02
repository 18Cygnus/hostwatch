use alloc::{
    format,
    string::{String, ToString},
};

use jiff::{
    SignedDuration, Timestamp, ZonedDateTime,
    civil::{DateTime, Time as WallTime, Weekday},
    tz::TimeZone,
};

const DAY_MS: i64 = 86_400_000;

#[derive(Clone, Debug)]
pub struct Zone(TimeZone);

impl Zone {
    pub fn named(name: &str) -> Self {
        Self(TimeZone::get(name).unwrap_or(TimeZone::UTC))
    }

    fn at(&self, ms: i64) -> ZonedDateTime {
        Timestamp::from_millisecond(ms)
            .unwrap_or_default()
            .to_zoned_datetime(self.0.clone())
    }

    pub fn clock(&self, ms: i64) -> String {
        self.at(ms).strftime("%H:%M:%S").to_string()
    }

    pub fn day(&self, ms: i64) -> String {
        const MONTHS: [&str; 12] = [
            "Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sept", "Oct", "Nov", "Dec",
        ];
        let at = self.at(ms);
        format!("{} {}", at.day(), MONTHS[at.month() as usize - 1])
    }

    pub fn day_and_year(&self, ms: i64) -> String {
        format!("{} {}", self.day(ms), self.at(ms).year())
    }

    pub fn when(&self, ms: i64, now: i64) -> String {
        let clock = self.clock(ms);
        let time = &clock[..5];
        if self.day_and_year(ms) == self.day_and_year(now) {
            return time.into();
        }
        let same_year = self.at(ms).year() == self.at(now).year();
        let day = if same_year {
            self.day(ms)
        } else {
            self.day_and_year(ms)
        };
        format!("{day}, {time}")
    }

    pub fn name(&self, ms: i64) -> String {
        let at = self.at(ms);
        let name = at.strftime("%Z").to_string();
        let minutes = at.offset().seconds() / 60;
        if matches!(name.as_str(), "WIB" | "WITA" | "WIT" | "UTC") {
            return name;
        }
        let (sign, size) = (if minutes < 0 { '-' } else { '+' }, minutes.abs());
        match (size / 60, size % 60) {
            (0, 0) => "GMT".into(),
            (hours, 0) => format!("GMT{sign}{hours}"),
            (hours, rest) => format!("GMT{sign}{hours}:{rest:02}"),
        }
    }

    pub fn midnight(&self, ms: i64) -> i64 {
        let at = self.at(ms);
        at.start_of_day().unwrap_or(at).timestamp().as_millisecond()
    }

    pub(crate) fn weekday(&self, ms: i64) -> Weekday {
        self.at(ms).weekday()
    }

    pub(crate) fn days_later(&self, ms: i64, days: i64, time: &str) -> Option<i64> {
        let time: WallTime = time.parse().ok()?;
        let date = self
            .at(ms)
            .date()
            .checked_add(SignedDuration::from_hours(24 * days))
            .ok()?;
        let at = self
            .0
            .to_ambiguous_zoned_datetime(DateTime::from_parts(date, time))
            .compatible()
            .ok()?;
        Some(at.timestamp().as_millisecond())
    }
}

pub(crate) fn floor(value: f64) -> f64 {
    let whole = value as i64 as f64;
    if whole > value { whole - 1.0 } else { whole }
}

pub(crate) fn rounded(value: f64) -> f64 {
    floor(value + 0.5)
}

pub(crate) fn fixed(value: f64, places: usize) -> f64 {
    let exact = format!("{value:.40}");
    let after = exact.find('.').map_or("", |dot| &exact[dot + 1 + places..]);
    let is_tie = after.starts_with('5') && after[1..].bytes().all(|digit| digit == b'0');
    let value = if is_tie {
        f64::from_bits(value.to_bits() + 1)
    } else {
        value
    };
    format!("{value:.places$}").parse().unwrap_or(value)
}

pub(crate) fn plural(count: i64, word: &str) -> String {
    format!("{count} {word}{}", if count == 1 { "" } else { "s" })
}

pub fn duration(ms: i64) -> String {
    match ms.div_euclid(60_000) {
        ..1 => "<1 min".into(),
        minutes @ 1..60 => format!("{minutes} min"),
        minutes @ 60..1440 => format!("{} h", minutes / 60),
        minutes => format!("{} d", minutes / 1440),
    }
}

pub fn ago(ms: i64, now: i64) -> String {
    format!("{} ago", duration(now - ms))
}

pub fn lasted(ms: i64) -> String {
    let minutes = ms.div_euclid(60_000);
    let (hours, days) = (minutes / 60, minutes / 1440);
    let with = |whole: String, rest: i64, unit: &str| match rest {
        0 => whole,
        rest => format!("{whole} {rest} {unit}"),
    };
    match minutes {
        ..1 => "less than a minute".into(),
        1..60 => format!("{minutes} min"),
        60..1440 => with(format!("{hours} h"), minutes % 60, "min"),
        _ => with(format!("{days} d"), hours % 24, "h"),
    }
}

pub fn time_left(seconds: f64) -> String {
    match seconds {
        ..600.0 => "under 10 minutes".into(),
        ..7_200.0 => format!("~{} minutes", 10.0 * rounded(seconds / 600.0)),
        ..172_800.0 => format!("~{} hours", rounded(seconds / 3_600.0)),
        _ => format!("~{} days", rounded(seconds / 86_400.0)),
    }
}

pub fn uptime(seconds: Option<f64>) -> String {
    let Some(seconds) = seconds else {
        return "—".into();
    };
    let days = floor(seconds / 86_400.0);
    format!("{days}d {}h", floor((seconds - days * 86_400.0) / 3_600.0))
}

pub(crate) fn megabits(bytes: f64) -> f64 {
    bytes * 8.0 / 1e6
}

pub fn rate(bytes_per_second: f64) -> String {
    let megabits = megabits(bytes_per_second);
    if megabits >= 999.5 {
        let places = if megabits < 9_950.0 { 1 } else { 0 };
        format!("{} Gb/s", fixed(megabits / 1_000.0, places))
    } else if megabits > 0.0 && megabits < 0.9995 {
        format!("{} kb/s", rounded(megabits * 1_000.0))
    } else {
        format!("{} Mb/s", rounded(megabits))
    }
}

pub(crate) const GIB: f64 = 1_073_741_824.0;

pub fn gigabytes(bytes: f64) -> f64 {
    fixed(bytes / GIB, 1)
}

pub fn used_of(used: f64, total: f64) -> String {
    let (unit, name, places) = if total >= 1_024.0 * GIB {
        (1_024.0 * GIB, "TB", 1)
    } else if total >= GIB {
        (GIB, "GB", 1)
    } else {
        (GIB / 1_024.0, "MB", 0)
    };
    format!(
        "{} of {} {name}",
        fixed(used / unit, places),
        fixed(total / unit, places)
    )
}

pub fn disk_percent(percent: f64) -> f64 {
    -floor(-(percent - 1e-9))
}

pub fn short_mount(mount: &str) -> String {
    let length = mount.chars().count();
    if length <= 24 {
        return mount.into();
    }
    let end: String = mount.chars().skip(length - 23).collect();
    format!("…{end}")
}

pub(crate) fn is_over_a_year(ms: i64) -> bool {
    ms > 365 * DAY_MS
}

pub(crate) fn is_within_a_day(ms: i64) -> bool {
    ms < DAY_MS
}
