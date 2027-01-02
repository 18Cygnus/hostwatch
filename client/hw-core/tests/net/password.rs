use std::{env, fs, fs::File, os::unix::fs::FileExt, process::Command, time::Duration};

use hw_core::{News, Secret};
use hw_state::Connection;

use crate::{
    app::{App, SOON},
    fake::Fake,
    tls::Authority,
};

const HUB: &str = "HW_TEST_HUB";
const MASK: u8 = 0x5a;
const MASKED: [u8; 24] = masked(*b"correct-horse-battery-99");

const fn masked(mut text: [u8; 24]) -> [u8; 24] {
    let mut at = 0;
    while at < text.len() {
        text[at] ^= MASK;
        at += 1;
    }
    text
}

fn password() -> String {
    let mut text = String::with_capacity(MASKED.len());
    text.extend(MASKED.iter().map(|byte| char::from(byte ^ MASK)));
    text
}

fn copies_in_memory() -> usize {
    let (maps, memory) = (
        fs::read_to_string("/proc/self/maps").unwrap(),
        File::open("/proc/self/mem").unwrap(),
    );
    let mut window = vec![0; 1 << 20];
    let mut copies = 0;
    for line in maps.lines() {
        let (range, rest) = line.split_once(' ').unwrap();
        let (from, to) = range.split_once('-').unwrap();
        let [mut at, to] = [from, to].map(|hex| u64::from_str_radix(hex, 16).unwrap());
        while rest.starts_with('r') && at < to {
            let most = window.len().min((to - at) as usize);
            let Ok(read) = memory.read_at(&mut window[..most], at) else {
                break;
            };
            let is_copy = |bytes: &&[u8]| bytes.iter().zip(MASKED).all(|(a, b)| a ^ MASK == b);
            copies += window[..read].windows(MASKED.len()).filter(is_copy).count();
            if read < MASKED.len() {
                break;
            }
            at += (read - MASKED.len() + 1) as u64;
        }
    }
    copies
}

async fn sign_in_and_search(hub: &str) {
    let mut app = App::new();
    let secret = Secret::from(password());
    assert!(copies_in_memory() > 0, "the search finds nothing at all");
    let address = hub.parse().unwrap();
    app.core.sign_in(address, "ada@example.test".into(), secret);
    app.hear(SOON, |_, news| matches!(news, News::SignedIn).then_some(()))
        .await;
    app.until(SOON, Connection::Live).await;
    tokio::time::sleep(Duration::from_millis(300)).await;
    assert_eq!(copies_in_memory(), 0);
}

#[tokio::test]
async fn the_password_is_gone_from_memory_once_the_hub_answered() {
    if let Ok(hub) = env::var(HUB) {
        return sign_in_and_search(&hub).await;
    }
    let folder = env::temp_dir().join(format!("hw-password-{}", std::process::id()));
    fs::create_dir_all(&folder).unwrap();
    let (authority, pem) = Authority::new();
    fs::write(folder.join("ca.pem"), pem).unwrap();
    for tls in [None, Some(authority.acceptor("127.0.0.1", [2020, 2090]))] {
        let fake = Fake::start_behind(tls).await;
        fake.with(|world| world.password = password());
        let name = "password::the_password_is_gone_from_memory_once_the_hub_answered";
        let mut app = Command::new(env::current_exe().unwrap());
        app.args(["--exact", name, "--nocapture"])
            .env(HUB, &fake.origin)
            .env("RUST_BACKTRACE", "1")
            .env("SSL_CERT_FILE", folder.join("ca.pem"))
            .env_remove("SSL_CERT_DIR");
        let ran = tokio::task::spawn_blocking(move || app.output().unwrap());
        let ran = ran.await.unwrap();
        let said = [ran.stdout, ran.stderr].map(|text| String::from_utf8(text).unwrap());
        assert!(ran.status.success(), "{} {said:?}", fake.origin);
        assert!(said.iter().all(|text| !text.contains(&password())));
        assert_eq!(fake.requests("POST", "/auth/login").len(), 1);
    }
    fs::remove_dir_all(folder).unwrap();
}
