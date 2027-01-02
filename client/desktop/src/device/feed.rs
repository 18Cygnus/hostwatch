use std::{
    env,
    fs::File,
    io::{BufRead, BufReader},
    thread,
};

use rune::AppHandle;

use super::{
    Device,
    notice::{self, Notice},
    tray::Health,
    wallet::Job,
};

pub fn start(handle: AppHandle<Device>) {
    let Some(pipe) = env::var_os("HW_DEVICE_FEED") else {
        return;
    };
    thread::spawn(move || {
        while let Ok(file) = File::open(&pipe) {
            for line in BufReader::new(file).lines().map_while(Result::ok) {
                eprintln!("feed {}", line.split(' ').next().unwrap_or_default());
                handle.update(move |device, _| apply(device, &line));
            }
        }
    });
}

pub fn apply(device: &mut Device, line: &str) {
    let (verb, rest) = line.split_once(' ').unwrap_or((line, ""));
    let (word, tail) = rest.split_once(' ').unwrap_or((rest, ""));
    match verb {
        "health" => {
            let health = match word {
                "ok" => Health::Ok,
                "warn" => Health::Warn,
                "crit" => Health::Crit,
                _ => Health::Offline,
            };
            device.show(health, tail.parse().unwrap_or(0));
        }
        "notice" | "urgent" => {
            let (title, body) = tail.split_once('|').unwrap_or((tail, ""));
            notice::post(&Notice {
                incident: word.into(),
                title: title.trim().into(),
                body: body.trim().into(),
                urgent: verb == "urgent",
            });
        }
        "withdraw" => notice::withdraw(word),
        "hold" => device.hold = (!rest.is_empty()).then(|| rest.into()),
        "keep" => device.wallet.ask(Job::Write(rest.into())),
        "forget" => device.wallet.ask(Job::Delete),
        _ => eprintln!("feed: unknown line"),
    }
}
