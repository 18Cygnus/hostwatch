use std::{
    env,
    fs::File,
    io::{BufRead, BufReader},
    thread,
};

use hw_core::Secret;
use rune::AppHandle;

use super::{
    Device,
    notice::{Notice, Say},
    tray::Health,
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
            device.show((health, tail.parse().unwrap_or(0)));
        }
        "notice" | "urgent" => {
            let (title, body) = tail.split_once('|').unwrap_or((tail, ""));
            device.notices.say(Say::Post(Notice {
                id: word.into(),
                title: title.trim().into(),
                body: body.trim().into(),
                urgent: verb == "urgent",
                can_acknowledge: true,
            }));
        }
        "withdraw" => device.notices.say(Say::Withdraw(word.into())),
        "hold" => device.hold = (!rest.is_empty()).then(|| rest.into()),
        "sign-in" => match (word.parse(), tail.split_once(' ')) {
            (Ok(address), Some((email, password))) => {
                let password = Secret::from(password.to_owned());
                device.core.sign_in(address, email.into(), password);
            }
            _ => eprintln!("feed: sign-in ADDRESS EMAIL PASSWORD"),
        },
        "sign-out" => device.sign_out(),
        _ => eprintln!("feed: unknown line"),
    }
}
