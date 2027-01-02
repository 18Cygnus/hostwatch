use hw_state::text::{self, Zone};

const NOON: i64 = 1_798_866_000_000;
const DAY: i64 = 86_400_000;

#[test]
fn times_follow_the_zone_of_the_hub() {
    let jakarta = Zone::named("Asia/Jakarta");
    assert_eq!(jakarta.clock(NOON), "12:00:00");
    assert_eq!(jakarta.when(NOON, NOON + 3_600_000), "12:00");
    assert_eq!(jakarta.when(NOON - DAY, NOON), "1 Jan, 12:00");
    assert_eq!(jakarta.when(NOON - 120 * DAY, NOON), "4 Sept 2026, 12:00");
    assert_eq!(jakarta.midnight(NOON), NOON - DAY / 2);
    assert_eq!(Zone::named("Nowhere/Else").clock(NOON), "05:00:00");
}

#[test]
fn zones_are_named_as_the_web_names_them() {
    let name = |zone: &str| Zone::named(zone).name(NOON);
    assert_eq!(
        [name("Asia/Jakarta"), name("Asia/Tokyo"), name("UTC")],
        ["WIB", "GMT+9", "UTC"]
    );
    assert_eq!(
        [name("Asia/Kolkata"), name("America/St_Johns")],
        ["GMT+5:30", "GMT-3:30"]
    );
    assert_eq!(name("Europe/London"), "GMT");
}

#[test]
fn ages_are_short() {
    let minute = 60_000;
    let ages = [
        0,
        59_999,
        minute,
        59 * minute,
        60 * minute,
        1_439 * minute,
        1_440 * minute,
    ];
    assert_eq!(
        ages.map(text::duration),
        ["<1 min", "<1 min", "1 min", "59 min", "1 h", "23 h", "1 d"]
    );
    assert_eq!(text::duration(-1), "<1 min");
    assert_eq!(text::ago(NOON - 3 * minute, NOON), "3 min ago");
    let lasted = [
        0,
        minute,
        60 * minute,
        61 * minute,
        1_440 * minute,
        1_560 * minute,
    ];
    let said = [
        "less than a minute",
        "1 min",
        "1 h",
        "1 h 1 min",
        "1 d",
        "1 d 2 h",
    ];
    assert_eq!(lasted.map(text::lasted), said);
}

#[test]
fn the_time_until_a_disk_is_full_is_rounded() {
    let left = [
        0.0, 599.0, 600.0, 7_199.0, 7_200.0, 172_799.0, 172_800.0, 216_000.0,
    ];
    let said = [
        "under 10 minutes",
        "under 10 minutes",
        "~10 minutes",
        "~120 minutes",
        "~2 hours",
        "~48 hours",
        "~2 days",
        "~3 days",
    ];
    assert_eq!(left.map(text::time_left), said);
}

#[test]
fn sizes_and_speeds_round_as_the_web_does() {
    let gib = 1_073_741_824.0;
    assert_eq!(text::gigabytes(0.25 * gib), 0.3);
    assert_eq!(text::gigabytes(1.15 * gib), 1.1);
    assert_eq!(text::used_of(1.5 * gib, 2_048.0 * gib), "0 of 2 TB");
    assert_eq!(text::used_of(gib / 2.0, gib - 1.0), "512 of 1024 MB");
    assert_eq!(
        [text::disk_percent(85.0), text::disk_percent(85.1)],
        [85.0, 86.0]
    );
    let speeds = [
        0.0,
        1_000.0,
        124_930.0,
        124_940.0,
        125_000.0,
        124_937_500.0,
        1_243_750_000.0,
    ];
    let said = [
        "0 Mb/s", "8 kb/s", "999 kb/s", "1 Mb/s", "1 Mb/s", "1 Gb/s", "10 Gb/s",
    ];
    assert_eq!(speeds.map(text::rate), said);
    assert_eq!(
        [text::uptime(None), text::uptime(Some(90_000.0))],
        ["—", "1d 1h"]
    );
    assert_eq!(
        text::short_mount("/a/mount/point/with/a/very/long/name"),
        "…t/with/a/very/long/name"
    );
}
