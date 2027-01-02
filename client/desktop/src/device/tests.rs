use std::{
    fs,
    path::PathBuf,
    sync::{
        atomic::{AtomicU32, Ordering},
        mpsc,
    },
    thread,
    time::{Duration, Instant},
};

use rune::{
    AppSpec, Env, QuitCleanupStatus, QuitReason, QuitResponse, Runtime,
    credentials::{CredentialError, Credentials},
    prefs::Prefs,
    tray::{TrayEvent, TrayItem},
};

use super::{
    Device, app, feed, link,
    notice::{self, Notice},
    on_signal,
    settings::{Settings, Theme},
    tray::{self, Health, Wish},
    view,
    wallet::{Job, SignIn},
};

const INCIDENT: &str = "inc_01JFD3X8Q4M2K9Z7V5T1R6N0BC";

fn running(store: Credentials) -> Runtime<Device> {
    let spec = AppSpec::new("hostwatch", (900.0, 700.0), || unreachable!(), view);
    let app = app(spec);
    let handle = app.handle();
    let mut rt = app
        .init(move || Device::new(handle, Settings::new(Prefs::memory()), store, None))
        .headless_runtime((900.0, 700.0), Env::default());
    rt.frame(0.0);
    rt
}

fn until(rt: &mut Runtime<Device>, done: impl Fn(&Device) -> bool) {
    let start = Instant::now();
    while !done(&rt.state) {
        assert!(
            start.elapsed() < Duration::from_secs(5),
            "it never happened"
        );
        thread::sleep(Duration::from_millis(2));
        rt.frame(start.elapsed().as_secs_f64());
    }
}

fn scratch() -> PathBuf {
    static NEXT: AtomicU32 = AtomicU32::new(0);
    let dir = std::env::temp_dir().join(format!(
        "hw-device-{}-{}",
        std::process::id(),
        NEXT.fetch_add(1, Ordering::Relaxed)
    ));
    fs::create_dir_all(&dir).unwrap();
    dir.join("prefs.json")
}

#[test]
fn a_link_carries_one_incident_id_and_nothing_else() {
    let good = format!("hostwatch://incident/{INCIDENT}");
    assert_eq!(link::incident(&good), Some(INCIDENT));
    for bad in [
        format!("{good}/acknowledge"),
        format!("{good}?token=x"),
        format!("{good}#x"),
        format!("{good}0"),
        good[..good.len() - 1].to_owned(),
        good.replace("BC", "bc"),
        good.replace("BC", "IL"),
        good.replace("BC", "B."),
        good.replace("inc_", "chn_"),
        good.replace("incident", "host"),
        good.replace("hostwatch", "https"),
        "hostwatch://incident/".to_owned(),
        "hostwatch://quit".to_owned(),
    ] {
        assert_eq!(link::incident(&bad), None, "{bad}");
    }
}

#[test]
fn a_new_settings_file_has_a_version_and_keeps_what_it_does_not_know() {
    let path = scratch();
    fs::write(&path, r#"{"later":[1,2],"theme":"Sepia"}"#).unwrap();
    let mut settings = Settings::new(Prefs::at(&path));
    assert_eq!(settings.theme(), Theme::System);
    settings.set_theme(Theme::System);
    settings.set_start_at_login(true);
    settings.set_window((800.0, 600.0), false);
    let file = fs::read_to_string(&path).unwrap();
    for kept in ["\"later\"", "Sepia", "\"version\""] {
        assert!(file.contains(kept), "{kept} is gone from {file}");
    }
    settings.set_theme(Theme::Light);
    let again = Settings::new(Prefs::at(&path));
    assert_eq!(again.theme(), Theme::Light);
    assert!(again.start_at_login());
    assert_eq!(again.window().unwrap().content_size, (800, 600));
    assert!(fs::read_to_string(&path).unwrap().contains("\"later\""));
}

#[test]
fn a_newer_version_number_is_left_alone() {
    let path = scratch();
    fs::write(&path, r#"{"version":7}"#).unwrap();
    Settings::new(Prefs::at(&path));
    assert_eq!(Prefs::at(&path).get::<u32>("version"), Some(7));
}

#[test]
fn a_broken_settings_file_falls_back_to_defaults() {
    let path = scratch();
    fs::write(&path, "{\"theme\":\"Light\",").unwrap();
    let mut settings = Settings::new(Prefs::at(&path));
    assert_eq!(settings.theme(), Theme::System);
    assert!(!settings.start_at_login());
    assert!(settings.window().is_none());
    settings.set_theme(Theme::Dark);
    assert_eq!(Settings::new(Prefs::at(&path)).theme(), Theme::Dark);
}

#[test]
fn a_maximised_window_keeps_its_plain_size() {
    let mut settings = Settings::new(Prefs::memory());
    settings.set_window((900.0, 640.0), false);
    settings.set_window((1920.0, 1040.0), true);
    let window = settings.window().unwrap();
    assert_eq!((window.content_size, window.maximized), ((900, 640), true));
    settings.set_window((700.0, 500.0), false);
    let window = settings.window().unwrap();
    assert_eq!((window.content_size, window.maximized), ((700, 500), false));
}

#[test]
fn the_window_size_is_kept_when_it_closes_and_when_the_app_quits() {
    let mut rt = running(Credentials::memory());
    assert!(rt.state.settings.window().is_none());
    rt.request_close();
    assert!(!rt.quitted(), "closing the window only hides it");
    assert_eq!(rt.state.settings.window().unwrap().content_size, (900, 700));

    let mut rt = running(Credentials::memory());
    assert_eq!(rt.request_quit(QuitReason::User), QuitResponse::Quit);
    assert_eq!(rt.state.settings.window().unwrap().content_size, (900, 700));
}

#[test]
fn leaving_asks_when_something_holds_it_and_only_then() {
    let asked = "Some(Request { after: Exit, reason: User })";
    let mut rt = running(Credentials::memory());
    rt.click("quit");
    assert_eq!(format!("{:?}", rt.quit_consent.take()), asked);

    for reason in [QuitReason::User, QuitReason::Update] {
        let mut rt = running(Credentials::memory());
        rt.state.hold = Some("2 terminals are open.".into());
        assert_eq!(rt.request_quit(reason), QuitResponse::Defer);
        rt.frame(1.0);
        assert!(!rt.quitted());
        assert!(rt.find("question").is_some());
        rt.click("stay");
        assert_eq!(format!("{:?}", rt.quit_consent.take()), "Some(Cancel)");
        rt.frame(2.0);
        assert!(rt.find("question").is_none());
        assert_eq!(rt.request_quit(reason), QuitResponse::Defer);
        rt.frame(3.0);
        rt.click("leave");
        assert_eq!(format!("{:?}", rt.shell_request.take()), "Some(Quit)");
        assert_eq!(rt.request_quit(reason), QuitResponse::Quit);
    }
}

#[test]
fn one_yes_lets_one_quit_through() {
    let mut rt = running(Credentials::memory());
    rt.state.hold = Some("2 terminals are open.".into());
    assert_eq!(rt.request_quit(QuitReason::Update), QuitResponse::Defer);
    rt.frame(1.0);
    rt.click("leave");
    assert_eq!(rt.request_quit(QuitReason::Update), QuitResponse::Quit);

    let mut rt = running(Credentials::memory());
    rt.state.hold = Some("2 terminals are open.".into());
    rt.state.agreed = true;
    assert_eq!(rt.state.leave(QuitReason::User), QuitResponse::Quit);
    assert_eq!(rt.state.leave(QuitReason::User), QuitResponse::Defer);
}

#[test]
fn closing_the_window_on_the_question_means_stay() {
    let mut rt = running(Credentials::memory());
    rt.state.hold = Some("2 terminals are open.".into());
    assert_eq!(rt.request_quit(QuitReason::User), QuitResponse::Defer);
    rt.frame(1.0);
    rt.request_close();
    assert!(!rt.state.asking);
    assert_eq!(format!("{:?}", rt.quit_consent.take()), "Some(Cancel)");
}

#[test]
fn the_end_of_a_session_does_not_wait_for_an_answer() {
    let mut rt = running(Credentials::memory());
    rt.state.hold = Some("2 terminals are open.".into());
    assert_eq!(rt.request_quit(QuitReason::SessionEnd), QuitResponse::Quit);
    assert!(!rt.state.asking);
}

#[test]
fn the_tray_opens_and_asks_to_quit() {
    let pick = |id: &str| tray::wish(TrayEvent::Menu(id.into()));
    assert_eq!(pick("quit"), Some(Wish::Quit));
    assert_eq!(pick("open"), Some(Wish::Open(None)));
    assert_eq!(pick("summary"), None);
    assert_eq!(
        tray::wish(TrayEvent::Activate {
            token: Some("t".into())
        }),
        Some(Wish::Open(Some("t".into())))
    );
    assert_eq!(tray::wish(TrayEvent::MenuOpened), None);
}

#[test]
fn the_menu_tells_the_open_incidents_and_never_a_stale_number() {
    assert_eq!(tray::summary(Health::Ok, 0), "0 open incidents");
    assert_eq!(tray::summary(Health::Warn, 1), "1 open incident");
    assert_eq!(tray::summary(Health::Crit, 3), "3 open incidents");
    assert_eq!(tray::summary(Health::Offline, 3), "Not connected");
    let menu: Vec<_> = tray::menu(Health::Crit, 3)
        .into_iter()
        .filter_map(|item| match item {
            TrayItem::Action {
                id, label, enabled, ..
            } => Some((id, label, enabled)),
            _ => None,
        })
        .collect();
    let row = |id: &str, label: &str, enabled| (id.to_owned(), label.to_owned(), enabled);
    assert_eq!(
        menu,
        [
            row("summary", "3 open incidents", false),
            row("open", "Open hostwatch", true),
            row("quit", "Quit", true),
        ]
    );
}

#[test]
fn the_four_tray_pictures_differ_in_shape() {
    let shape = |health: Health| {
        let mut reader = png::Decoder::new(std::io::Cursor::new(health.picture()))
            .read_info()
            .unwrap();
        let mut pixels = vec![0; reader.output_buffer_size().unwrap()];
        reader.next_frame(&mut pixels).unwrap();
        pixels
            .chunks(4)
            .map(|pixel| pixel[3] > 127)
            .collect::<Vec<_>>()
    };
    let shapes = [Health::Ok, Health::Warn, Health::Crit, Health::Offline].map(shape);
    for (i, one) in shapes.iter().enumerate() {
        for other in &shapes[i + 1..] {
            let differ = one.iter().zip(other).filter(|(a, b)| a != b).count();
            assert!(differ > one.len() / 10, "{differ} pixels of {}", one.len());
        }
    }
}

#[test]
fn it_starts_as_not_connected() {
    let rt = running(Credentials::memory());
    assert_eq!(rt.state.health, Health::Offline);
}

#[test]
fn a_feed_line_sets_the_tray_state_and_what_holds_a_quit() {
    let mut rt = running(Credentials::memory());
    for (line, health, open) in [
        ("health ok", Health::Ok, 0),
        ("health warn 2", Health::Warn, 2),
        ("health crit 3", Health::Crit, 3),
        ("health offline 3", Health::Offline, 3),
    ] {
        feed::apply(&mut rt.state, line);
        assert_eq!((rt.state.health, rt.state.open), (health, open), "{line}");
    }
    feed::apply(&mut rt.state, "hold 2 terminals are open.");
    assert_eq!(rt.state.hold.as_deref(), Some("2 terminals are open."));
    feed::apply(&mut rt.state, "hold");
    assert_eq!(rt.state.hold, None);
}

#[test]
fn a_notification_has_both_buttons_and_the_incident_as_its_id() {
    use rune_notify::{Notification, Urgency};

    let mut notice = Notice {
        incident: INCIDENT.into(),
        title: "web-1".into(),
        body: "CPU at 97%".into(),
        urgent: false,
    };
    let expected = |urgency| {
        Notification::new(INCIDENT, "web-1")
            .body("CPU at 97%")
            .action("acknowledge", "Acknowledge")
            .action("open", "Open")
            .urgency(urgency)
    };
    assert_eq!(notice::notification(&notice), expected(Urgency::Normal));
    notice.urgent = true;
    assert_eq!(notice::notification(&notice), expected(Urgency::Critical));
}

#[test]
fn a_click_acknowledges_or_opens_the_incident() {
    let mut rt = running(Credentials::memory());
    rt.state.clicked(INCIDENT.into(), Some("acknowledge"));
    rt.state.clicked(INCIDENT.into(), Some("acknowledge"));
    assert!(rt.state.to_acknowledge.iter().eq([INCIDENT]));
    assert_eq!(rt.state.incident, None);
    for action in [Some("open"), None] {
        rt.state.incident = None;
        rt.state.clicked(INCIDENT.into(), action);
        assert_eq!(rt.state.incident.as_deref(), Some(INCIDENT));
    }
    assert!(rt.state.to_acknowledge.iter().eq([INCIDENT]));
}

#[test]
fn only_a_good_link_changes_what_is_shown() {
    let mut rt = running(Credentials::memory());
    rt.state.open_link("hostwatch://incident/nonsense");
    assert_eq!(rt.state.incident, None);
    rt.state
        .open_link(&format!("hostwatch://incident/{INCIDENT}"));
    assert_eq!(rt.state.incident.as_deref(), Some(INCIDENT));
}

#[test]
fn a_kept_sign_in_is_found_again_and_can_be_forgotten() {
    let store = Credentials::memory();
    let mut rt = running(store.clone());
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Absent));
    rt.state
        .wallet
        .ask(Job::Write(b"hws_TESTTESTTEST".to_vec()));
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Kept));

    let mut rt = running(store);
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Kept));
    rt.frame(9.0);
    rt.click("forget");
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Absent));
}

#[test]
fn a_write_and_a_delete_happen_in_the_order_they_were_asked() {
    let store = Credentials::memory();
    let mut rt = running(store.clone());
    for _ in 0..50 {
        rt.state
            .wallet
            .ask(Job::Write(b"hws_TESTTESTTEST".to_vec()));
        rt.state.wallet.ask(Job::Delete);
    }
    rt.state
        .wallet
        .ask(Job::Write(b"hws_LASTLASTLAST".to_vec()));
    until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Kept));
    let kept = store.read_account(super::ID, "sign-in").unwrap().unwrap();
    assert_eq!(kept.secret(), b"hws_LASTLASTLAST");
}

#[test]
fn a_quit_waits_for_what_the_wallet_was_asked() {
    let store = Credentials::memory();
    let mut rt = running(store.clone());
    for _ in 0..500 {
        rt.state
            .wallet
            .ask(Job::Write(b"hws_TESTTESTTEST".to_vec()));
    }
    rt.state.wallet.ask(Job::Delete);
    assert_eq!(rt.request_quit(QuitReason::User), QuitResponse::Quit);
    let start = Instant::now();
    while rt.quit_cleanup_status() != QuitCleanupStatus::Completed {
        assert!(start.elapsed() < Duration::from_secs(4), "it never quit");
        thread::sleep(Duration::from_millis(2));
        rt.frame(start.elapsed().as_secs_f64());
    }
    assert!(store.read_account(super::ID, "sign-in").unwrap().is_none());
}

#[test]
fn a_signal_is_handed_to_the_app_and_does_not_kill_it() {
    let (sent, told) = mpsc::channel();
    on_signal(move || sent.send(()).unwrap());
    signal_hook::low_level::raise(signal_hook::consts::SIGTERM).unwrap();
    told.recv_timeout(Duration::from_secs(5)).unwrap();
}

#[test]
fn each_wallet_trouble_has_its_own_words_and_a_way_to_try_again() {
    let cases = [
        (CredentialError::Unsupported, false, "No wallet answers."),
        (CredentialError::Unsupported, true, "No wallet answers."),
        (CredentialError::Denied, false, "The wallet refused."),
        (CredentialError::Denied, true, "The wallet stayed locked,"),
        (CredentialError::Failed("boom".into()), false, "boom"),
    ];
    for (error, locked, words) in cases {
        let sign_in = SignIn::trouble(error, locked);
        assert!(
            sign_in.says().contains(words),
            "{sign_in:?}: {}",
            sign_in.says()
        );
        let mut rt = running(Credentials::memory());
        until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Absent));
        rt.state.wallet.sign_in = sign_in;
        rt.frame(9.0);
        assert!(rt.find("forget").is_none());
        rt.click("retry");
        until(&mut rt, |d| matches!(d.wallet.sign_in, SignIn::Absent));
    }
    assert_ne!(
        SignIn::Asking { locked: true }.says(),
        SignIn::Asking { locked: false }.says()
    );
}

#[test]
fn the_theme_and_start_at_login_are_chosen_on_the_page() {
    let mut rt = running(Credentials::memory());
    rt.click("Light");
    assert_eq!(rt.state.settings.theme(), Theme::Light);
    rt.click("Dark");
    assert_eq!(rt.state.settings.theme(), Theme::Dark);
    rt.click("login");
    until(&mut rt, |d| d.settings.start_at_login());
    rt.frame(9.0);
    rt.click("login");
    until(&mut rt, |d| !d.settings.start_at_login());
    assert_eq!(rt.state.login_trouble, None);
}
